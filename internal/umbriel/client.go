// Package umbriel talks to the Umbriel compositor over its IPC socket.
//
// The protocol is one JSON object per line, as described in Umbriel's
// docs/user/ipc.md: requests like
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
	"maps"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/sock"
)

// Window is the subset of a `windows` entry Oberon uses.
type Window struct {
	ID         string `json:"id"`
	AppID      string `json:"app_id"`
	Title      string `json:"title"`
	PID        int    `json:"pid"`
	Workspace  string `json:"workspace"` // workspace ID, not name
	Scratchpad string `json:"scratchpad"`
	Fullscreen bool   `json:"fullscreen"`
}

// Workspace is the subset of a `workspaces` entry Oberon uses.
type Workspace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Index   int    `json:"index"` // its place on the output, from 1
	Output  string `json:"output"`
	Active  bool   `json:"active"`
	Focused bool   `json:"focused"`
}

// Output is the subset of an `outputs` entry Oberon uses.
type Output struct {
	Name    string `json:"name"`
	Model   string `json:"model"`
	Enabled bool   `json:"enabled"`
	Powered bool   `json:"powered"`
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

// Action runs an Umbriel action with typed fields, for example
// Action(ctx, "workspace-switch", map[string]any{"workspace": "home"}).
//
// Umbriel drops a connection it couldn't serve within a second, which happens
// when it is busy drawing on a slow machine. A reset means it never read the
// request, so that one is sent again.
func (c *Client) Action(ctx context.Context, name string, fields map[string]any) error {
	req := map[string]any{"cmd": "action", "action": name}
	maps.Copy(req, fields)
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	for try := 1; ; try++ {
		err := c.send(ctx, line)
		reset := errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
		if !reset || try == 4 || ctx.Err() != nil {
			return err
		}
	}
}

func (c *Client) send(ctx context.Context, line []byte) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return fmt.Errorf("umbriel: connect: %w", err)
	}
	defer conn.Close()
	if c.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	}
	if _, err := conn.Write(line); err != nil {
		return fmt.Errorf("umbriel: write: %w", err)
	}
	reply, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(reply) == 0 {
		return fmt.Errorf("umbriel: read: %w", err)
	}
	var env struct {
		Err *string `json:"err"`
	}
	if err := json.Unmarshal(reply, &env); err != nil {
		return fmt.Errorf("umbriel: bad reply: %w", err)
	}
	if env.Err != nil {
		return &RequestError{Msg: *env.Err}
	}
	return nil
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
	if peer, err := sock.Peer(conn); err == nil && peer.Pid > 0 {
		if !c.pid.CompareAndSwap(0, peer.Pid) && c.pid.Load() != peer.Pid {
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
