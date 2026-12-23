// Package github lets a computer read private repositories, in one of two ways:
//
//   - A GitHub App that a person signs in to with a short code (the device
//     flow). It may only read the files of the repositories that the person
//     picks for it on GitHub. The App's client ID is public; there is no secret
//     to ship.
//   - A deploy key: this computer makes an SSH key, and a person adds its public
//     half to one repository.
//
// What it keeps is in files that only root can read.
package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/file"
)

// Access is one computer's access to GitHub.
type Access struct {
	// Dir is a folder that only root can read.
	Dir string
	// ClientID and App are the public client ID and the short name of the
	// GitHub App. Without them there is no signing in, only the key.
	ClientID, App string
	// KnownHosts holds github.com's SSH host keys.
	KnownHosts string
	// API and Web replace GitHub's addresses in tests.
	API, Web string
	// Changed is called when the state did.
	Changed func()
	// HTTP and Now are replaced in tests.
	HTTP *http.Client
	Now  func() time.Time

	fresh sync.Mutex // one refresh at a time

	mu    sync.Mutex
	state State
	stop  context.CancelFunc
}

// State is what the pages show.
type State struct {
	// CanSignIn is false when no GitHub App is set.
	CanSignIn bool `json:"canSignIn"`
	// User is who signed in.
	User string `json:"user,omitempty"`
	// Code has to be typed at URL before Expires.
	Code    string     `json:"code,omitempty"`
	URL     string     `json:"url,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
	// Error says why signing in didn't work, or that it ended.
	Error string `json:"error,omitempty"`
	// Pick is the page where a person picks the repositories the App may read.
	Pick string `json:"pick,omitempty"`
	// Key is the public half of this computer's deploy key.
	Key string `json:"key,omitempty"`
}

// ErrSignIn means that GitHub no longer accepts the sign-in.
var ErrSignIn = errors.New("GitHub no longer accepts this TV’s sign-in. Sign in again")

func (a *Access) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Access) web() string {
	if a.Web != "" {
		return a.Web
	}
	return "https://github.com"
}

func (a *Access) tokenPath() string { return filepath.Join(a.Dir, "github.json") }
func (a *Access) keyPath() string   { return filepath.Join(a.Dir, "deploy-key") }

// token is what signing in gave. A new pair replaces it at every refresh.
type token struct {
	User           string    `json:"user"`
	Access         string    `json:"access"`
	Expires        time.Time `json:"expires,omitzero"`
	Refresh        string    `json:"refresh,omitempty"`
	RefreshExpires time.Time `json:"refreshExpires,omitzero"`
}

// tokenPattern keeps anything else out of a header and out of Nix's settings.
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{10,1000}$`)

func (a *Access) load() (*token, error) {
	data, err := os.ReadFile(a.tokenPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t token
	if err := json.Unmarshal(data, &t); err != nil || !tokenPattern.MatchString(t.Access) {
		return nil, ErrSignIn
	}
	return &t, nil
}

func (a *Access) save(t token) error {
	data, _ := json.Marshal(t)
	return file.Write(a.tokenPath(), data, 0o600)
}

// State returns the state.
func (a *Access) State() State {
	a.mu.Lock()
	s := a.state
	t, _ := a.load()
	a.mu.Unlock()
	s.CanSignIn = a.ClientID != ""
	if t != nil {
		s.User = t.User
		if a.App != "" {
			s.Pick = a.web() + "/apps/" + a.App + "/installations/new"
		}
	}
	if pub, err := os.ReadFile(a.keyPath() + ".pub"); err == nil {
		s.Key = strings.TrimSpace(string(pub))
	}
	return s
}

func (a *Access) set(s State) {
	a.mu.Lock()
	a.state = s
	a.mu.Unlock()
	if a.Changed != nil {
		a.Changed()
	}
}

// answer is what GitHub's sign-in addresses say.
type answer struct {
	DeviceCode     string `json:"device_code"`
	UserCode       string `json:"user_code"`
	URL            string `json:"verification_uri"`
	ExpiresIn      int    `json:"expires_in"`
	Interval       int    `json:"interval"`
	AccessToken    string `json:"access_token"`
	RefreshToken   string `json:"refresh_token"`
	RefreshExpires int    `json:"refresh_token_expires_in"`
	Error          string `json:"error"`
	Description    string `json:"error_description"`
}

func (a *Access) do(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "oberon")
	c := a.HTTP
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("the TV can’t reach GitHub: %w", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrSignIn
	case resp.StatusCode/100 != 2 && json.Unmarshal(data, &answer{}) != nil, resp.StatusCode >= 500:
		return fmt.Errorf("GitHub answered with an error (%s). Try again later", resp.Status)
	}
	return json.Unmarshal(data, out)
}

func (a *Access) post(ctx context.Context, path string, form url.Values) (answer, error) {
	var out answer
	form.Set("client_id", a.ClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.web()+path, strings.NewReader(form.Encode()))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return out, a.do(req, &out)
}

func (a *Access) get(ctx context.Context, token, path string, out any) error {
	api := a.API
	if api == "" {
		api = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return a.do(req, out)
}

// SignIn asks GitHub for a code and waits in the background until a person has
// typed it there. The code is in the state.
func (a *Access) SignIn(ctx context.Context) error {
	if a.ClientID == "" {
		return errors.New("signing in to GitHub isn’t set up on this TV; use its key instead")
	}
	d, err := a.post(ctx, "/login/device/code", url.Values{})
	if err != nil {
		return err
	}
	if d.UserCode == "" || d.DeviceCode == "" {
		return fmt.Errorf("GitHub gave no code: %s", cmp.Or(d.Description, d.Error))
	}
	expires := a.now().Add(time.Duration(d.ExpiresIn) * time.Second)
	wait, stop := context.WithDeadline(context.Background(), expires)
	a.mu.Lock()
	if a.stop != nil {
		a.stop()
	}
	a.stop = stop
	a.mu.Unlock()
	a.set(State{Code: d.UserCode, URL: a.web() + "/login/device", Expires: &expires})
	go func() {
		defer stop()
		err := a.await(wait, d)
		if errors.Is(err, context.Canceled) {
			return // a newer code took over, or the person stopped it
		}
		if err != nil {
			a.set(State{Error: err.Error()})
			return
		}
		a.set(State{})
	}()
	return nil
}

func (a *Access) await(ctx context.Context, d answer) error {
	every := time.Duration(max(d.Interval, 1)) * time.Second
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errors.New("the code ran out. Get a new one")
			}
			return ctx.Err()
		case <-time.After(every):
		}
		r, err := a.post(ctx, "/login/oauth/access_token", url.Values{
			"device_code": {d.DeviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"},
		})
		if err != nil {
			continue // the network may come back before the code runs out
		}
		switch r.Error {
		case "":
			var who struct {
				Login string `json:"login"`
			}
			// GitHub has accepted the sign-in, so don't let one bad
			// answer throw it away.
			for {
				err := a.get(ctx, r.AccessToken, "/user", &who)
				if err == nil {
					break
				}
				if errors.Is(err, ErrSignIn) {
					return err
				}
				select {
				case <-ctx.Done():
					return err
				case <-time.After(every):
				}
			}
			// Both at once: nobody should see a code next to a name.
			a.mu.Lock()
			defer a.mu.Unlock()
			err := a.keep(r, who.Login)
			if err == nil {
				a.state = State{}
			}
			return err
		case "authorization_pending":
		case "slow_down":
			every = max(every+5*time.Second, time.Duration(r.Interval)*time.Second)
		case "expired_token", "token_expired":
			return errors.New("the code ran out. Get a new one")
		case "access_denied":
			return errors.New("GitHub says that you cancelled it")
		case "device_flow_disabled", "incorrect_client_credentials":
			return errors.New("the GitHub App of this TV isn’t set up for signing in with a code")
		default:
			return fmt.Errorf("GitHub said no: %s", cmp.Or(r.Description, r.Error))
		}
	}
}

func (a *Access) keep(r answer, user string) error {
	if !tokenPattern.MatchString(r.AccessToken) {
		return errors.New("GitHub’s answer makes no sense")
	}
	t := token{User: user, Access: r.AccessToken, Refresh: r.RefreshToken}
	if r.ExpiresIn > 0 {
		t.Expires = a.now().Add(time.Duration(r.ExpiresIn) * time.Second)
	}
	if r.RefreshExpires > 0 {
		t.RefreshExpires = a.now().Add(time.Duration(r.RefreshExpires) * time.Second)
	}
	return a.save(t)
}

// StopSignIn takes the code away.
func (a *Access) StopSignIn() {
	a.mu.Lock()
	if a.stop != nil {
		a.stop()
	}
	a.mu.Unlock()
	a.set(State{})
}

// SignOut forgets the sign-in. Only the person can take the App's access away on
// GitHub.
func (a *Access) SignOut() error {
	a.StopSignIn()
	// A renewal that is under way would write the sign-in again.
	a.fresh.Lock()
	defer a.fresh.Unlock()
	err := os.Remove(a.tokenPath())
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	a.set(State{})
	return err
}

// Token returns a token that works for a while, or "" when nobody signed in.
// GitHub's tokens last eight hours. A refresh gives a new token and a new
// refresh token, and both old ones stop working, so the new ones are on the
// disk before anything uses them. If that is cut off in between, or the TV was
// off for more than six months, it takes a new sign-in.
func (a *Access) Token(ctx context.Context) (string, error) {
	a.fresh.Lock()
	defer a.fresh.Unlock()
	t, err := a.load()
	if err != nil || t == nil {
		return "", err
	}
	if t.Expires.IsZero() || a.now().Add(15*time.Minute).Before(t.Expires) {
		return t.Access, nil
	}
	if t.Refresh == "" || (!t.RefreshExpires.IsZero() && a.now().After(t.RefreshExpires)) {
		return "", a.Ended()
	}
	r, err := a.post(ctx, "/login/oauth/access_token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}})
	if err != nil && !errors.Is(err, ErrSignIn) {
		return "", err
	}
	if err != nil || r.Error != "" {
		return "", a.Ended()
	}
	if err := a.keep(r, t.User); err != nil {
		return "", err
	}
	return r.AccessToken, nil
}

// Ended forgets a sign-in that GitHub no longer takes.
func (a *Access) Ended() error {
	_ = os.Remove(a.tokenPath())
	a.set(State{Error: ErrSignIn.Error() + "."})
	return ErrSignIn
}

// Repo is a repository that the App may read.
type Repo struct {
	Name    string `json:"name"` // OWNER/NAME
	Private bool   `json:"private"`
}

// Repos lists the repositories that the person picked for the App.
func (a *Access) Repos(ctx context.Context) ([]Repo, error) {
	tok, err := a.Token(ctx)
	if err != nil {
		return nil, err
	}
	if tok == "" {
		return nil, errors.New("sign in to GitHub first")
	}
	var in struct {
		Installations []struct {
			ID int64 `json:"id"`
		} `json:"installations"`
	}
	list := []Repo{}
	err = a.get(ctx, tok, "/user/installations?per_page=100", &in)
	for i := 0; err == nil && i < len(in.Installations); i++ {
		// Someone who gives it more than this types the name instead.
		for page := 1; err == nil && page <= 3; page++ {
			var out struct {
				Repositories []struct {
					FullName string `json:"full_name"`
					Private  bool   `json:"private"`
				} `json:"repositories"`
			}
			err = a.get(ctx, tok, "/user/installations/"+strconv.FormatInt(in.Installations[i].ID, 10)+"/repositories?per_page=100&page="+strconv.Itoa(page), &out)
			for _, r := range out.Repositories {
				list = append(list, Repo{Name: r.FullName, Private: r.Private})
			}
			if len(out.Repositories) < 100 {
				break
			}
		}
	}
	if errors.Is(err, ErrSignIn) {
		return nil, a.Ended()
	}
	slices.SortFunc(list, func(x, y Repo) int { return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)) })
	return list, err
}

// MakeKey makes the deploy key, unless there is one, and returns its public
// half.
func (a *Access) MakeKey(ctx context.Context) (string, error) {
	if _, err := os.Stat(a.keyPath()); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(a.Dir, 0o700); err != nil {
			return "", err
		}
		out, err := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "oberon", "-f", a.keyPath()).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("making a key failed: %w: %s", err, out)
		}
		if a.Changed != nil {
			a.Changed()
		}
	}
	pub, err := os.ReadFile(a.keyPath() + ".pub")
	return strings.TrimSpace(string(pub)), err
}

// Env are the environment variables that let Nix read a repository of owner.
// They reach only Nix and the git and ssh it starts, never a command line, a
// log or the Nix store.
func (a *Access) Env(ctx context.Context, owner string, key bool) ([]string, error) {
	if key {
		return []string{"GIT_SSH_COMMAND=ssh -i " + a.keyPath() + " -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=" + a.KnownHosts}, nil
	}
	tok, err := a.Token(ctx)
	if err != nil || tok == "" {
		return nil, err
	}
	conf := "access-tokens = github.com/" + owner + "=" + tok
	if old := os.Getenv("NIX_CONFIG"); old != "" {
		conf = old + "\n" + conf
	}
	return []string{"NIX_CONFIG=" + conf}, nil
}
