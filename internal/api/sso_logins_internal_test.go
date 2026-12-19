package api

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func (s *Server) addLoginForTest(state, client string, now time.Time) int {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	code := s.admitLoginLocked(client, now)
	if code == 0 {
		s.logins[state] = loginAttempt{Expires: now.Add(5 * time.Minute), Client: client}
		s.loginCounts[client]++
	}
	return code
}

// One address holds at most twice the start rate in flight; a redeemed or expired login
// frees its slot, and another address is unaffected.
func TestLoginsCapEachAddress(t *testing.T) {
	s := &Server{ssoStartRate: 2}
	now := time.Now()
	for i := range 4 {
		if code := s.addLoginForTest(fmt.Sprint("s", i), "office", now); code != 0 {
			t.Fatalf("login %d refused: %d", i+1, code)
		}
	}
	if code := s.addLoginForTest("s4", "office", now); code != http.StatusTooManyRequests {
		t.Fatalf("fifth in-flight login from one address: %d, want 429", code)
	}
	if code := s.addLoginForTest("x", "elsewhere", now); code != 0 {
		t.Fatalf("another address refused: %d", code)
	}
	s.loginMu.Lock()
	s.dropLoginLocked("s0", s.logins["s0"])
	s.loginMu.Unlock()
	if code := s.addLoginForTest("s5", "office", now); code != 0 {
		t.Fatalf("a redeemed login did not free its slot: %d", code)
	}
	if code := s.addLoginForTest("s6", "office", now.Add(6*time.Minute)); code != 0 {
		t.Fatalf("expired logins did not free their slots: %d", code)
	}
}

// A distributed fill cannot evict in-flight logins: once full, new starts get 503 and
// every login already started is still there.
func TestLoginsFullRefusesAndKeepsInFlight(t *testing.T) {
	s := &Server{ssoStartRate: 300}
	now := time.Now()
	for i := range 200 {
		s.addLoginForTest(fmt.Sprint("office-", i), "office", now)
	}
	for i := 200; i < loginAttemptsCap; i++ {
		if code := s.addLoginForTest(fmt.Sprint("flood-", i), fmt.Sprint("flood-", i%100), now); code != 0 {
			t.Fatalf("fill %d refused early: %d", i, code)
		}
	}
	if code := s.addLoginForTest("late", "newcomer", now.Add(time.Second)); code != http.StatusServiceUnavailable {
		t.Fatalf("start into a full table: %d, want 503", code)
	}
	for i := range 200 {
		if _, ok := s.logins[fmt.Sprint("office-", i)]; !ok {
			t.Fatalf("in-flight office login %d was evicted", i)
		}
	}
}
