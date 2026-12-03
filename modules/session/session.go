// Package session implements per-client game sessions: a capacity-bounded,
// cookie-keyed Manager that lazily purges TTL-expired or idle sessions only when
// a new one needs a slot.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	grid "goSwitch/modules/grid"
	utils "goSwitch/modules/utils"
)

// Session holds one client's isolated game state. Dim, Cheat, ToggleSequence, and Game
// are guarded by the embedded sync.Mutex -- callers must sess.Lock()/sess.Unlock()
// around any access. CreatedAt and LastUpdatedAt are a different lock domain, owned by
// Manager: CreatedAt is written once at construction (under m.mu, before the session is
// ever handed out) and never changes afterward, so reading it is safe without any lock;
// LastUpdatedAt is repeatedly bumped by Claim under m.mu and must not be read directly
// from outside the session package -- use Manager.SessionMaxAge for the one thing
// callers actually need it for (the session's remaining TTL).
type Session struct {
	ID             string
	Dim            int
	Cheat          bool
	ToggleSequence []bool
	Game           *grid.Grid
	CreatedAt      time.Time
	LastUpdatedAt  time.Time

	sync.Mutex
}

// idBytes is how many random bytes a session ID carries; NewID hex-encodes them.
const idBytes = 16

// NewID returns a random, URL/cookie-safe session identifier. Callers must handle a
// non-nil error explicitly (e.g. render an error response) rather than relying on a
// panic + recover-middleware safety net.
func NewID() (string, error) {
	b := make([]byte, idBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("session: failed to generate a random id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// ValidID reports whether id has the exact shape NewID produces: 2*idBytes lowercase
// hex digits.
func ValidID(id string) bool {
	if len(id) != 2*idBytes {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Manager tracks live sessions and enforces MaxSessions/TTL/idle-timeout, purging
// lazily: only when a slot is actually needed and the manager is at capacity.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session

	// expiredIDs remembers ids whose real session was evicted (see evictLocked),
	// distinct from ids that merely failed to get a session at all while waiting for a
	// slot -- so Claim can tell a genuinely re-expired client from a brand-new one that
	// was just waiting (see Claim's expired return value). Pruned lazily in Claim once
	// an entry is older than 2x ttl, bounding this to roughly "recently expired
	// sessions" rather than growing for the server's whole lifetime.
	expiredIDs map[string]time.Time

	maxSessions int
	ttl         time.Duration
	idleTimeout time.Duration

	defaultDim            int
	defaultCheat          bool
	defaultToggleSequence []bool
	defaultNeighborhood   []int

	// now is the manager's clock: time.Now in production, a controllable fake in tests
	// so TTL and idle-timeout behaviour can be exercised without sleeping.
	now func() time.Time
}

// NewManager builds a Manager from config's session limits and game defaults, reading
// the current time from now (pass time.Now outside tests).
func NewManager(config *utils.Config, now func() time.Time) *Manager {
	return &Manager{
		now:                   now,
		sessions:              make(map[string]*Session),
		expiredIDs:            make(map[string]time.Time),
		maxSessions:           config.MaxSessions,
		ttl:                   time.Duration(config.SessionTTLSeconds) * time.Second,
		idleTimeout:           time.Duration(config.SessionIdleTimeoutSeconds) * time.Second,
		defaultDim:            config.Dim,
		defaultCheat:          config.Cheat,
		defaultToggleSequence: append([]bool(nil), config.ToggleSequence...),
		defaultNeighborhood:   utils.BuildNeighborhoodFromConfig(config),
	}
}

// Claim returns the existing session for id, bumping its LastUpdatedAt (expired=false:
// an active touch is never an expiry). An existing session past its TTL counts as gone:
// it is evicted and replaced like any other expired one. If no session exists for id,
// Claim tries to create one, opportunistically evicting TTL-expired then idle-timed-out
// sessions if the manager is at capacity. Returns ok=false only when still at capacity
// after eviction attempts -- the caller must have the client wait. expired reports
// whether id previously had a real session that was since evicted (as opposed to id
// being brand new, or having only ever failed to get a session while waiting for a
// slot) -- the caller can use this to tell a genuinely re-expired client from a
// first-timer.
func (m *Manager) Claim(id string) (sess *Session, ok bool, expired bool) {
	m.mu.Lock()
	now := m.now()

	// A session still locked by an in-flight request can't be evicted; it is served
	// as-is and replaced on a later request.
	if s, found := m.sessions[id]; found && (!m.pastTTL(s, now) || !m.evictLocked(id, s, now)) {
		s.LastUpdatedAt = now
		m.mu.Unlock()
		return s, true, false
	}

	m.pruneExpiredIDsLocked(now)
	if !m.makeRoomLocked(now) {
		m.mu.Unlock()
		return nil, false, false
	}

	_, wasExpired := m.expiredIDs[id]
	delete(m.expiredIDs, id)

	s, neighborhood := m.reserveSessionLocked(id, now)
	m.mu.Unlock()

	// grid.NewGrid can internally retry up to its own bounded limit for structurally
	// degenerate (dim, neighborhood) combinations -- built outside m.mu so it can't
	// stall every other client's session operations for however long that takes.
	// s is already reserved in the map and locked (see reserveSessionLocked), so a
	// concurrent evict pass will correctly skip it via TryLock instead of deleting a
	// still-being-built session out from under this goroutine.
	s.Game = grid.NewGrid(s.Dim, neighborhood)
	s.Unlock()

	return s, true, wasExpired
}

// Count returns the number of currently live sessions.
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	return len(m.sessions)
}

// SessionMaxAge returns how much longer sess has left before its absolute TTL (from
// creation) expires, floored at zero. Intended for setting a session cookie's MaxAge so
// the client-visible cookie lifetime actually reflects the server-side deadline, instead
// of a fixed MaxAge that keeps rolling forward on every request regardless of how close
// the session actually is to being evicted.
func (m *Manager) SessionMaxAge(sess *Session) time.Duration {
	remaining := m.ttl - m.now().Sub(sess.CreatedAt)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// reserveSessionLocked registers a placeholder Session in the map (so capacity
// bookkeeping is correct the instant this returns) and takes its lock before
// releasing m.mu, so Claim can build the -- potentially slow -- Grid outside the
// manager lock without any other goroutine observing a half-built session (they'd
// block on sess.Lock() first, per this package's existing locking convention). The
// caller must set s.Game and call s.Unlock() once construction finishes.
func (m *Manager) reserveSessionLocked(id string, now time.Time) (s *Session, neighborhood []int) {
	s = &Session{
		ID:             id,
		Dim:            m.defaultDim,
		Cheat:          m.defaultCheat,
		ToggleSequence: append([]bool(nil), m.defaultToggleSequence...),
		CreatedAt:      now,
		LastUpdatedAt:  now,
	}
	s.Lock()

	m.sessions[id] = s

	return s, append([]int(nil), m.defaultNeighborhood...)
}

// makeRoomLocked reports whether a new session fits, evicting TTL-expired and then
// idle sessions only when the manager is at capacity.
func (m *Manager) makeRoomLocked(now time.Time) bool {
	if len(m.sessions) < m.maxSessions {
		return true
	}
	m.evictExpiredLocked(now)
	if len(m.sessions) < m.maxSessions {
		return true
	}
	m.evictIdleLocked(now)
	return len(m.sessions) < m.maxSessions
}

// pastTTL reports whether s has outlived the absolute session lifetime at now.
func (m *Manager) pastTTL(s *Session, now time.Time) bool {
	return now.Sub(s.CreatedAt) >= m.ttl
}

func (m *Manager) evictExpiredLocked(now time.Time) {
	for id, s := range m.sessions {
		if m.pastTTL(s, now) {
			m.evictLocked(id, s, now)
		}
	}
}

func (m *Manager) evictIdleLocked(now time.Time) {
	for id, s := range m.sessions {
		if now.Sub(s.LastUpdatedAt) >= m.idleTimeout {
			m.evictLocked(id, s, now)
		}
	}
}

// evictLocked removes id from the map, but only if sess isn't actively in use. A
// session held by an in-flight request (sess.Lock() already taken by a handler, or by
// reserveSessionLocked while a new Grid is still being built) fails TryLock and is left
// in place for this pass, instead of being deleted -- and its in-progress work silently
// discarded -- out from under whoever holds it. It reports whether id was evicted.
func (m *Manager) evictLocked(id string, sess *Session, now time.Time) bool {
	if !sess.TryLock() {
		return false
	}
	delete(m.sessions, id)
	m.expiredIDs[id] = now
	sess.Unlock()
	return true
}

// pruneExpiredIDsLocked drops expiredIDs entries old enough that "recently expired" no
// longer meaningfully applies, so the map can't grow for the server's entire lifetime.
func (m *Manager) pruneExpiredIDsLocked(now time.Time) {
	cutoff := 2 * m.ttl
	for id, evictedAt := range m.expiredIDs {
		if now.Sub(evictedAt) >= cutoff {
			delete(m.expiredIDs, id)
		}
	}
}
