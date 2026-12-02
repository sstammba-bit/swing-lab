// Package user tells who is making a request. The Remote Access Gate does
// the login but does not (yet) pass the username on, so the name comes
// from a header only when one is configured (SL_USER_HEADER, for when the
// Gate forwards it) and is otherwise the configured default user.
package user

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"sync"
)

type ctxKey struct{}

type Resolver struct {
	Header  string // e.g. X-Remote-User; empty = don't read a header
	Default string
	Ensure  func(ctx context.Context, username string) error

	mu   sync.Mutex
	seen map[string]bool
}

var valid = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

// Middleware puts the username in the request context and records the
// user the first time it appears.
func (rs *Resolver) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := rs.Default
		if rs.Header != "" {
			if h := r.Header.Get(rs.Header); valid.MatchString(h) {
				name = h
			}
		}
		rs.mu.Lock()
		known := rs.seen[name]
		rs.mu.Unlock()
		if !known && rs.Ensure != nil {
			if err := rs.Ensure(r.Context(), name); err != nil {
				log.Printf("recording user %q: %v", name, err)
				http.Error(w, "database unavailable", http.StatusServiceUnavailable)
				return
			}
			rs.mu.Lock()
			if rs.seen == nil {
				rs.seen = map[string]bool{}
			}
			rs.seen[name] = true
			rs.mu.Unlock()
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, name)))
	})
}

// Name returns the request's username.
func Name(ctx context.Context) string {
	if s, ok := ctx.Value(ctxKey{}).(string); ok {
		return s
	}
	return ""
}
