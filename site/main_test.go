package main

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDownload(t *testing.T) {
	const asset = `{"name":"oberon-27.05-x86_64-linux.iso","size":1950000000,"browser_download_url":"https://github.com/OmarDardery/oberon/releases/download/v0.1.0/oberon-27.05-x86_64-linux.iso"}`
	for name, c := range map[string]struct {
		answer string
		want   string
	}{
		"no release":     {"", ""},
		"without an ISO": {`{"tag_name":"v0.1.0","assets":[]}`, ""},
		"a draft":        {`{"tag_name":"v0.1.0","draft":true,"assets":[` + asset + `]}`, ""},
		"released":       {`{"tag_name":"v0.1.0","assets":[` + asset + `]}`, "0.1.0 1.9 GB"},
	} {
		d, err := download([]byte(c.answer))
		if err != nil {
			t.Fatal(name, err)
		}
		got := ""
		if d != nil {
			got = d.Version + " " + d.Size
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
	if _, err := download([]byte("<html>")); err == nil {
		t.Error("a broken answer must stop the build")
	}
}

func TestBrokenLinks(t *testing.T) {
	for _, md := range []string{"[a](#nowhere)", "[a](nowhere.md)"} {
		if _, _, err := guide([]byte(md)); err == nil {
			t.Errorf("%s: no error", md)
		}
	}
}

// Every link inside the site leads to a file of the site, and there is a
// download only when there is a release.
func TestBuild(t *testing.T) {
	out := t.TempDir()
	if err := build(out, ""); err != nil {
		t.Fatal(err)
	}
	link := regexp.MustCompile(`(?:href|src)="([^"#:]+)(?:#[^"]*)?"`)
	for _, name := range []string{"index.html", "guide/index.html"} {
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, m := range link.FindAllStringSubmatch(text, -1) {
			file := filepath.Join(out, filepath.Dir(name), m[1])
			if strings.HasSuffix(m[1], "/") {
				file = filepath.Join(file, "index.html")
			}
			if _, err := os.Stat(file); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if strings.Contains(text, "releases/") {
			t.Errorf("%s links to a release, and there is none", name)
		}
	}
	guide, _ := os.ReadFile(filepath.Join(out, "guide/index.html"))
	if n := strings.Count(string(guide), "<figcaption>"); n < 10 {
		t.Errorf("only %d examples have their file name above them", n)
	}
}

// docs/examples is what the guide shows; `go run . -examples` writes it.
func TestExamples(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "examples")
	if err := writeExamples("../docs/guide.md", dir); err != nil {
		t.Fatal(err)
	}
	read := func(dir string) map[string]string {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		all := map[string]string{}
		for _, f := range files {
			data, _ := os.ReadFile(filepath.Join(dir, f.Name()))
			all[f.Name()] = string(data)
		}
		return all
	}
	if want, have := read(dir), read("../docs/examples"); !maps.Equal(want, have) {
		t.Error("docs/examples isn't what docs/guide.md shows. Run: go run . -examples")
	}
}
