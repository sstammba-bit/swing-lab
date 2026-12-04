package user

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResolverTrustsOnlyTheGate(t *testing.T) {
	rs := &Resolver{Header: "X-Remote-User", Secret: "s3cret", Default: "sam"}
	var got string
	h := rs.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = Name(r.Context()) }))
	for _, c := range []struct{ user, auth, want string }{
		{"bob", "s3cret", "bob"},  // signed in through the gate
		{"bob", "wrong", "sam"},   // name without the right proof
		{"bob", "", "sam"},        // name without proof
		{"", "s3cret", "sam"},     // trusted network: no user
		{"b|ad", "s3cret", "sam"}, // invalid name
	} {
		req := httptest.NewRequest("GET", "/", nil)
		if c.user != "" {
			req.Header.Set("X-Remote-User", c.user)
		}
		if c.auth != "" {
			req.Header.Set(AuthHeader, c.auth)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if got != c.want {
			t.Errorf("user %q auth %q: got %q, want %q", c.user, c.auth, got, c.want)
		}
	}
}
