package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/github/githubtest"
)

func setup(t *testing.T) (*Access, *githubtest.Fake) {
	f := &githubtest.Fake{Expires: 28800}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	a := &Access{Dir: filepath.Join(t.TempDir(), "s"), ClientID: "Iv1.test", App: "oberon-tv", API: srv.URL, Web: srv.URL}
	return a, f
}

func settle(t *testing.T, a *Access, done func(State) bool) State {
	t.Helper()
	for range 100 {
		if s := a.State(); done(s) {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("stuck: %+v", a.State())
	return State{}
}

func TestSignIn(t *testing.T) {
	ctx := t.Context()
	a, f := setup(t)
	f.Say = "authorization_pending"
	if tok, err := a.Token(ctx); tok != "" || err != nil {
		t.Fatal(tok, err)
	}
	if err := a.SignIn(ctx); err != nil {
		t.Fatal(err)
	}
	// The address is GitHub's own, whatever the answer says.
	if s := a.State(); s.Code != "WDJB-MJHT" || s.URL != a.Web+"/login/device" || s.Expires == nil || s.User != "" {
		t.Fatalf("%+v", s)
	}
	f.Lock()
	f.Say = ""
	f.Unlock()
	s := settle(t, a, func(s State) bool { return s.User != "" })
	if s.User != "omar" || s.Code != "" || !strings.HasSuffix(s.Pick, "/apps/oberon-tv/installations/new") {
		t.Fatalf("%+v", s)
	}
	if list, err := a.Repos(ctx); err != nil || len(list) != 1 || list[0] != (Repo{"omar/tv", true}) {
		t.Fatal(list, err)
	}
	if fi, _ := os.Stat(a.tokenPath()); fi.Mode().Perm() != 0o600 {
		t.Error(fi.Mode())
	}
	env, err := a.Env(ctx, "omar", false)
	if err != nil || len(env) != 1 || !strings.HasSuffix(env[0], "access-tokens = github.com/omar=ghu_access1") {
		t.Error(env, err)
	}
	if data, _ := json.Marshal(s); strings.Contains(string(data), "ghu_") {
		t.Error("the state has the token")
	}
	if a.SignOut() != nil || a.State().User != "" {
		t.Error("still signed in")
	}
}

func TestCodeProblems(t *testing.T) {
	for say, want := range map[string]string{"expired_token": "ran out", "access_denied": "cancelled", "device_flow_disabled": "isn’t set up", "odd": "odd"} {
		a, f := setup(t)
		f.Say = say
		if err := a.SignIn(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s := settle(t, a, func(s State) bool { return s.Error != "" }); !strings.Contains(s.Error, want) || s.Code != "" {
			t.Errorf("%s: %+v", say, s)
		}
	}
	a, _ := setup(t)
	a.ClientID = ""
	if a.SignIn(t.Context()) == nil || a.State().CanSignIn {
		t.Error("signed in without an App")
	}
}

func TestRefresh(t *testing.T) {
	ctx := t.Context()
	a, f := setup(t)
	now := time.Now()
	a.Now = func() time.Time { return now }
	if err := a.keep(answer{AccessToken: "ghu_access0", RefreshToken: "ghr_refresh0", ExpiresIn: 28800, RefreshExpires: 15897600}, "omar"); err != nil {
		t.Fatal(err)
	}
	f.Valid, f.Refresh = "ghu_access0", "ghr_refresh0"
	if tok, err := a.Token(ctx); tok != "ghu_access0" || err != nil {
		t.Fatal(tok, err)
	}
	now = now.Add(8 * time.Hour)
	if tok, err := a.Token(ctx); tok != "ghu_access1" || err != nil {
		t.Fatal(tok, err)
	}
	// It is on the disk, for the next start.
	if t1, _ := a.load(); t1.Access != "ghu_access1" || t1.Refresh != "ghr_refresh1" || t1.User != "omar" {
		t.Fatalf("%+v", t1)
	}
	// Without the internet the sign-in stays.
	web := a.Web
	a.Web = "http://127.0.0.1:1"
	now = now.Add(8 * time.Hour)
	if _, err := a.Token(ctx); err == nil || errors.Is(err, ErrSignIn) || a.State().User != "omar" {
		t.Fatal(err)
	}
	a.Web = web
	// Someone took the access away on GitHub.
	f.Refresh = "gone"
	if _, err := a.Token(ctx); !errors.Is(err, ErrSignIn) {
		t.Fatal(err)
	}
	if s := a.State(); s.User != "" || !strings.Contains(s.Error, "Sign in again") {
		t.Fatalf("%+v", s)
	}
	// Off for more than six months.
	a.keep(answer{AccessToken: "ghu_access5", RefreshToken: "ghr_refresh5", ExpiresIn: 28800, RefreshExpires: 15897600}, "omar")
	now = now.Add(200 * 24 * time.Hour)
	n := len(f.Asked)
	if _, err := a.Token(ctx); !errors.Is(err, ErrSignIn) || len(f.Asked) != n {
		t.Fatal(err)
	}
	// An App whose tokens don't run out has nothing to refresh.
	a.keep(answer{AccessToken: "ghu_forever"}, "omar")
	now = now.Add(2000 * 24 * time.Hour)
	if tok, err := a.Token(ctx); tok != "ghu_forever" || err != nil {
		t.Fatal(tok, err)
	}
	// Revoked, noticed when it is used.
	if _, err := a.Repos(ctx); !errors.Is(err, ErrSignIn) || a.State().User != "" {
		t.Fatal(err)
	}
}

func TestBadTokensStayOut(t *testing.T) {
	a, _ := setup(t)
	if a.keep(answer{AccessToken: "x\naccess-tokens = evil"}, "") == nil {
		t.Error("kept a token with a line break")
	}
	os.MkdirAll(a.Dir, 0o700)
	os.WriteFile(a.tokenPath(), []byte("half"), 0o600)
	if _, err := a.Token(context.Background()); !errors.Is(err, ErrSignIn) {
		t.Error(err)
	}
}

// One failed answer doesn't throw away a sign-in that was accepted.
func TestSignInTriesAgain(t *testing.T) {
	a, f := setup(t)
	f.Fail = 1
	if err := a.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := settle(t, a, func(s State) bool { return s.User != "" || s.Error != "" }); s.User != "omar" {
		t.Fatalf("%+v", s)
	}
}

type during func(*http.Request) (*http.Response, error)

func (d during) RoundTrip(r *http.Request) (*http.Response, error) { return d(r) }

// Signing out while the token is renewed stays signed out.
func TestSignOutDuringRefresh(t *testing.T) {
	a, f := setup(t)
	if err := a.keep(answer{AccessToken: "ghu_access0", RefreshToken: "ghr_refresh0", ExpiresIn: 1, RefreshExpires: 9999}, "omar"); err != nil {
		t.Fatal(err)
	}
	f.Valid, f.Refresh = "ghu_access0", "ghr_refresh0"
	out := make(chan error, 1)
	a.HTTP = &http.Client{Transport: during(func(r *http.Request) (*http.Response, error) {
		go func() { out <- a.SignOut() }()
		time.Sleep(100 * time.Millisecond)
		return f.RoundTrip(r)
	})}
	if _, err := a.Token(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-out; err != nil {
		t.Fatal(err)
	}
	if u := a.State().User; u != "" {
		t.Fatal("signed in again as", u)
	}
}
