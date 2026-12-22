package config

import (
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	c, err := Parse([]byte(`{"apps":{"a":{"url":"http://x"},"b":{"command":["foot"],"order":-1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:8095" || c.Browser != "chromium" {
		t.Errorf("defaults: %+v", c)
	}
	a := c.Apps["a"]
	if !a.Starts() || a.WaylandAppID() != "oberon.a" || a.Workspace() != "app-a" || a.Back() != "alt+left" || c.Apps["b"].Back() != "escape" {
		t.Errorf("app defaults: %+v", a)
	}
	if c.Apps["b"].Starts() {
		t.Error("native apps should not start on boot by default")
	}
	if s := c.Sorted(); s[0].ID != "b" {
		t.Errorf("order: %v", s)
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct{ cfg, want string }{
		{`{"apps":{"Bad":{"url":"x"}}}`, "lowercase"},
		{`{"apps":{"home":{"url":"x"}}}`, "reserved"},
		{`{"apps":{"a":{}}}`, "exactly one"},
		{`{"apps":{"a":{"url":"x","command":["y"]}}}`, "exactly one"},
		{`{"apps":{"a":{"url":"x","backKey":"hyper+x"}}}`, "modifier"},
		{`{"apps":{"a":{"url":"x","appId":"a b"}}}`, "appId"},
		{`{"browser":"lynx"}`, "browser"},
		{`{"screensaver":{"app":"nope"}}`, "screensaver"},
		{`{"unknownKey":1}`, "unknown field"},
		{`{"style":"kde"}`, "no style"},
		{`{"styles":{"claude":{"colors":{"accent":"red"}}}}`, "not a colour"},
		{`{"wallpaper":{"image":"pic.png"}}`, "full path"},
	} {
		_, err := Parse([]byte(tc.cfg))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.cfg, err, tc.want)
		}
	}
}

func TestParseCombo(t *testing.T) {
	c, err := ParseCombo("Alt+Left")
	if err != nil || c.Key != "left" || len(c.Mods) != 1 || c.Mods[0] != "alt" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := ParseCombo("ctrl+v"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCombo("ctrl+nope"); err == nil {
		t.Fatal("want error")
	}
}
