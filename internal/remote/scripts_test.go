package remote

import (
	"os"
	"strings"
	"testing"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/scripts"
)

func (e *env) script(id string) scripts.State {
	for _, s := range e.d.Snapshot(false).Scripts {
		if s.ID == id {
			return s
		}
	}
	return scripts.State{}
}

func TestScriptsAPI(t *testing.T) {
	e, _ := setupStore(t, "")
	tok := e.pair()
	post := func(what string, body map[string]any) (int, map[string]any) {
		t.Helper()
		return e.do("POST", "/api/scripts/"+what, tok, body)
	}
	// Without the PIN a phone adds, reads and removes nothing.
	hello := map[string]any{"name": "Hello", "text": "echo hello $GREET; exit 2", "pin": "1234"}
	bad := map[string]any{"name": "Hello", "text": "echo hello", "pin": "0000"}
	if st, _ := post("save", bad); st != 403 || len(e.d.Snapshot(false).Scripts) != 0 {
		t.Error("wrong PIN:", st)
	}
	if st, out := post("save", hello); st != 200 {
		t.Fatal(st, out)
	}
	for _, what := range []string{"read", "remove"} {
		if st, _ := post(what, map[string]any{"id": "hello", "pin": "0000"}); st != 403 {
			t.Errorf("%s without the PIN: %d", what, st)
		}
	}
	if st, _ := post("save", map[string]any{"id": "hello", "name": "Hello", "text": "rm -r x", "pin": ""}); st != 403 {
		t.Error("changed without the PIN:", st)
	}
	// Nobody who isn't paired gets anywhere.
	for _, what := range []string{"run", "stop", "read", "save", "remove"} {
		if st, _ := e.do("POST", "/api/scripts/"+what, "", map[string]any{"id": "hello", "pin": "1234"}); st != 401 {
			t.Errorf("%s without pairing: %d", what, st)
		}
	}
	if st, _ := e.do("GET", "/api/scripts/hello/output", "", nil); st != 401 {
		t.Error("output without pairing:", st)
	}
	// The state has its name and not its text.
	if s := jsonString(e.d.Snapshot(true).Scripts); !strings.Contains(s, "Hello") || strings.Contains(s, "echo") {
		t.Error(s)
	}
	e.d.SetVar(t.Context(), "", "GREET", "you", "1234")
	if st, out := post("run", map[string]any{"id": "hello"}); st != 200 {
		t.Fatal(st, out)
	}
	waitFor(t, func() bool { return e.script("hello").Last == "failed" })
	if _, out := e.do("GET", "/api/scripts/hello/output", tok, nil); out["output"] != "hello you" || e.script("hello").Code != 2 {
		t.Error(out, e.script("hello"))
	}
	if st, out := post("read", map[string]any{"id": "hello", "pin": "1234"}); st != 200 || out["text"] != "echo hello $GREET; exit 2\n" {
		t.Error(st, out)
	}
	for id, want := range map[string]int{"nope": 404, "../env.json": 404} {
		if st, _ := post("run", map[string]any{"id": id}); st != want {
			t.Errorf("run %s: %d", id, st)
		}
	}

	// A new config takes effect without a restart, and what runs goes on.
	e.d.SetScript(t.Context(), scripts.Script{Name: "Long", Text: "sleep 60"}, "1234")
	post("run", map[string]any{"id": "long"})
	next, err := e.d.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	next.Scripts = map[string]scripts.Script{"tv": {Name: "TV", Text: "true\n"}}
	if err := e.d.Reload(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if s := e.script("tv"); !s.Config || e.script("long").Last != "running" {
		t.Errorf("%+v %+v", s, e.script("long"))
	}
	for _, what := range []string{"read", "remove"} {
		if st, _ := post(what, map[string]any{"id": "tv", "pin": "1234"}); st != 400 {
			t.Errorf("%s one from the config: %d", what, st)
		}
	}
	if st, _ := post("run", map[string]any{"id": "long"}); st != 400 {
		t.Error("it runs twice:", st)
	}
	post("stop", map[string]any{"id": "long"})
	if s := e.script("long"); s.Last != "stopped" {
		t.Errorf("%+v", s)
	}
	if st, _ := post("remove", map[string]any{"id": "long", "pin": "1234"}); st != 200 || e.script("long").ID != "" {
		t.Error("remove:", st)
	}
}

// Without the PIN's service, only the config has scripts.
func TestScriptsWithoutStore(t *testing.T) {
	e := setupWith(t, `"scripts":{"hi":{"text":"echo hi"}},`)
	tok := e.pair()
	if st, out := e.do("POST", "/api/scripts/save", tok, map[string]any{"name": "x", "text": "x", "pin": "1234"}); st != 404 || !strings.Contains(out["error"].(string), "store.enable") {
		t.Error(st, out)
	}
	if st, _ := e.do("POST", "/api/scripts/run", tok, map[string]any{"id": "hi"}); st != 200 {
		t.Error(st)
	}
	waitFor(t, func() bool { return e.script("hi").Last == "ok" })
	if _, err := config.Parse([]byte(`{"scripts":{"Bad ID":{"text":"x"}}}`)); err == nil {
		t.Error("a bad ID: accepted")
	}
	if _, err := config.Parse([]byte(`{"scripts":{"x":{}}}`)); err == nil {
		t.Error("an empty script: accepted")
	}
}

func TestScriptsPage(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	e, f := setupStore(t, "")
	next, _ := e.d.ReadConfig()
	next.Scripts = map[string]scripts.Script{"disk": {Name: "Free space", Text: "df -h /\n"}}
	if err := e.d.Reload(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	step := runPage(t, e, chromium, "scripts.mjs", e.pair())
	step("added")
	s, err := e.d.Script(t.Context(), "count-b", "1234")
	if err != nil || s.Text != "for i in 1 2; do echo \"<b>$i</b>\"; done\nsleep 60\n" || !s.Ask {
		t.Errorf("%+v %v", s, err)
	}
	step("runs")
	if e.script("count-b").Last != "running" {
		t.Error("it doesn't run")
	}
	step("stopped")
	step("changed")
	step("failed")
	step("removed")
	if len(e.d.Snapshot(false).Scripts) != 1 {
		t.Error(e.d.Snapshot(false).Scripts)
	}
	if !strings.HasPrefix(f.asked(), "pin ") {
		t.Error(f.asked())
	}
}
