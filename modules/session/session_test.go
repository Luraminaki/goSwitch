package session

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	config "goSwitch/modules/config"
	grid "goSwitch/modules/grid"
	"goSwitch/modules/internal/fakeclock"
)

const (
	// testTTLSeconds is the absolute session lifetime every test manager uses.
	testTTLSeconds = 1800
	// testIdleSeconds is the idle timeout every test manager uses (well under the TTL).
	testIdleSeconds = 300
	// testDim is the default board size new sessions get from testConfig.
	testDim = 3

	// pastTTL ages a session just beyond testTTLSeconds, so it counts as TTL-expired
	// while an id evicted one pastTTL ago is still remembered (under 2x the TTL).
	pastTTL = testTTLSeconds*time.Second + time.Minute
	// pastIdle is past testIdleSeconds but under testTTLSeconds: idle-expired only.
	pastIdle = 10 * time.Minute
)

// testEpoch is the fake clock's start; any fixed instant works, a fixed one keeps runs reproducible.
var testEpoch = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// testConfig returns the manager settings these tests use, with maxSessions slots.
func testConfig(maxSessions int) *config.Config {
	return &config.Config{
		Dim:                       testDim,
		Cheat:                     false,
		ToggleSequence:            []bool{true, false, true},
		AvailableToggleSequence:   grid.SupportedPatterns,
		MaxSessions:               maxSessions,
		SessionTTLSeconds:         testTTLSeconds,
		SessionIdleTimeoutSeconds: testIdleSeconds,
	}
}

// newTestManager returns a Manager capped at maxSessions, driven by a fake clock the
// test advances explicitly.
func newTestManager(maxSessions int) (*Manager, *fakeclock.Clock) {
	clock := fakeclock.New(testEpoch)
	return NewManager(testConfig(maxSessions), clock.Now), clock
}

// TestNewIDIsUniqueAndWellFormed checks IDs are 32 hex digits and do not repeat.
func TestNewIDIsUniqueAndWellFormed(t *testing.T) {
	const ids = 100 // enough draws to make an accidental duplicate visible
	seen := make(map[string]bool, ids)

	for range ids {
		id := NewID()
		if _, err := hex.DecodeString(id); err != nil {
			t.Fatalf("NewID() = %q is not valid hex: %v", id, err)
		}
		if len(id) != 32 {
			t.Fatalf("NewID() = %q has length %d, want 32", id, len(id))
		}
		if seen[id] {
			t.Fatalf("NewID() produced a duplicate: %q", id)
		}
		seen[id] = true
	}
}

// TestClaimCreatesThenTouchesSameSession checks a second claim returns the same session,
// touched.
func TestClaimCreatesThenTouchesSameSession(t *testing.T) {
	m, clock := newTestManager(10)

	sess, ok, _ := m.Claim("client-a")
	if !ok {
		t.Fatal("Claim() failed on an empty manager with capacity available")
	}
	sess.With(func(game *Game) {
		if game.Dim != 3 {
			t.Errorf("new session Dim = %d, want 3 (from config default)", game.Dim)
		}
	})

	clock.Advance(time.Minute)

	again, ok, _ := m.Claim("client-a")
	if !ok {
		t.Fatal("Claim() on an existing id failed")
	}
	if again != sess {
		t.Fatal("Claim() on an existing id returned a different *Session")
	}
	if !again.lastUpdatedAt.Equal(clock.Now()) {
		t.Fatalf("Claim() did not bump lastUpdatedAt: got %v, want %v", again.lastUpdatedAt, clock.Now())
	}

	if got := m.Count(); got != 1 {
		t.Errorf("Count() = %d, want 1", got)
	}
}

// TestClaimNeverReportsExpiredForLiveSession checks touching a live session is never an
// expiry.
func TestClaimNeverReportsExpiredForLiveSession(t *testing.T) {
	m, _ := newTestManager(10)

	_, ok, expired := m.Claim("a")
	if !ok || expired {
		t.Fatalf("first Claim(a) = ok=%v expired=%v, want ok=true expired=false", ok, expired)
	}

	_, ok, expired = m.Claim("a")
	if !ok || expired {
		t.Fatalf("second Claim(a) (still alive, never evicted) = ok=%v expired=%v, want ok=true expired=false", ok, expired)
	}
}

// TestClaimDoesNotReportExpiredForWaitingClientThatGraduates is a regression test: a
// client that only ever failed to get a slot while waiting -- and never had a real,
// since-evicted session -- must not be told "your session expired" once it finally
// gets one. Only a client whose own prior session was actually evicted should see that.
func TestClaimDoesNotReportExpiredForWaitingClientThatGraduates(t *testing.T) {
	m, clock := newTestManager(1)

	m.Claim("a") // takes the only slot

	if _, ok, expired := m.Claim("b"); ok || expired {
		t.Fatalf("Claim(b) while full = ok=%v expired=%v, want ok=false expired=false (b has never had a session)", ok, expired)
	}

	clock.Advance(pastTTL) // "a" is now TTL-expired, so a slot frees up

	sessB, ok, expired := m.Claim("b")
	if !ok {
		t.Fatal("Claim(b) should have succeeded once 'a' was evicted")
	}
	if expired {
		t.Fatal("Claim(b) reported expired=true, but 'b' was only ever waiting, never previously had a real session")
	}
	if sessB == nil {
		t.Fatal("Claim(b) returned a nil session despite ok=true")
	}
}

// TestClaimReportsExpiredForActuallyEvictedSession is the mirror case: a client whose
// own real session was evicted, then claims again, must be told so.
func TestClaimReportsExpiredForActuallyEvictedSession(t *testing.T) {
	m, clock := newTestManager(1)

	m.Claim("a")
	clock.Advance(pastTTL)

	// "b" takes the freed-up slot, evicting "a".
	if _, ok, _ := m.Claim("b"); !ok {
		t.Fatal("Claim(b) should have succeeded: 'a' is TTL-expired")
	}

	clock.Advance(pastTTL) // now "b" is TTL-expired too

	// "a" comes back and reclaims a slot; it really was evicted before, so expired=true.
	_, ok, expired := m.Claim("a")
	if !ok {
		t.Fatal("Claim(a) should have succeeded: 'b' is now TTL-expired")
	}
	if !expired {
		t.Fatal("Claim(a) reported expired=false, but 'a' really did have a prior session evicted")
	}
}

// TestClaimEnforcesMaxSessions checks a full manager refuses a new client.
func TestClaimEnforcesMaxSessions(t *testing.T) {
	m, _ := newTestManager(2)

	if _, ok, _ := m.Claim("a"); !ok {
		t.Fatal("Claim(a) should have succeeded")
	}
	if _, ok, _ := m.Claim("b"); !ok {
		t.Fatal("Claim(b) should have succeeded")
	}
	if _, ok, _ := m.Claim("c"); ok {
		t.Fatal("Claim(c) should have failed: manager is at capacity with no evictable session")
	}
	if got := m.Count(); got != 2 {
		t.Errorf("Count() = %d, want 2", got)
	}

	// Re-claiming an existing id must still work even at capacity.
	if _, ok, _ := m.Claim("a"); !ok {
		t.Fatal("Claim(a) on an existing id should succeed even at capacity")
	}
}

// TestClaimNeverEvictsWhileUnderCapacity checks expired sessions stay while there is room.
func TestClaimNeverEvictsWhileUnderCapacity(t *testing.T) {
	m, clock := newTestManager(2)

	m.Claim("a")
	clock.Advance(pastTTL) // "a" is now both TTL- and idle-expired

	// There is still a free slot (MaxSessions=2, only 1 session exists), so "a"
	// must NOT be purged just because a new id shows up.
	if _, ok, _ := m.Claim("b"); !ok {
		t.Fatal("Claim(b) should have succeeded (a free slot exists)")
	}
	if got := m.Count(); got != 2 {
		t.Fatalf("Count() = %d, want 2 -- expired session 'a' must not be purged while under capacity", got)
	}
}

// TestClaimEvictsExpiredOnlyAtCapacity checks a full manager evicts a session past its TTL.
func TestClaimEvictsExpiredOnlyAtCapacity(t *testing.T) {
	m, clock := newTestManager(1)

	sessA, _, _ := m.Claim("a")
	clock.Advance(pastTTL)

	// Manager is now at capacity (MaxSessions=1); "a" is TTL-expired, so it should
	// be reclaimed for the new id.
	if _, ok, _ := m.Claim("b"); !ok {
		t.Fatal("Claim(b) should have succeeded: 'a' is TTL-expired and should be purged")
	}
	if again, _, _ := m.Claim("a"); again == sessA {
		t.Fatal("'a' should have been evicted, not handed back")
	}
}

// TestClaimEvictsIdleOnlyAtCapacity checks a full manager evicts an idle session.
func TestClaimEvictsIdleOnlyAtCapacity(t *testing.T) {
	m, clock := newTestManager(1)

	m.Claim("a")
	clock.Advance(pastIdle) // past the idle timeout, well under the TTL

	if _, ok, _ := m.Claim("b"); !ok {
		t.Fatal("Claim(b) should have succeeded: 'a' is idle-expired and should be purged")
	}
}

// TestClaimRefusesWhenFullAndNothingEvictable checks live, active sessions are never
// evicted to make room.
func TestClaimRefusesWhenFullAndNothingEvictable(t *testing.T) {
	m, _ := newTestManager(1)

	m.Claim("a") // fresh: neither TTL- nor idle-expired

	if _, ok, _ := m.Claim("b"); ok {
		t.Fatal("Claim(b) should have failed: 'a' is fresh, nothing to evict")
	}
}

// TestClaimSkipsEvictingActivelyLockedSession is a regression test for a session-
// orphaning race: a session past its TTL/idle deadline that's still locked by an
// in-flight request (simulated here by claiming from inside sess.With) must not be
// deleted out from under it -- eviction should skip it and leave the new client
// waiting, rather than silently discarding the locked request's in-progress work.
func TestClaimSkipsEvictingActivelyLockedSession(t *testing.T) {
	m, clock := newTestManager(1)

	sess, _, _ := m.Claim("a")
	clock.Advance(pastTTL)

	sess.With(func(*Game) { // an in-flight handler mid-request on "a"
		if _, ok, _ := m.Claim("b"); ok {
			t.Fatal("Claim(b) should have failed: 'a' is expired but actively locked, so nothing was evictable")
		}
		if got := m.Count(); got != 1 {
			t.Fatalf("Count() = %d, want 1 -- the locked, in-use session must still be present", got)
		}
	})

	if _, ok, _ := m.Claim("b"); !ok {
		t.Fatal("Claim(b) should have succeeded once 'a' was no longer locked")
	}
}

// TestClaimConcurrentNeverExceedsCapacity hammers Claim with many goroutines and many
// distinct ids and asserts the manager never over-commits MaxSessions and never
// panics/deadlocks; run under -race it also checks the locking itself.
func TestClaimConcurrentNeverExceedsCapacity(t *testing.T) {
	const (
		maxSessions = 5  // well under goroutines, so most claims contend for a full manager
		goroutines  = 50 // distinct clients claiming concurrently
		claimsEach  = 20 // repeated claims per client, mixing creation and touches
	)

	m, _ := newTestManager(maxSessions)

	done := make(chan struct{})
	for i := range goroutines {
		go func() {
			defer func() { done <- struct{}{} }()
			id := fmt.Sprintf("client-%d", i)
			for range claimsEach {
				if sess, ok, _ := m.Claim(id); ok {
					sess.With(func(game *Game) { _ = game.Dim })
				}
			}
		}()
	}

	for range goroutines {
		<-done
	}

	if got := m.Count(); got > maxSessions {
		t.Fatalf("Count() = %d, want <= %d (MaxSessions) after concurrent Claim() calls", got, maxSessions)
	}
}

// TestClaimReplacesSessionPastTTL is a regression test: a session still in the map
// but past its TTL used to be served as if alive, with a cookie MaxAge of 0. Claim
// must treat it as expired and hand back a fresh one.
func TestClaimReplacesSessionPastTTL(t *testing.T) {
	m, clock := newTestManager(10)

	old, _, _ := m.Claim("a")
	clock.Advance(pastTTL)

	fresh, ok, expired := m.Claim("a")
	if !ok || !expired {
		t.Fatalf("Claim(a) past its TTL = ok=%v expired=%v, want ok=true expired=true", ok, expired)
	}
	if fresh == old {
		t.Fatal("Claim(a) past its TTL handed back the expired session")
	}
	if got := m.SessionMaxAge(fresh); got != testTTLSeconds*time.Second {
		t.Fatalf("SessionMaxAge(fresh) = %v, want the full TTL %v", got, testTTLSeconds*time.Second)
	}
}

// TestClaimServesLockedSessionPastTTL checks a past-TTL session held by an in-flight
// request is served as-is rather than evicted from under it.
func TestClaimServesLockedSessionPastTTL(t *testing.T) {
	m, clock := newTestManager(10)

	sess, _, _ := m.Claim("a")
	clock.Advance(pastTTL)

	var (
		again       *Session
		ok, expired bool
	)
	sess.With(func(*Game) { again, ok, expired = m.Claim("a") })

	if again != sess || !ok || expired {
		t.Fatalf("Claim(a) while locked = (same=%v, ok=%v, expired=%v), want the same session, ok, not expired", again == sess, ok, expired)
	}
}

// TestSessionMaxAgeFloorsAtZero checks a session past its TTL has zero time left.
func TestSessionMaxAgeFloorsAtZero(t *testing.T) {
	m, clock := newTestManager(10)

	sess, _, _ := m.Claim("a")
	clock.Advance(pastTTL)

	if got := m.SessionMaxAge(sess); got != 0 {
		t.Fatalf("SessionMaxAge() past the TTL = %v, want 0", got)
	}
}

// TestPruneExpiredIDs checks an evicted id is forgotten once it is older than twice
// the TTL, so a client returning that late is not told its session expired.
func TestPruneExpiredIDs(t *testing.T) {
	m, clock := newTestManager(1)

	m.Claim("a")
	clock.Advance(pastTTL)
	m.Claim("b") // evicts "a" and remembers it

	clock.Advance(2 * testTTLSeconds * time.Second) // "a"'s eviction is now stale; "b" is past its TTL

	if _, ok, expired := m.Claim("a"); !ok || expired {
		t.Fatalf("Claim(a) long after its eviction = ok=%v expired=%v, want ok=true expired=false", ok, expired)
	}
}

// TestValidID checks NewID's shape is accepted and every other shape refused.
func TestValidID(t *testing.T) {
	id := NewID()
	if !ValidID(id) {
		t.Fatalf("ValidID(%q) = false for a NewID() value", id)
	}

	for _, bad := range []string{
		"",
		"client-a",
		"0123456789ABCDEF0123456789ABCDEF",
		"0123456789abcdef0123456789abcde",
		"0123456789abcdef0123456789abcdef0",
		"0123456789abcdef0123456789abcdeg",
	} {
		if ValidID(bad) {
			t.Errorf("ValidID(%q) = true, want false", bad)
		}
	}
}
