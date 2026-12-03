package webapp

import (
	"net/http"
	"testing"

	utils "goSwitch/modules/utils"
)

func TestRateLimitBlocksExcessRequests(t *testing.T) {
	const attempts = 20 // far past a burst of 1, so throttling must kick in
	app := newTestApp(t, func(c *utils.Config) {
		c.RateLimitRequestsPerSecond = 1
		c.RateLimitBurst = 1
	})
	client := newClient(t)

	sawOK := false
	sawThrottled := false
	for i := 0; i < attempts && !sawThrottled; i++ {
		switch status := app.get(t, client, "/").status; status {
		case http.StatusOK:
			sawOK = true
		case http.StatusTooManyRequests:
			sawThrottled = true
		default:
			t.Fatalf("GET / = %d, want 200 or 429", status)
		}
	}

	if !sawOK {
		t.Fatal("expected at least one request to succeed before throttling kicked in")
	}
	if !sawThrottled {
		t.Fatal("expected the rate limiter to eventually respond with 429 Too Many Requests")
	}
}
