package remote

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/daemon"
	"github.com/OmarDardery/oberon/internal/github"
	"github.com/OmarDardery/oberon/internal/scripts"
	"github.com/OmarDardery/oberon/internal/source"
	"github.com/OmarDardery/oberon/internal/store"
)

// fakeStore answers like the root service, with the PIN 1234. Tests move its
// job along.
type fakeStore struct {
	mu   sync.Mutex
	st   store.Status
	wake chan struct{}
	got  []string
	// say answers actions that return something.
	say map[string]any
}

func (f *fakeStore) set(fn func(*store.Status)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.st)
	f.st.Rev++
	close(f.wake)
	f.wake = make(chan struct{})
}

func (f *fakeStore) asked() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.got, ", ")
}

func startFakeStore(t *testing.T) (*fakeStore, string) {
	f := &fakeStore{st: store.Status{Rev: 1, PinSet: true}, wake: make(chan struct{})}
	path := filepath.Join(t.TempDir(), "store.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		for {
			f.mu.Lock()
			st, wake := f.st, f.wake
			f.mu.Unlock()
			if r.URL.Query().Get("since") != jsonString(st.Rev) {
				writeJSON(w, st)
				return
			}
			select {
			case <-wake:
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("POST /{action}", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Package, App, PIN, Repo, Output, Commit string
			Key                                     bool
			Packages                                []string
		}
		json.NewDecoder(r.Body).Decode(&b)
		if b.PIN != "1234" && r.PathValue("action") != "restart" {
			writeErr(w, 403, store.ErrPIN)
			return
		}
		f.mu.Lock()
		f.got = append(f.got, r.PathValue("action")+" "+b.Package+b.App+strings.Join(b.Packages, "+")+strings.TrimSpace(b.Repo+" "+b.Output+" "+b.Commit))
		say, ok := f.say[r.PathValue("action")]
		f.mu.Unlock()
		if ok {
			writeJSON(w, say)
			return
		}
		writeJSON(w, store.Job{})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return f, path
}

func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }

func setupStore(t *testing.T, icons string) (*env, *fakeStore) {
	f, sock := startFakeStore(t)
	e := setupWith(t, `"store":{"socket":`+jsonString(sock)+`,"system":"x86_64-linux","profile":`+jsonString(t.TempDir())+`,"flake":`+jsonString(t.TempDir())+`,"icons":`+jsonString(icons)+`},`)
	e.d.ReadConfig = func() (*config.Config, error) {
		raw, _ := json.Marshal(e.d.Config())
		var m map[string]any
		json.Unmarshal(raw, &m)
		// The file has neither the apps from the profile nor the websites.
		for _, a := range e.d.Config().Sorted() {
			if a.Installed != "" || a.Shortcut {
				delete(m["apps"].(map[string]any), a.ID)
			}
		}
		raw, _ = json.Marshal(m)
		next, err := config.Parse(raw)
		if err != nil {
			return nil, err
		}
		return next, next.AddInstalled()
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.d.FollowStore(ctx)
	waitFor(t, func() bool { s := e.d.Snapshot(false).Store; return s != nil && s.Ready })
	return e, f
}

// addVLC puts VLC into the profile, as the service does.
func addVLC(t *testing.T, e *env, f *fakeStore, picture string) {
	t.Helper()
	pkg := t.TempDir()
	apps := pkg + "/share/applications"
	icons := pkg + "/share/icons/hicolor/scalable/apps"
	os.MkdirAll(apps, 0o755)
	os.MkdirAll(icons, 0o755)
	os.WriteFile(apps+"/vlc.desktop", []byte("[Desktop Entry]\nType=Application\nName=VLC media player\nExec=true %U\nIcon=vlc\n"), 0o644)
	os.WriteFile(icons+"/vlc.svg", []byte(picture), 0o644)
	raw, _ := json.Marshal(map[string]any{"version": 3, "elements": map[string]any{
		"vlc": map[string]any{"attrPath": "legacyPackages.x86_64-linux.vlc", "storePaths": []string{pkg}},
	}})
	os.WriteFile(e.d.Config().Store.Profile+"/manifest.json", raw, 0o644)
	f.set(func(st *store.Status) { st.Apps = "with vlc" })
	waitFor(t, func() bool { _, ok := e.d.Config().App("vlc"); return ok })
}

const redSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"><path d="M1 8L4.500 1L8 8z" fill="#e85e00"/></svg>`

func TestStoreAPI(t *testing.T) {
	icons := t.TempDir()
	os.WriteFile(icons+"/vlc_vlc.png", []byte("png"), 0o644)
	e, f := setupStore(t, icons)
	tok := e.pair()

	if st, _ := e.do("GET", "/api/store?q=vlc", "", nil); st != 401 {
		t.Errorf("search without pairing: %d", st)
	}
	st, out := e.do("GET", "/api/store?q=vlc", tok, nil)
	if first := out["apps"].([]any)[0].(map[string]any); st != 200 || first["id"] != "vlc" {
		t.Errorf("search: %d %v", st, first)
	}
	if st, _ := e.do("GET", "/api/store/icon/vlc?token="+tok, "", nil); st != 200 {
		t.Errorf("icon: %d", st)
	}
	for _, p := range []string{"/api/store/icon/nope", "/api/store/icon/..%2F..%2Ftokens.json", "/api/apps/web/icon"} {
		if st, _ := e.do("GET", p, tok, nil); st != 404 {
			t.Errorf("%s: %d", p, st)
		}
	}
	// A token in the address only opens pictures.
	if st, _ := e.do("GET", "/api/store?token="+tok, "", nil); st != 401 {
		t.Errorf("token in the address: %d", st)
	}
	if st, out := e.do("POST", "/api/store/install", tok, map[string]any{"package": "vlc", "pin": "0000"}); st != 403 || out["error"] != "wrong PIN" {
		t.Errorf("wrong PIN: %d %v", st, out)
	}
	if st, out := e.do("POST", "/api/store/install", tok, map[string]any{"package": "vlc", "pin": "1234"}); st != 200 {
		t.Errorf("install: %d %v", st, out)
	}
	if st, _ := e.do("POST", "/api/store/remove", tok, map[string]any{"app": "web", "pin": "1234"}); st != 400 {
		t.Errorf("removed an app from the config: %d", st)
	}
	if f.asked() != "install vlc" {
		t.Errorf("the service got %q", f.asked())
	}
	addVLC(t, e, f, redSVG)
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/apps/vlc/icon?token="+tok, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/svg+xml" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("app icon: %v %v", resp, err)
	}
}

func TestStoreIsOffByDefault(t *testing.T) {
	e := setup(t)
	if e.d.Snapshot(false).Store != nil {
		t.Error("the state offers a store")
	}
	if st, _ := e.do("POST", "/api/store/install", e.pair(), map[string]any{"package": "vlc", "pin": "1234"}); st != 404 {
		t.Errorf("install: %d", st)
	}
}

// TestStorePages installs and removes an app on the TV page with keys only,
// and on the phone page. See TestPhonePage for how to run it. OBERON_SHOTS
// names a folder for pictures, OBERON_ICONS one with the catalog's.
func TestStorePages(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	e, f := setupStore(t, os.Getenv("OBERON_ICONS"))
	boot, _ := e.d.NewHomeBoot()
	step := runPage(t, e, chromium, "store.mjs", e.pair(), boot)
	job := func(j store.Job) { f.set(func(st *store.Status) { st.Job = &j }) }

	step("wrong pin")
	if f.asked() != "" {
		t.Errorf("a wrong PIN got through: %s", f.asked())
	}
	step("install")
	if f.asked() != "install vlc" {
		t.Errorf("the service got %q", f.asked())
	}
	j := store.Job{ID: 7, Kind: "install", Package: "vlc", Name: "VLC", Phase: "downloading", Progress: 0.43}
	job(j)
	step("progress")
	addVLC(t, e, f, redSVG)
	j.Phase, j.Note = "done", "It’s on the home screen."
	f.set(func(st *store.Status) { st.Job = &j; st.Restart = true })
	step("installed")
	step("press home")
	if err := e.d.Home(t.Context()); err != nil {
		t.Fatal(err)
	}
	step("remove")
	if f.asked() != "install vlc, remove vlc" {
		t.Errorf("the service got %q", f.asked())
	}
	step("phone")
	if f.asked() != "install vlc, remove vlc, install spotify, update " {
		t.Errorf("the service got %q", f.asked())
	}
	j = store.Job{ID: 8, Kind: "install", Package: "spotify", Name: "Spotify", Phase: "failed", Error: "The disk is full."}
	run := j
	run.Phase = "downloading"
	job(run)
	step("phone progress")
	job(j)
	step("phone failed")
	time.Sleep(10 * time.Millisecond)
}

// TestSystemPages connects a private repository on the phone page, syncs, goes
// back, sets a variable, and signs in on the TV page. See TestPhonePage.
// installed is what the installer writes, see nix/template.nix.
const installed = "# From the installer.\n{\n  inputs.oberon.url = \"github:OmarDardery/oberon\";\n  outputs = { oberon, ... }: { nixosConfigurations = oberon.lib.tv [ ./configuration.nix ./machine.nix ]; };\n}\n"

func TestExportAPI(t *testing.T) {
	e, f := setupStore(t, "")
	tok := e.pair()
	addVLC(t, e, f, redSVG)
	if _, err := e.d.AddShortcut("News", "https://news.example", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.AddShortcut("Camera", "http://me:s3cret@cam.lan", ""); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"Free space": "df -h /", "Lamp": "curl -u me:s3cret http://lamp.lan"} {
		if err := e.d.SetScript(t.Context(), scripts.Script{Name: name, Text: text}, "1234"); err != nil {
			t.Fatal(err)
		}
	}
	e.d.SetVar(t.Context(), "", "API_KEY", "s3cret", "1234")
	if st, _ := e.do("POST", "/api/export", tok, map[string]any{"pin": "0000"}); st != 403 {
		t.Error("wrong PIN:", st)
	}
	export := func() (daemon.ConfigExport, map[string]string) {
		t.Helper()
		st, body := e.do("POST", "/api/export", tok, map[string]any{"pin": "1234"})
		if st != 200 {
			t.Fatal(st, body)
		}
		var x daemon.ConfigExport
		json.Unmarshal([]byte(jsonString(body)), &x)
		z, err := zip.NewReader(bytes.NewReader(x.Zip), int64(len(x.Zip)))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		for _, f := range z.File {
			r, _ := f.Open()
			data, _ := io.ReadAll(r)
			files[f.Name] = string(data)
		}
		return x, files
	}

	// A config that somebody wrote: the export is a part for it.
	flake := e.d.Config().Store.Flake
	os.WriteFile(flake+"/flake.nix", []byte("{\n  outputs = _: { };\n}\n"), 0o644)
	x, files := export()
	if x.Whole || len(files) != 1 || !strings.Contains(files["tv.nix"], "apps.vlc.package = pkgs.vlc;") || !strings.Contains(files["tv.nix"], `url = "https://news.example";`) ||
		!strings.Contains(files["tv.nix"], `scripts.free-space = { name = "Free space"; text = "df -h /\n"; };`) {
		t.Errorf("%+v %v", x, files)
	}
	notes := strings.Join(x.Notes, " ")
	if strings.Contains(jsonString(files), "s3cret") || !strings.Contains(notes, "API_KEY") || !strings.Contains(notes, "Camera") || !strings.Contains(notes, "Lamp stays") {
		t.Error("the secrets:", x.Notes, files)
	}

	// A TV from the installer: a repository of its own.
	os.WriteFile(flake+"/flake.nix", []byte(installed), 0o644)
	os.WriteFile(flake+"/configuration.nix", []byte("{\n  imports = [ ./more.nix ];\n  networking.wireless.networks.home.psk = \"wifi\";\n}\n"), 0o644)
	x, files = export()
	if !x.Whole || len(files) != 3 || !strings.Contains(files["flake.nix"], "./tv.nix ]") {
		t.Errorf("%+v %v", x, files)
	}
	if notes = strings.Join(x.Notes, " "); !strings.Contains(notes, "more.nix") || !strings.Contains(notes, "line 3") {
		t.Error("the notes:", notes)
	}
}

func TestSystemPages(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	e, f := setupStore(t, os.Getenv("OBERON_ICONS"))
	const old, commit = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	f.say = map[string]any{
		"repos": []github.Repo{{Name: "omar/tv", Private: true}, {Name: "omar/website"}},
		"look":  store.Info{Repo: "omar/tv", Commit: commit, Date: 1798000000, Outputs: []string{"nixosConfigurations.laptop", "nixosConfigurations.living-room"}, Best: "nixosConfigurations.laptop"},
	}
	can := github.State{CanSignIn: true}
	code := can
	code.Code, code.URL = "WDJB-MJHT", "https://github.com/login/device"
	in := can
	in.User, in.Pick = "omar", "https://github.com/apps/oberon-tv/installations/new"
	hub := func(g github.State) { f.set(func(st *store.Status) { st.GitHub = g }) }
	hub(can)
	src := &source.Following{Repo: source.Repo{Owner: "omar", Name: "tv"}, Output: "nixosConfigurations.living-room", Commit: commit, Date: 1798000000}

	os.WriteFile(e.d.Config().Store.Flake+"/flake.nix", []byte(installed), 0o644)
	os.WriteFile(e.d.Config().Store.Flake+"/configuration.nix", []byte("{ }\n"), 0o644)
	downloads := t.TempDir()
	boot, _ := e.d.NewHomeBoot()
	step := runPage(t, e, chromium, "system.mjs", e.pair(), boot, downloads)
	expect := func(name, want string) {
		t.Helper()
		step(name)
		if f.asked() != want {
			t.Errorf("%s: the service got %q, want %q", name, f.asked(), want)
		}
		f.mu.Lock()
		f.got = nil
		f.mu.Unlock()
	}
	expect("exported whole", "pin ")
	zips := func() []string { z, _ := filepath.Glob(filepath.Join(downloads, "*.zip")); return z }
	waitFor(t, func() bool { return len(zips()) == 1 })
	os.Remove(zips()[0])
	expect("sign in", "signin ")
	hub(code)
	expect("code", "")
	hub(in)
	expect("look", "repos , look omar/tv")
	expect("connect", "connect omar/tv nixosConfigurations.living-room "+commit)
	j := store.Job{ID: 3, Kind: "connect", Name: "omar/tv", Phase: "downloading", Progress: 0.2}
	f.set(func(st *store.Status) { st.Job = &j })
	expect("busy", "")
	bad := j
	bad.Phase, bad.Error = "failed", "omar/tv has a newer commit than the one you looked at. Look again."
	f.set(func(st *store.Status) {
		st.Job = &bad
	})
	expect("failed", "")
	done := j
	done.ID, done.Phase, done.Note = 4, "done", "The TV’s config comes from omar/tv now."
	f.set(func(st *store.Status) { st.Job = &done; st.Source = src; st.Local, st.Back = true, true })
	expect("sync", "update ")
	expect("back", "back ")
	expect("variable", "pin ")
	if vars, err := e.d.Vars(); err != nil || len(vars) != 1 || vars[0].Name != "TZ" || vars[0].App != "" {
		t.Error(vars, err)
	}
	expect("variable removed", "pin ")
	if vars, _ := e.d.Vars(); len(vars) != 0 {
		t.Error(vars)
	}
	// A backup, and the way back on a TV that lost everything but one variable.
	e.d.SetVar(t.Context(), "", "API_KEY", "s3cret", "1234")
	id, err := e.d.AddShortcut("News", "https://news.example", "globe")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Same", "Changed", "Gone"} {
		if err := e.d.SetScript(t.Context(), scripts.Script{Name: name, Text: "echo old"}, "1234"); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	f.got = []string{"pin "} // the variable's
	f.mu.Unlock()
	addVLC(t, e, f, redSVG)
	step("added")
	expect("exported part", "pin , pin ") // the first is the variable's
	waitFor(t, func() bool { return len(zips()) == 1 })
	step("backup")
	step("exported")
	files, _ := filepath.Glob(filepath.Join(downloads, "*.age"))
	if len(files) != 1 {
		t.Fatal("no file: ", files)
	}
	if data, _ := os.ReadFile(files[0]); strings.Contains(string(data), "s3cret") || strings.Contains(string(data), "API_KEY") {
		t.Error("the file isn't locked")
	}
	os.Rename(files[0], filepath.Join(downloads, "tv.age"))
	os.WriteFile(filepath.Join(downloads, "bad.age"), []byte("no backup"), 0o644)
	e.d.SetVar(t.Context(), "", "API_KEY", "another", "1234")
	if err := e.d.RemoveShortcut(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	e.d.SetScript(t.Context(), scripts.Script{ID: "changed", Name: "Changed", Text: "echo new"}, "1234")
	e.d.RemoveScript(t.Context(), "gone", "1234")
	os.Remove(e.d.Config().Store.Profile + "/manifest.json")
	f.set(func(st *store.Status) { st.Apps = "none" })
	waitFor(t, func() bool { _, ok := e.d.Config().App("vlc"); return !ok })
	f.mu.Lock()
	f.got = nil
	f.mu.Unlock()
	step("lost")
	expect("looked", "pin , pin , pin ")
	expect("imported", "pin , restore vlc")
	if raw, _ := os.ReadFile(filepath.Join(e.d.Config().StateDir, "env.json")); !strings.Contains(string(raw), "s3cret") {
		t.Error("the variable didn't come back")
	}
	if !slices.ContainsFunc(e.d.Config().Sorted(), func(a config.App) bool { return a.URL == "https://news.example" }) {
		t.Error("the website didn't come back")
	}
	if l := e.d.Snapshot(false).Scripts; len(l) != 3 {
		t.Error("the scripts didn't come back once each:", l)
	}
	if s, err := e.d.Script(t.Context(), "changed", "1234"); s.Text != "echo old\n" {
		t.Error("a script:", s, err)
	}
	f.mu.Lock()
	f.got = nil
	f.mu.Unlock()
	hub(can)
	expect("tv sign in", "signin ")
	hub(code)
	expect("tv code", "")
	hub(in)
	expect("tv signed in", "")
}
