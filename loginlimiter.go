package dashboardtemplate

import (
	"context"
	"sync"
	"time"
)

type loginLimiter struct {
	mu sync.Mutex

	accounts map[string]*loginAttempt
	ips      map[string]*loginAttempt
}

type loginAttempt struct {
	failures    int
	lastFailure time.Time
	blockedTill time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		accounts: make(map[string]*loginAttempt),
		ips:      make(map[string]*loginAttempt),
	}
}

// Allow returns whether authentication should be attempted.
func (l *loginLimiter) Allow(ctx context.Context, username, ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()

	account := l.accounts[username]
	if account != nil && now.Before(account.blockedTill) {
		return false
	}

	ipAttempt := l.ips[ip]
	if ipAttempt != nil && now.Before(ipAttempt.blockedTill) {
		return false
	}

	return true
}

func (l *loginLimiter) RecordFailure(
	ctx context.Context,
	username, ip string,
) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()

	l.recordFailure(l.accounts, username, now)
	l.recordFailure(l.ips, ip, now)
}

func (l *loginLimiter) RecordSuccess(
	ctx context.Context,
	username, ip string,
) {
	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.accounts, username)
	delete(l.ips, ip)
}

func (l *loginLimiter) recordFailure(
	m map[string]*loginAttempt,
	key string,
	now time.Time,
) {
	a := m[key]

	if a == nil {
		a = &loginAttempt{}
		m[key] = a
	}

	a.failures++
	a.lastFailure = now

	// Exponential backoff:
	// 1st failure: 0s
	// 2nd:         2s
	// 3rd:         4s
	// 4th:         8s
	// ...
	// capped at 15 minutes.
	delay := time.Duration(1<<min(a.failures-1, 9)) * time.Second

	if delay > 15*time.Minute {
		delay = 15 * time.Minute
	}

	a.blockedTill = now.Add(delay)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
