package api

import (
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	loginAttempts = 5
	loginWindow   = time.Minute
)

// limiter counts login attempts per client. An attempt counts when it starts,
// so parallel guesses cannot get past the limit.
type limiter struct {
	mu       sync.Mutex
	attempts map[string]attempts
}

type attempts struct {
	count int
	until time.Time
}

// start reports whether the client may try now, and counts the attempt.
func (l *limiter) start(client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for c, a := range l.attempts {
		if now.After(a.until) {
			delete(l.attempts, c)
		}
	}
	a, ok := l.attempts[client]
	if !ok {
		a.until = now.Add(loginWindow)
	}
	if a.count >= loginAttempts {
		return false
	}
	a.count++
	if l.attempts == nil {
		l.attempts = map[string]attempts{}
	}
	l.attempts[client] = a
	return true
}

func (l *limiter) reset(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, client)
}

func clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
