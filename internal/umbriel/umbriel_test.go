package umbriel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
)

// fakeUmbriel answers requests like Umbriel's IPC socket.
func fakeUmbriel(t *testing.T, handle func(req map[string]any) string) string {
	path := filepath.Join(t.TempDir(), "umbriel.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req map[string]any
					json.Unmarshal(sc.Bytes(), &req)
					c.Write([]byte(handle(req) + "\n"))
				}
			}()
		}
	}()
	return path
}

func TestDoAndAction(t *testing.T) {
	var got map[string]any
	path := fakeUmbriel(t, func(req map[string]any) string {
		switch req["cmd"] {
		case "windows":
			return `{"ok":[{"id":"w1","app_id":"oberon.tv","pid":42,"workspace":"ws-3","fullscreen":true}]}`
		case "action":
			got = req
			if req["action"] == "bogus" {
				return `{"err":"unknown action"}`
			}
			return `{"ok":null}`
		}
		return `{"err":"?"}`
	})
	c := &Client{Path: path, Timeout: time.Second}
	ctx := context.Background()
	w, err := c.Windows(ctx)
	if err != nil || len(w) != 1 || w[0].PID != 42 || !w[0].Fullscreen || w[0].Workspace != "ws-3" {
		t.Fatalf("windows: %+v %v", w, err)
	}
	if err := c.SwitchWorkspace(ctx, "home"); err != nil {
		t.Fatal(err)
	}
	if got["action"] != "workspace-switch" || got["workspace"] != "home" || got["create"] != true {
		t.Fatalf("request %v", got)
	}
	err = c.Action(ctx, "bogus", nil)
	var re *RequestError
	if err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Fatalf("want error, got %v", err)
	}
	_ = re
}

func TestSubscribe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	l, _ := net.Listen("unix", path)
	defer l.Close()
	go func() {
		c, _ := l.Accept()
		defer c.Close()
		bufio.NewReader(c).ReadBytes('\n')
		c.Write([]byte(`{"event":"workspaces","data":[{"id":"1","name":"home","active":true}]}` + "\n"))
		c.Write([]byte(`{"event":"theme","data":{"accent_primary":"#7AA3FFFF"}}` + "\n"))
	}()
	c := &Client{Path: path}
	var events []Event
	err := c.Subscribe(context.Background(), []string{"workspaces", "theme"}, func(e Event) { events = append(events, e) })
	if err == nil || len(events) != 2 || events[1].Family != "theme" {
		t.Fatalf("events %v err %v", events, err)
	}
}

// A busy Umbriel drops a connection before reading it; the request is sent
// again.
func TestDroppedRequestIsSentAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for i := 0; ; i++ {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if i < 2 {
				time.Sleep(50 * time.Millisecond) // the request arrives, unread
			} else {
				bufio.NewReader(c).ReadBytes('\n')
				c.Write([]byte(`{"ok":true}` + "\n"))
			}
			c.Close()
		}
	}()
	if err := (&Client{Path: path, Timeout: 2 * time.Second}).SwitchWorkspace(context.Background(), "home"); err != nil {
		t.Fatal(err)
	}
}

// A subscription notices that another process now runs the compositor.
func TestSubscribeSeesANewCompositor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	c := &Client{Path: path}
	for i := 0; i < 2; i++ {
		if err := c.Subscribe(context.Background(), nil, nil); err == nil || errors.Is(err, ErrReplaced) {
			t.Fatalf("same process, time %d: %v", i, err)
		}
	}
	c.pid.Store(1) // as if the first subscription had reached another process
	if err := c.Subscribe(context.Background(), nil, nil); !errors.Is(err, ErrReplaced) {
		t.Fatalf("new process: %v", err)
	}
}

func TestFragment(t *testing.T) {
	cfg, err := config.Parse([]byte(`{"output":"eDP-1","fragmentPath":"-","stateDir":"/tmp/x","apps":{
		"web":{"url":"http://x/","order":2},
		"term":{"command":["foot"],"appId":"my.term_1","order":1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f, err := Fragment(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"name = \"home\"\nhome_output = \"eDP-1\"",
		"match.app_id = '^oberon\\.home$'",
		"match.app_id = '^my\\.term_1$'\ndefault_workspace = \"app-term\"",
		"match.app_id = '^oberon\\.web$'",
		"default_focused = false",
	} {
		if !strings.Contains(f, want) {
			t.Errorf("fragment lacks %q:\n%s", want, f)
		}
	}
	if strings.Index(f, "app-term") > strings.Index(f, "app-web") {
		t.Error("apps not in order")
	}
}
