package user

import (
	"testing"
	"time"
)

func TestSessionExpiry(t *testing.T) {
	var s Sessions
	now := time.Now().UTC()
	token, expires := s.Issue("a", now)
	if !expires.Equal(now.Add(24 * time.Hour)) {
		t.Fatal(expires)
	}
	if id := s.Lookup(token, expires.Add(-time.Nanosecond)); id != "a" {
		t.Fatal("expired early")
	}
	if id := s.Lookup(token, expires); id != "" {
		t.Fatal("accepted expired token")
	}
}
