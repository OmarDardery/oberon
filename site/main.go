// Command site makes Oberon's website: the first page from index.html, and the
// guide from docs/guide.md, the same file that people read on GitHub and that
// `nix build .#checks.x86_64-linux.guide` tests.
//
//	cd site && go run . -out /tmp/site
//
// It has a module of its own, so Oberon itself doesn't get its dependencies.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	chroma "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
)

const repo = "https://github.com/OmarDardery/oberon"

// Download is the ISO of the newest release.
type Download struct{ Version, URL, Size, Sums string }

// page is what the templates get.
type page struct {
	Title, Description string
	Root               string // the way to the first page, such as "../"
	Repo               string
	Body               template.HTML
	Contents           []heading
	Download           *Download
}

type heading struct {
	ID, Text string
	Sub      bool
}

func main() {
	log.SetFlags(0)
	out := flag.String("out", "public", "where to write the site")
	release := flag.String("release", "", "GitHub's answer about the newest release, as a file; without one the site has no download")
	examples := flag.Bool("examples", false, "only write the guide's examples to docs/examples, for the checks")
	flag.Parse()
	if *examples {
		if err := writeExamples("../docs/guide.md", "../docs/examples"); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := build(*out, *release); err != nil {
		log.Fatal(err)
	}
}

func build(out, release string) error {
	md, err := os.ReadFile("../docs/guide.md")
	if err != nil {
		return err
	}
	body, contents, err := guide(md)
	if err != nil {
		return err
	}
	var answer []byte
	if release != "" {
		if answer, err = os.ReadFile(release); err != nil {
			return err
		}
	}
	dl, err := download(answer)
	if err != nil {
		return err
	}
	pages := map[string]page{
		"index.html": {
			Title:       "Oberon",
			Description: "A home server with a big home screen, for an old PC or laptop. Your phone is the remote.",
			Download:    dl,
		},
		"guide/index.html": {
			Title:       "Set up Oberon with Nix",
			Description: "Add apps, Steam, a 3D printer and other services to Oberon in a few files. No Nix knowledge needed.",
			Root:        "../",
			Body:        body,
			Contents:    contents,
		},
	}
	for name, p := range pages {
		p.Repo = repo
		tmpl := "index.html"
		if name != tmpl {
			tmpl = "guide.html"
		}
		t, err := template.ParseFiles(filepath.Join("templates", "base.html"), filepath.Join("templates", tmpl))
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.ExecuteTemplate(&b, "base", p); err != nil {
			return err
		}
		if err := write(filepath.Join(out, name), b.Bytes()); err != nil {
			return err
		}
	}
	// The fonts are those that Oberon has anyway.
	for _, dir := range []string{"static", "../web/fonts"} {
		if err := copyDir(dir, filepath.Join(out, filepath.Base(dir))); err != nil {
			return err
		}
	}
	return nil
}

var (
	// The page has its own title and list of contents.
	title       = regexp.MustCompile(`(?m)\A# .*\n`)
	list        = regexp.MustCompile(`(?m)(^- \[[^\]]*\]\(#[^)]*\)\n)+`)
	headings    = regexp.MustCompile(`<h([23]) id="([^"]+)">(.*?)</h[23]>`)
	anchors     = regexp.MustCompile(`href="#([^"]+)"`)
	docs        = regexp.MustCompile(`(href|src)="([a-z-]+\.md|examples|img/[^"#]+|\.\./[^"#]+)(#[^"]*)?"`)
	code        = regexp.MustCompile(`(?s)<pre class="chroma">.*?</pre>`)
	fileName    = regexp.MustCompile(`(?s)\A<pre class="chroma"><code><span class="line"><span class="cl"><span class="c1?"># ([a-z-]+\.[a-z]+)\n?</span>`)
	tables      = regexp.MustCompile(`(?s)<table>.*?</table>`)
	codeInTitle = regexp.MustCompile(`</?code>`)
)

func guide(md []byte) (template.HTML, []heading, error) {
	md = title.ReplaceAll(md, nil)
	md = list.ReplaceAll(md, nil)
	var b bytes.Buffer
	err := goldmark.New(
		goldmark.WithExtensions(extension.GFM, highlighting.NewHighlighting(
			highlighting.WithFormatOptions(chroma.WithClasses(true)),
		)),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(html.WithUnsafe()), // our own file
	).Convert(md, &b)
	if err != nil {
		return "", nil, err
	}
	text := b.String()

	var contents []heading
	ids := map[string]bool{}
	for _, m := range headings.FindAllStringSubmatch(text, -1) {
		ids[m[2]] = true
		contents = append(contents, heading{ID: m[2], Text: codeInTitle.ReplaceAllString(m[3], ""), Sub: m[1] == "3"})
	}
	for _, m := range anchors.FindAllStringSubmatch(text, -1) {
		if !ids[m[1]] {
			return "", nil, fmt.Errorf("docs/guide.md links to #%s, which isn't there", m[1])
		}
	}

	// Links to the other files of the repository go to GitHub.
	var missing error
	text = docs.ReplaceAllStringFunc(text, func(s string) string {
		m := docs.FindStringSubmatch(s)
		file := filepath.Join("docs", m[2])
		if _, err := os.Stat(filepath.Join("..", file)); err != nil {
			missing = fmt.Errorf("docs/guide.md: %w", err)
		}
		return fmt.Sprintf(`%s="%s/blob/main/%s%s"`, m[1], repo, file, m[3])
	})
	if missing != nil {
		return "", nil, missing
	}

	// A file's name stands above it, and wide things scroll by themselves.
	text = code.ReplaceAllStringFunc(text, func(s string) string {
		s = strings.Replace(s, "<pre ", `<pre tabindex="0" `, 1)
		if m := fileName.FindStringSubmatch(strings.Replace(s, `tabindex="0" `, "", 1)); m != nil {
			return `<figure class="file"><figcaption>` + m[1] + `</figcaption>` + s + `</figure>`
		}
		return `<div class="file">` + s + `</div>`
	})
	text = tables.ReplaceAllString(text, `<div class="wide" tabindex="0">$0</div>`)
	return template.HTML(text), contents, nil
}

// download reads GitHub's answer about the newest release. No release, or one
// without an ISO, is no download.
func download(answer []byte) (*Download, error) {
	if len(bytes.TrimSpace(answer)) == 0 {
		return nil, nil
	}
	var r struct {
		Tag    string `json:"tag_name"`
		Draft  bool   `json:"draft"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(answer, &r); err != nil {
		return nil, fmt.Errorf("the newest release: %w", err)
	}
	var d *Download
	sums := ""
	for _, a := range r.Assets {
		if !strings.HasPrefix(a.URL, repo+"/releases/download/") {
			continue
		}
		if strings.HasSuffix(a.Name, ".iso") && !r.Draft {
			d = &Download{Version: strings.TrimPrefix(r.Tag, "v"), URL: a.URL, Size: fmt.Sprintf("%.1f GB", float64(a.Size)/1e9)}
		}
		if a.Name == "SHA256SUMS" {
			sums = a.URL
		}
	}
	if d != nil {
		d.Sums = sums
	}
	return d, nil
}

var example = regexp.MustCompile("(?ms)^```(?:nix|ini)\n(.*?\n)```$")
var exampleName = regexp.MustCompile(`\A# ([a-z-]+\.[a-z]+)\n`)

// writeExamples writes every example of the guide into a file of its own.
func writeExamples(guide, dir string) error {
	md, err := os.ReadFile(guide)
	if err != nil {
		return err
	}
	files := map[string][]byte{}
	for _, m := range example.FindAllSubmatch(md, -1) {
		name := exampleName.FindSubmatch(m[1])
		if name == nil {
			return fmt.Errorf("%s: this example doesn't start with its file name:\n%s", guide, m[1])
		}
		if files[string(name[1])] != nil {
			return fmt.Errorf("%s has two examples with the name %s", guide, name[1])
		}
		files[string(name[1])] = m[1]
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	for name, data := range files {
		if err := write(filepath.Join(dir, name), data); err != nil {
			return err
		}
	}
	return nil
}

func write(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o644)
}

func copyDir(from, to string) error {
	files, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(from, f.Name()))
		if err != nil {
			return err
		}
		if err := write(filepath.Join(to, f.Name()), data); err != nil {
			return err
		}
	}
	return nil
}
