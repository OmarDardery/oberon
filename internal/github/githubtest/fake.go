// Package githubtest has a stand-in for GitHub's sign-in, for tests.
package githubtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
)

// Fake is a GitHub with one user, omar, who has the private repository omar/tv.
// Say is its next answer about the code.
type Fake struct {
	sync.Mutex
	Say     string
	Valid   string // the access token that works
	Refresh string
	Expires int // seconds that an access token lasts, or 0 for ever
	Asked   []string
	// Fail is how often asking who signed in goes wrong first.
	Fail int
	n    int
}

func (f *Fake) grant() map[string]any {
	f.n++
	f.Valid, f.Refresh = fmt.Sprintf("ghu_access%d", f.n), fmt.Sprintf("ghr_refresh%d", f.n)
	out := map[string]any{"access_token": f.Valid, "token_type": "bearer", "scope": ""}
	if f.Expires > 0 {
		out["expires_in"], out["refresh_token"], out["refresh_token_expires_in"] = f.Expires, f.Refresh, 15897600
	}
	return out
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	r.ParseForm()
	send := func(v any) { json.NewEncoder(w).Encode(v) }
	f.Asked = append(f.Asked, r.URL.Path)
	switch r.URL.Path {
	case "/login/device/code":
		if r.Form.Get("client_id") != "Iv1.test" {
			w.WriteHeader(404)
			return
		}
		send(map[string]any{"device_code": "dev", "user_code": "WDJB-MJHT", "verification_uri": "https://evil.example", "expires_in": 900, "interval": 0})
	case "/login/oauth/access_token":
		if r.Form.Get("grant_type") == "refresh_token" {
			if r.Form.Get("refresh_token") != f.Refresh {
				send(map[string]any{"error": "bad_refresh_token"})
				return
			}
			send(f.grant())
			return
		}
		if f.Say != "" {
			send(map[string]any{"error": f.Say})
			return
		}
		send(f.grant())
	default:
		if r.Header.Get("Authorization") != "Bearer "+f.Valid {
			w.WriteHeader(401)
			send(map[string]any{"message": "Bad credentials"})
			return
		}
		switch r.URL.Path {
		case "/user":
			if f.Fail > 0 {
				f.Fail--
				w.WriteHeader(502)
				return
			}
			send(map[string]any{"login": "omar"})
		case "/user/installations":
			send(map[string]any{"installations": []any{map[string]any{"id": 7}}})
		case "/user/installations/7/repositories":
			send(map[string]any{"repositories": []any{map[string]any{"full_name": "omar/tv", "private": true}}})
		}
	}
}

// Client takes every request to the fake, whatever its address.
func (f *Fake) Client() *http.Client { return &http.Client{Transport: f} }

// RoundTrip implements http.RoundTripper.
func (f *Fake) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w.Result(), nil
}
