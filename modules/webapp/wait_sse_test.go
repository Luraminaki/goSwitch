package webapp

import (
	"context"
	"net/http"
	"testing"
	"time"

	utils "goSwitch/modules/utils"
)

// waitWatchdog bounds how long a test waits for a /wait stream to end before failing.
const waitWatchdog = 5 * time.Second

func TestCapacityAndSSEWait(t *testing.T) {
	app := newTestApp(t, oneSlot)
	app.fillOnlySlot(t)

	clientB := newClient(t)
	mustContain(t, "client B", app.joinGame(t, clientB).body, waitingMarker)

	app.clock.Advance(pastIdle) // the slot holder goes idle, so B's next poll can claim it

	res := mustDo(t, clientB, newRequest(t, http.MethodGet, app.srv.URL+"/wait", nil))
	mustContain(t, "GET /wait", res.body, readyEvent)

	body := app.joinGame(t, clientB).body
	mustNotContain(t, "client B after the wait", body, waitingMarker)
	// B only ever waited, so it must not be told a previous session expired.
	mustNotContain(t, "client B after the wait", body, expiredMarker)
}

func TestWaitWithoutCookieIsBadRequest(t *testing.T) {
	app := newTestApp(t, nil)

	if res := app.get(t, newClient(t), "/wait"); res.status != http.StatusBadRequest {
		t.Fatalf("GET /wait without a cookie = %d, want 400", res.status)
	}
}

// TestWaitReturnsOnClientDisconnect is a regression test for a goroutine/connection
// leak: Wait must return once its client goes away, releasing its waiting slot.
func TestWaitReturnsOnClientDisconnect(t *testing.T) {
	app := newTestApp(t, oneSlot)
	app.fillOnlySlot(t)

	clientB := newClient(t)
	app.joinGame(t, clientB)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	req := newRequest(t, http.MethodGet, app.srv.URL+"/wait", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := clientB.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-done:
	case <-time.After(waitWatchdog):
		t.Fatal("GET /wait did not return after the client disconnected")
	}
}

// TestWaitConnectionCapIsEnforced is a regression test for an unbounded-connections
// DoS vector: past MaxWaitingConnections, /wait must refuse new streams.
func TestWaitConnectionCapIsEnforced(t *testing.T) {
	const maxWaiting = 2 // parked streams allowed before /wait refuses more
	app := newTestApp(t, func(c *utils.Config) {
		c.MaxSessions = 1
		c.MaxWaitingConnections = maxWaiting
	})
	app.fillOnlySlot(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	for range maxWaiting {
		client := newClient(t)
		app.joinGame(t, client)
		req := newRequest(t, http.MethodGet, app.srv.URL+"/wait", nil).WithContext(ctx)
		go func() {
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
	}

	time.Sleep(300 * time.Millisecond) // let both background /wait streams start

	clientC := newClient(t)
	app.joinGame(t, clientC)
	if res := app.get(t, clientC, "/wait"); res.status != http.StatusServiceUnavailable {
		t.Fatalf("a /wait stream beyond MaxWaitingConnections=2 = %d, want 503", res.status)
	}
}
