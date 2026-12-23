package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/OmarDardery/oberon/internal/sock"
)

type uidKey struct{}

// Request is the body of every POST.
type Request struct {
	PIN     string `json:"pin,omitempty"`
	Package string `json:"package,omitempty"`
	Unfree  bool   `json:"unfree,omitempty"`
	// Packages are the apps of a backup.
	Packages []string `json:"packages,omitempty"`
	// Repo, and Key to read it with this computer's key.
	Repo string `json:"repo,omitempty"`
	Key  bool   `json:"key,omitempty"`
	// Output and Commit are what the person chose from Look's answer.
	Output string `json:"output,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Later leaves an update for the next start.
	Later bool `json:"later,omitempty"`
}

// Handler serves the socket. Root needs no PIN: it could change the system
// anyway.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if uid, _ := r.Context().Value(uidKey{}).(int); uid != 0 {
			// Only the home screen asks for this all the time.
			s.saw()
		}
		reply(w, s.Status(ctx, since), nil)
	})
	locked := func(fn func(context.Context, Request) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var q Request
			if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&q); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			if uid, _ := r.Context().Value(uidKey{}).(int); uid != 0 {
				if err := s.pin.Check(q.PIN); err != nil {
					reply(w, nil, err)
					return
				}
			}
			v, err := fn(r.Context(), q)
			reply(w, v, err)
		}
	}
	mux.HandleFunc("POST /install", locked(func(_ context.Context, q Request) (any, error) { return s.Install(q.Package, q.Unfree) }))
	mux.HandleFunc("POST /restore", locked(func(_ context.Context, q Request) (any, error) { return s.Restore(q.Packages) }))
	mux.HandleFunc("POST /remove", locked(func(_ context.Context, q Request) (any, error) { return s.Remove(q.Package) }))
	mux.HandleFunc("POST /update", locked(func(_ context.Context, q Request) (any, error) { return s.Update(q.Later) }))
	mux.HandleFunc("POST /look", locked(func(ctx context.Context, q Request) (any, error) { return s.Look(ctx, q.Repo, q.Key) }))
	mux.HandleFunc("POST /connect", locked(func(_ context.Context, q Request) (any, error) {
		return s.Connect(q.Repo, q.Key, q.Output, q.Commit)
	}))
	mux.HandleFunc("POST /disconnect", locked(func(context.Context, Request) (any, error) { return s.Disconnect() }))
	mux.HandleFunc("POST /back", locked(func(context.Context, Request) (any, error) { return s.Back() }))
	mux.HandleFunc("POST /sync-if-new", locked(func(ctx context.Context, _ Request) (any, error) { return s.SyncIfNew(ctx) }))
	mux.HandleFunc("POST /signin", locked(func(ctx context.Context, _ Request) (any, error) { return ok, s.Access.SignIn(ctx) }))
	mux.HandleFunc("POST /signin-stop", locked(func(context.Context, Request) (any, error) { s.Access.StopSignIn(); return ok, nil }))
	mux.HandleFunc("POST /signout", locked(func(context.Context, Request) (any, error) { return ok, s.Access.SignOut() }))
	mux.HandleFunc("POST /repos", locked(func(ctx context.Context, _ Request) (any, error) { return s.Access.Repos(ctx) }))
	mux.HandleFunc("POST /deploy-key", locked(func(ctx context.Context, _ Request) (any, error) { return s.Access.MakeKey(ctx) }))
	// For the parts of Oberon that keep something behind the PIN themselves.
	mux.HandleFunc("POST /pin", locked(func(context.Context, Request) (any, error) { return ok, nil }))
	// Anyone at the TV can pull its plug, so these need no PIN.
	mux.HandleFunc("POST /restart", func(w http.ResponseWriter, r *http.Request) { reply(w, ok, s.Restart(false)) })
	mux.HandleFunc("POST /poweroff", func(w http.ResponseWriter, r *http.Request) { reply(w, ok, s.Restart(true)) })
	return mux
}

// saw notes that the home screen is there.
func (s *Service) saw() {
	s.mu.Lock()
	s.seen = time.Now()
	s.mu.Unlock()
}

// ok is an answer with nothing to say.
var ok = struct{}{}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, ErrPIN):
			code = http.StatusForbidden
		case errors.Is(err, ErrBusy):
			code = http.StatusConflict
		case errors.Is(err, ErrUnknown):
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		v = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(v)
}

// Serve listens on a Unix socket for the given users and root. Anyone may
// connect; who it is comes from the kernel.
func (s *Service) Serve(ctx context.Context, path string, uids []int) error {
	_ = os.Remove(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			uid := -1
			if cred, err := sock.Peer(c); err == nil {
				uid = int(cred.Uid)
			}
			return context.WithValue(ctx, uidKey{}, uid)
		},
	}
	h := srv.Handler
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uid, known := r.Context().Value(uidKey{}).(int); !known || (uid != 0 && !slices.Contains(uids, uid)) {
			http.Error(w, "not for this user", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Client talks to the service.
type Client struct{ sock *sock.Client }

// NewClient uses the service's socket.
func NewClient(socket string) *Client {
	return &Client{sock.NewClient(socket, "the app installer isn’t running:")}
}

// Status is Service.Status.
func (c *Client) Status(ctx context.Context, since int64) (Status, error) {
	var st Status
	err := c.sock.Do(ctx, "GET", "/status?since="+strconv.FormatInt(since, 10), nil, &st)
	return st, err
}

// Do sends a request, such as "install", and reads its answer into out, which
// may be nil.
func (c *Client) Do(ctx context.Context, action string, q Request, out any) error {
	return c.sock.Do(ctx, "POST", "/"+action, q, out)
}
