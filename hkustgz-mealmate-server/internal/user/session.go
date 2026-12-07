// Package user manages local demo accounts, sessions and private profiles.
package user

import (
	"crypto/rand"
	"sync"
	"time"
)

type session struct {
	userID  string
	expires time.Time
}

// Sessions belongs to one server instance. Restarting it invalidates its tokens.
type Sessions struct {
	mu     sync.Mutex
	tokens map[string]session
}

func (s *Sessions) Issue(id string, now time.Time) (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens == nil {
		s.tokens = make(map[string]session)
	}
	for token, entry := range s.tokens {
		if !now.Before(entry.expires) {
			delete(s.tokens, token)
		}
	}
	token := rand.Text()
	expires := now.Add(24 * time.Hour)
	s.tokens[token] = session{id, expires}
	return token, expires
}
func (s *Sessions) Lookup(token string, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.tokens[token]
	if !ok {
		return ""
	}
	if !now.Before(entry.expires) {
		delete(s.tokens, token)
		return ""
	}
	return entry.userID
}
