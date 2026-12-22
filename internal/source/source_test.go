package source

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{
		"me/my-tv":                                    "github:me/my-tv",
		" https://github.com/me/my-tv/ ":              "github:me/my-tv",
		"https://github.com/me/my-tv.git":             "github:me/my-tv",
		"https://github.com/me/my-tv/tree/feature/x":  "github:me/my-tv/feature/x",
		"github.com/me/my-tv":                         "github:me/my-tv",
		"github:me/my-tv/main#tv":                     "github:me/my-tv/main",
		"github:me/my-tv?ref=main":                    "github:me/my-tv/main",
		"git@github.com:me/my-tv.git":                 "github:me/my-tv",
		"ssh://git@github.com/me/my-tv.git?shallow=1": "github:me/my-tv",
	} {
		r, err := Parse(in)
		if err != nil || r.URL() != want {
			t.Errorf("%q: %q %v", in, r.URL(), err)
		}
	}
	for _, in := range []string{"", "me", "me/", "/x", "me/..", "me/a b", `me/x";evil="`, "me/x/a..b", "me/x/${y}", "https://gitlab.com/me/x", "-me/x", "me/x/-flag"} {
		if r, err := Parse(in); err == nil {
			t.Errorf("%q passed as %q", in, r.URL())
		}
	}
	k := Repo{Owner: "me", Name: "tv", Ref: "main", Key: true}
	if k.URL() != "git+ssh://git@github.com/me/tv.git?shallow=1&ref=main" {
		t.Error(k.URL())
	}
	for out, ok := range map[string]bool{"nixosConfigurations.tv": true, "nixosModules.default": true, "packages.x": false, `nixosModules.a"b`: false, "nixosModules.": false} {
		if (CheckOutput(out) == nil) != ok {
			t.Error(out)
		}
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) { os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644) }
	if f, err := Read(dir); f != nil || err != nil {
		t.Fatal(f, err)
	}
	write("flake.nix", "{ mine = true; }")
	if f, err := Read(dir); f != nil || err != nil {
		t.Fatal(f, err)
	}
	for _, r := range []Repo{{Owner: "me", Name: "tv"}, {Owner: "me", Name: "tv", Ref: "a/b"}, {Owner: "me", Name: "tv", Key: true, Ref: "main"}, {Owner: "me", Name: "tv", Key: true}} {
		// As Nix 2.35 writes it.
		orig := `"type":"github","owner":"me","repo":"tv"`
		if r.Key {
			orig = `"type":"git","shallow":true,"url":"ssh://git@github.com/me/tv.git"`
		}
		if r.Ref != "" {
			orig += `,"ref":"` + r.Ref + `"`
		}
		write("flake.lock", `{"root":"root","version":7,"nodes":{"root":{"inputs":{"config":"config_2"}},"config_2":{"inputs":{"oberon":"oberon","x":["config","y"]},
		  "original":{`+orig+`},"locked":{"rev":"abc","lastModified":7}}}}`)
		text := Flake(r, "nixosConfigurations.my-tv")
		write("flake.nix", text)
		f, err := Read(dir)
		if err != nil || f.Repo != r || f.Commit != "abc" || f.Date != 7 || f.Output != "nixosConfigurations.my-tv" {
			t.Errorf("%+v: %+v %v", r, f, err)
		}
		if !strings.Contains(text, `url = "`+r.URL()+`"`) || !strings.Contains(text, "machine.nix") {
			t.Error(text)
		}
	}
}
