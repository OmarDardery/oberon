package remote

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/store"
)

// fakeStore answers like the root service, with the PIN 1234. Tests move its
// job along.
type fakeStore struct {
	mu   sync.Mutex
	st   store.Status
	wake chan struct{}
	got  []string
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
		var b struct{ Package, App, PIN string }
		json.NewDecoder(r.Body).Decode(&b)
		if b.PIN != "1234" && r.PathValue("action") != "restart" {
			writeErr(w, 403, store.ErrPIN)
			return
		}
		f.mu.Lock()
		f.got = append(f.got, r.PathValue("action")+" "+b.Package+b.App)
		f.mu.Unlock()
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
	e := setupWith(t, `"store":{"socket":`+jsonString(sock)+`,"system":"x86_64-linux","profile":`+jsonString(t.TempDir())+`,"icons":`+jsonString(icons)+`},`)
	e.d.ReadConfig = func() (*config.Config, error) {
		raw, _ := json.Marshal(e.d.Config())
		var m map[string]any
		json.Unmarshal(raw, &m)
		delete(m["apps"].(map[string]any), "vlc")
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
	step := runPage(t, e, chromium, "store.mjs", e.pair(), e.d.NewHomeBoot())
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
