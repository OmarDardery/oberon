// Package umbriel talks to the Umbriel compositor over its IPC socket.
//
// The protocol is one JSON object per line, as described in Umbriel's
// docs/user/ipc.md: requests like {"cmd":"windows"} or
// {"cmd":"action","action":"workspace-switch","workspace":"home"}, replies
// {"ok":...} or {"err":"..."}, and {"cmd":"subscribe","events":[...]} for a
// stream of {"event":"<family>","data":...} snapshots.
package umbriel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// Window is the subset of a `windows` entry Oberon uses.
type Window struct {
	ID         string `json:"id"`
	AppID      string `json:"app_id"`
	Title      string `json:"title"`
	PID        int    `json:"pid"`
	Workspace  string `json:"workspace"` // workspace ID, not name
	Scratchpad string `json:"scratchpad"`
	Output     string `json:"output"`
	Active     bool   `json:"active"`
	Focused    bool   `json:"focused"`
	Fullscreen bool   `json:"fullscreen"`
	Visible    bool   `json:"visible"`
	Floating   bool   `json:"floating"`
}

// Workspace is the subset of a `workspaces` entry Oberon uses.
type Workspace struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Named         bool   `json:"named"`
	Output        string `json:"output"`
	Active        bool   `json:"active"`
	Focused       bool   `json:"focused"`
	FocusedWindow string `json:"focused_window"`
}

// Output is the subset of an `outputs` entry Oberon uses.
type Output struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Powered bool   `json:"powered"`
	Focused bool   `json:"focused"`
}

// Theme is the `theme` event payload. Colours are "#RRGGBBAA".
type Theme struct {
	Background      string `json:"background"`
	TextPrimary     string `json:"text_primary"`
	TextMuted       string `json:"text_muted"`
	AccentPrimary   string `json:"accent_primary"`
	AccentSecondary string `json:"accent_secondary"`
	Error           string `json:"error"`
	CornerRadius    int    `json:"corner_radius"`
}

// Event is one snapshot from a subscription.
type Event struct {
	Family string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

// SocketPath finds Umbriel's IPC socket the way its docs describe.
func SocketPath() (string, error) {
	if p := os.Getenv("UMBRIEL_SOCKET"); p != "" {
		return p, nil
	}
	rt := os.Getenv("XDG_RUNTIME_DIR")
	wd := os.Getenv("WAYLAND_DISPLAY")
	if rt == "" || wd == "" {
		return "", errors.New("umbriel: UMBRIEL_SOCKET is not set, and XDG_RUNTIME_DIR or WAYLAND_DISPLAY is missing")
	}
	return filepath.Join(rt, "umbriel-"+wd+".sock"), nil
}

// Client sends one-shot requests. Each request uses its own connection, so a
// Client is safe for concurrent use.
type Client struct {
	Path    string
	Timeout time.Duration

	pid atomic.Int32 // the compositor's process, from the first subscription
}

// ErrReplaced means another compositor process now answers on the socket:
// the first one crashed or was restarted, and its windows are gone.
var ErrReplaced = errors.New("umbriel: the compositor was restarted")

// peerPID is the process on the other end of a Unix socket.
func peerPID(conn net.Conn) (int32, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Pid, nil
}

// NewClient finds the socket and returns a client for it.
func NewClient() (*Client, error) {
	p, err := SocketPath()
	if err != nil {
		return nil, err
	}
	return &Client{Path: p, Timeout: 5 * time.Second}, nil
}

// RequestError is an {"err": "..."} reply.
type RequestError struct{ Msg string }

func (e *RequestError) Error() string { return "umbriel: " + e.Msg }

// Do sends one request and decodes the "ok" value into out (if not nil).
// Umbriel drops a connection it couldn't serve within a second, which happens
// when it is busy drawing on a slow machine. A reset means it never read the
// request, so that one is sent again.
func (c *Client) Do(ctx context.Context, req map[string]any, out any) error {
	for try := 1; ; try++ {
		err := c.do(ctx, req, out)
		reset := errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
		if !reset || try == 4 || ctx.Err() != nil {
			return err
		}
	}
}

func (c *Client) do(ctx context.Context, req map[string]any, out any) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return fmt.Errorf("umbriel: connect: %w", err)
	}
	defer conn.Close()
	if c.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("umbriel: write: %w", err)
	}
	r := bufio.NewReaderSize(conn, 64*1024)
	reply, err := r.ReadBytes('\n')
	if err != nil && len(reply) == 0 {
		return fmt.Errorf("umbriel: read: %w", err)
	}
	var env struct {
		OK  json.RawMessage `json:"ok"`
		Err *string         `json:"err"`
	}
	if err := json.Unmarshal(reply, &env); err != nil {
		return fmt.Errorf("umbriel: bad reply: %w", err)
	}
	if env.Err != nil {
		return &RequestError{Msg: *env.Err}
	}
	if out != nil && len(env.OK) > 0 {
		return json.Unmarshal(env.OK, out)
	}
	return nil
}

// Action runs an Umbriel action with typed fields, for example
// Action(ctx, "workspace-switch", map[string]any{"workspace": "home"}).
func (c *Client) Action(ctx context.Context, name string, fields map[string]any) error {
	req := map[string]any{"cmd": "action", "action": name}
	for k, v := range fields {
		req[k] = v
	}
	return c.Do(ctx, req, nil)
}

// Windows lists windows.
func (c *Client) Windows(ctx context.Context) ([]Window, error) {
	var w []Window
	return w, c.Do(ctx, map[string]any{"cmd": "windows"}, &w)
}

// Workspaces lists workspaces.
func (c *Client) Workspaces(ctx context.Context) ([]Workspace, error) {
	var w []Workspace
	return w, c.Do(ctx, map[string]any{"cmd": "workspaces"}, &w)
}

// Outputs lists outputs.
func (c *Client) Outputs(ctx context.Context) ([]Output, error) {
	var o []Output
	return o, c.Do(ctx, map[string]any{"cmd": "outputs"}, &o)
}

// SwitchWorkspace switches to a named workspace, creating it if needed.
func (c *Client) SwitchWorkspace(ctx context.Context, name string) error {
	return c.Action(ctx, "workspace-switch", map[string]any{"workspace": name, "create": true})
}

// Subscribe opens a subscription and sends every event to fn until ctx ends
// or the connection drops. It returns the error that ended it, or ErrReplaced
// if a different compositor process answers than last time.
func (c *Client) Subscribe(ctx context.Context, families []string, fn func(Event)) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return fmt.Errorf("umbriel: connect: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if pid, err := peerPID(conn); err == nil && pid > 0 {
		if !c.pid.CompareAndSwap(0, pid) && c.pid.Load() != pid {
			return ErrReplaced
		}
	}
	line, _ := json.Marshal(map[string]any{"cmd": "subscribe", "events": families})
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("umbriel: write: %w", err)
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		if ev.Family == "" {
			var e struct {
				Err *string `json:"err"`
			}
			if json.Unmarshal(sc.Bytes(), &e) == nil && e.Err != nil {
				return &RequestError{Msg: *e.Err}
			}
			continue
		}
		fn(ev)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("umbriel: subscription closed")
}
