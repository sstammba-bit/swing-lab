// Package user tells who is making a request. The Remote Access Gate does
// the login and passes the user's name on (groundstation TASK-014) in a
// header (SL_USER_HEADER, X-Remote-User) together with a secret
// (X-Gate-Auth = SL_GATE_SECRET) proving it comes from the gate. Without a
// trusted name — no header, wrong secret, or a request let in without login
// from the home network — the configured default user is used.
package user

import (
	"context"
	"crypto/subtle"
	"log"
	"net/http"
	"regexp"
	"sync"
)

type ctxKey struct{}

type Resolver struct {
	Header  string // e.g. X-Remote-User; empty = don't read a header
	Secret  string // expected X-Gate-Auth value; empty = trust Header without proof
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
		if rs.Header != "" && rs.fromGate(r) {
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

// AuthHeader carries the gate's secret.
const AuthHeader = "X-Gate-Auth"

// fromGate tells whether the request proves it passed the gate.
func (rs *Resolver) fromGate(r *http.Request) bool {
	if rs.Secret == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get(AuthHeader)), []byte(rs.Secret)) == 1
}

// Name returns the request's username.
func Name(ctx context.Context) string {
	if s, ok := ctx.Value(ctxKey{}).(string); ok {
		return s
	}
	return ""
}
