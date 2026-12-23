package remote

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/daemon"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

// twoScreens makes the fake compositor have a laptop's screen, which shows the
// home screen, and a TV with the app "web".
func twoScreens(e *env) (plug func()) {
	outs := []umbriel.Output{{Name: "eDP-1", Enabled: true, Powered: true}}
	ws := []umbriel.Workspace{
		{ID: "1", Name: "home", Index: 1, Output: "eDP-1"},
		{ID: "2", Name: "app-web", Index: 2, Output: "eDP-1", Active: true, Focused: true},
	}
	tell := func() {
		a, _ := json.Marshal(ws)
		b, _ := json.Marshal(outs)
		e.umb.events <- umbriel.Event{Family: "workspaces", Data: a}
		e.umb.events <- umbriel.Event{Family: "outputs", Data: b}
	}
	show := func(match func(umbriel.Workspace) bool) {
		i := slices.IndexFunc(ws, match)
		for j := range ws {
			ws[j].Focused = j == i
			if ws[j].Output == ws[i].Output {
				ws[j].Active = j == i
			}
		}
	}
	e.umb.react = func(name string, f map[string]any) {
		switch name {
		case "output-enable", "output-disable":
			outs[slices.IndexFunc(outs, func(o umbriel.Output) bool { return o.Name == f["output"] })].Enabled = name == "output-enable"
		case "workspace-move-to-output":
			i := slices.IndexFunc(ws, func(w umbriel.Workspace) bool { return w.Name == f["workspace"] })
			ws[i].Output = f["destination"].(string)
			show(func(w umbriel.Workspace) bool { return w.Name == f["workspace"] })
		case "workspace-switch":
			show(func(w umbriel.Workspace) bool {
				return w.Name == f["workspace"] || f["output"] != nil && w.Output == f["output"] && w.Index == f["workspace"]
			})
		}
		tell()
	}
	tell()
	return func() {
		e.umb.mu.Lock()
		defer e.umb.mu.Unlock()
		outs = append(outs, umbriel.Output{Name: "HDMI-A-1", Model: "<b>TV</b>", Enabled: true, Powered: true})
		tell()
	}
}

func TestScreensAPI(t *testing.T) {
	e := setup(t)
	twoScreens(e)()
	eventually(t, func() bool { return e.d.Snapshot(false).Screens != nil })
	if code, _ := e.do("POST", "/api/screens", "", map[string]string{"mode": "tv"}); code != 401 {
		t.Error(code)
	}
	tok := e.pair()
	if code, body := e.do("POST", "/api/screens", tok, map[string]string{"mode": "both"}); code != 400 || !strings.Contains(body["error"].(string), "tv, same or each") {
		t.Error(code, body)
	}
	if code, body := e.do("POST", "/api/screens", tok, map[string]string{"mode": "tv"}); code != 200 {
		t.Error(code, body)
	}
	if s := e.d.Snapshot(false).Screens; s.Mode != "tv" || s.TV != "HDMI-A-1" || s.List[0].On {
		t.Errorf("%+v", s)
	}
}

func TestScreensPage(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	e := setup(t)
	plug := twoScreens(e)
	tok := e.pair()
	step := runPage(t, e, chromium, "screens.mjs", tok)
	step("one screen")
	plug()
	eventually(t, func() bool { return e.d.Snapshot(false).Screens != nil })
	if err := e.d.SetScreens(t.Context(), daemon.ScreensRequest{Mode: "tv"}); err != nil {
		t.Fatal(err)
	}
	step("each")
	if s := e.d.Snapshot(false).Screens; s.Mode != "each" || s.Control != "eDP-1" {
		t.Errorf("%+v", s)
	}
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
	}
}
