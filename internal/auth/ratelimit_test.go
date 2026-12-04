package auth

import (
	"testing"
	"time"
)

func TestRateLimiter(t *testing.T) {
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	limiter := NewRateLimiter(2, time.Minute)
	limiter.now = func() time.Time { return clock }

	if ok, _ := limiter.Check("ip|admin"); !ok {
		t.Fatal("first attempt must be allowed")
	}
	limiter.Fail("ip|admin")
	limiter.Fail("ip|admin")
	if ok, retry := limiter.Check("ip|admin"); ok {
		t.Fatal("third attempt must be blocked")
	} else if retry <= 0 || retry > time.Minute {
		t.Fatalf("retry after = %s", retry)
	}
	clock = clock.Add(time.Minute + time.Second)
	if ok, _ := limiter.Check("ip|admin"); !ok {
		t.Fatal("attempt must be allowed after the window")
	}
	limiter.Reset("ip|admin")
	if ok, _ := limiter.Check("ip|admin"); !ok {
		t.Fatal("reset must clear the window")
	}
}
