package installer

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/github"
	"github.com/OmarDardery/oberon/internal/github/githubtest"
	"github.com/OmarDardery/oberon/internal/store"
)

const disksJSON = `{"blockdevices":[
 {"name":"loop0","path":"/dev/loop0","type":"loop","size":900000000,"mountpoints":["/nix/.ro-store"]},
 {"name":"sda","path":"/dev/sda","type":"disk","size":16000000000,"model":"Ultra","vendor":"SanDisk ","serial":"stick","tran":"usb","rm":true,"mountpoints":[null],
  "children":[{"name":"sda1","path":"/dev/sda1","type":"part","size":1800000000,"fstype":"iso9660","label":"OBERON","mountpoints":["/iso"]}]},
 {"name":"nvme0n1","path":"/dev/nvme0n1","type":"disk","size":512110190592,"model":"Samsung SSD 980","serial":"S1","tran":"nvme","mountpoints":[null],
  "children":[
   {"name":"nvme0n1p1","path":"/dev/nvme0n1p1","type":"part","size":104857600,"fstype":"vfat","parttypename":"EFI System","uuid":"A","mountpoints":[null]},
   {"name":"nvme0n1p2","path":"/dev/nvme0n1p2","type":"part","size":16777216,"parttypename":"Microsoft reserved","mountpoints":[null]},
   {"name":"nvme0n1p3","path":"/dev/nvme0n1p3","type":"part","size":511000000000,"fstype":"ntfs","label":"Windows","uuid":"B","mountpoints":[null]}]},
 {"name":"sdb","path":"/dev/sdb","type":"disk","size":250059350016,"model":"CT250MX500SSD1","vendor":"ATA     ","serial":"S2","tran":"sata","mountpoints":[null]},
 {"name":"mmcblk0","path":"/dev/mmcblk0","type":"disk","size":8000000000,"model":"","serial":"0x1","rm":true,"mountpoints":[null]}]}`

func fakeDisks(t *testing.T, json string) {
	old := lsblk
	lsblk = func(context.Context) ([]byte, error) { return []byte(json), nil }
	t.Cleanup(func() { lsblk = old })
}

func TestDisks(t *testing.T) {
	disks, err := parseDisks([]byte(disksJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) != 3 {
		t.Fatalf("got %d disks, want 3 without the stick: %+v", len(disks), disks)
	}
	win, empty, card := disks[0], disks[1], disks[2]
	if !win.Windows || win.No != "" || win.Name != "Samsung SSD 980" || len(win.Holds) != 3 || win.Holds[2].Name != "Windows files “Windows”" {
		t.Errorf("Windows disk: %+v", win)
	}
	if empty.Name != "CT250MX500SSD1" || len(empty.Holds) != 0 || empty.No != "" {
		t.Errorf("empty disk: %+v", empty)
	}
	if card.Kind != "memory card" || card.No == "" {
		t.Errorf("small card: %+v", card)
	}
	// Another disk in the same place, or a changed one, is not the same.
	for _, change := range [][2]string{{`"S1"`, `"S9"`}, {`"uuid":"B"`, `"uuid":"C"`}, {`511000000000`, `411000000000`}} {
		other, _ := parseDisks([]byte(strings.Replace(disksJSON, change[0], change[1], 1)))
		if other[0].ID == win.ID {
			t.Errorf("the ID stayed the same after %s became %s", change[0], change[1])
		}
	}
}

// machine makes an installer whose commands are stubs that write down how they
// were called.
func machine(t *testing.T) (*Installer, func() string) {
	dir := t.TempDir()
	write := func(path, text string) {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "log")
	for _, name := range strings.Fields("umount vgchange mdadm wipefs sfdisk udevadm mkfs.ext4 mkfs.vfat mount nixos-install nixos-enter") {
		write("bin/"+name, "#!/bin/sh\nin=$(cat)\necho \"$(basename $0) $*${in:+ <<<$in}\" >> "+log+"\n")
	}
	write("bin/nixos-generate-config", "#!/bin/sh\nmkdir -p $3/etc/nixos\necho '{ }' > $3/etc/nixos/hardware-configuration.nix\necho '{ }' > $3/etc/nixos/configuration.nix\n")
	write("bin/lsblk", "#!/bin/sh\necho '{\"blockdevices\":[{\"path\":\"/dev/sdb\",\"type\":\"disk\",\"children\":[{\"path\":\"/dev/sdb1\",\"type\":\"part\"},{\"path\":\"/dev/sdb2\",\"type\":\"part\"}]}]}'\n")
	// NetworkManager: a Wi-Fi card, and the password is "correct horse".
	write("bin/nmcli", `#!/bin/sh
joined=`+dir+`/joined
case "$*" in
  *"TYPE,STATE,CONNECTION"*) if [ -e $joined ]; then echo "wifi:connected:Home"; else echo "wifi:disconnected:"; fi ;;
  *CONNECTIVITY*) if [ -e $joined ]; then echo full; else echo none; fi ;;
  *"wifi list"*) printf ' :Home:82:WPA2\n :Neighbour:40:WPA2\n :Cafe:30:\n' ;;
  *"wifi connect"*) case "$*" in *"correct horse"*) touch $joined ;; *) echo "Error: Secrets were required, but not provided." >&2; exit 4 ;; esac ;;
esac
`)
	write("bin/ssh-keygen", "#!/bin/sh\nfor f; do :; done\necho private > $f\necho 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJ8tH0m1Yb0Yk3m0d2ZQb7n6Jv5bUq1o3kq9y0cXo2Zs oberon' > $f.pub\n")
	for _, f := range []string{"flake.nix", "flake.lock"} {
		write("template/"+f, "the "+f)
	}
	write("xkb/rules/base.lst", "! model\n  pc105 Generic\n\n! layout\n  us              English (US)\n  de              German\n  eg              Arabic (Egypt)\n  custom          A user-defined custom Layout\n\n! variant\n  dvorak us: Dvorak\n")
	write("zoneinfo/iso3166.tab", "# x\nEG\tEgypt\nDE\tGermany\nUS\tUnited States\n")
	write("zoneinfo/zone.tab", "# x\nEG\t+3003+03115\tAfrica/Cairo\nDE\t+5230+01322\tEurope/Berlin\tmost\nUS\t+404251-0740023\tAmerica/New_York\tEastern\n")
	write("efi/x", "")
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	old := firmware
	firmware = filepath.Join(dir, "efi")
	t.Cleanup(func() { firmware = old })
	in := &Installer{
		Template: filepath.Join(dir, "template"), Release: "27.05", Size: 1 << 40,
		XKB: filepath.Join(dir, "xkb"), Zoneinfo: filepath.Join(dir, "zoneinfo"),
		KeyboardFile: filepath.Join(dir, "keyboard.toml"), Root: filepath.Join(dir, "mnt"),
		State: filepath.Join(dir, "state"), Sys: &fakeSys{commit: commit1},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	in.Access = &github.Access{Dir: in.State}
	return in, func() string { b, _ := os.ReadFile(log); return string(b) }
}

const commit1, commit2 = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"

// fakeSys is a Nix that knows one repository.
type fakeSys struct {
	store.System
	commit string
	err    error
	plan   store.Plan
	env    []string
}

func (f *fakeSys) UpdateLock(_ context.Context, dir string, env []string) error {
	f.env = env
	text, _ := os.ReadFile(filepath.Join(dir, "flake.nix"))
	if !strings.Contains(string(text), `"github:omar/tv"`) {
		return &store.Error{Msg: "no", Log: "HTTP error 404"}
	}
	return os.WriteFile(filepath.Join(dir, "flake.lock"), []byte(`{"root":"root","nodes":{"root":{"inputs":{"config":"config"}},"config":{
		"original":{"type":"github","owner":"omar","repo":"tv"},"locked":{"rev":"`+f.commit+`","lastModified":1798000000}}}}`), 0o644)
}

func (f *fakeSys) Offers(context.Context, string, []string) (store.Offers, error) {
	return store.Offers{Configurations: []string{"laptop", "living-room"}}, nil
}

func (f *fakeSys) Evaluate(context.Context, string, []string) (store.Plan, error) {
	return f.plan, f.err
}

func TestInstallFromRepo(t *testing.T) {
	fakeDisks(t, disksJSON)
	in, log := machine(t)
	sys := in.Sys.(*fakeSys)
	sys.plan = store.Plan{Oberon: true, Host: "living-room", Devices: []string{wantRoot, wantBoot}}
	a := answers(t, 1)
	a.Repo = &RepoChoice{Repo: "omar/tv", Output: "nixosConfigurations.living-room", Commit: commit1}
	if err := in.Start(a); err == nil {
		t.Fatal("a config that nobody checked: accepted")
	}
	if host, err := in.CheckRepo(t.Context(), *a.Repo); err != nil || host != "living-room" {
		t.Fatal(host, err)
	}
	other := *a.Repo
	other.Output = "nixosConfigurations.laptop"
	b := a
	b.Repo = &other
	if err := in.Start(b); err == nil {
		t.Fatal("another configuration than the checked one: accepted")
	}
	os.WriteFile(filepath.Join(in.State, "deploy-key"), []byte("secret"), 0o600)
	if err := in.Start(a); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, in); j.Phase != "done" {
		t.Fatalf("%+v", j)
	}
	dir := filepath.Join(in.Root, "etc/nixos")
	for file, want := range map[string]string{
		"flake.nix": `config.nixosConfigurations."living-room"`, "flake.lock": commit1, "machine.nix": `"/dev/sdb2"`,
		"local/flake.nix": "the flake.nix", "local/flake.lock": "the flake.lock", "configuration.nix": "hostName", "../../var/lib/oberon-store/deploy-key": "secret",
	} {
		if text, err := os.ReadFile(filepath.Join(dir, file)); err != nil || !strings.Contains(string(text), want) {
			t.Errorf("%s: no %q in %q %v", file, want, text, err)
		}
	}
	if !strings.Contains(log(), "nixos-install --root") {
		t.Error("not installed")
	}

	// What stops it before the disk is touched.
	for name, change := range map[string]func(){
		"a newer commit":     func() { sys.commit = commit2 },
		"an error in it":     func() { sys.err = errors.New("boom") },
		"no Oberon":          func() { sys.plan.Oberon = false },
		"a disk from before": func() { sys.plan.Devices = append(sys.plan.Devices, "/dev/disk/by-label/data") },
	} {
		old := *sys
		change()
		if _, err := in.CheckRepo(t.Context(), *a.Repo); err == nil {
			t.Errorf("%s: accepted", name)
		}
		*sys = old
	}
}

func answers(t *testing.T, n int) Answers {
	disks, err := Disks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return Answers{Locale: "ar_EG.UTF-8", Keyboard: "eg", Timezone: "Africa/Cairo", Name: "tv", PIN: "2468", Password: "correct horse",
		Disk: disks[n].ID, Erase: disks[n].Name}
}

func wait(t *testing.T, in *Installer) Job {
	for range 3000 { // the last step waits for the disk, which can be busy
		if j := in.Job(); j.Phase == "done" || j.Phase == "failed" {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("still running: %+v", in.Job())
	return Job{}
}

func TestInstall(t *testing.T) {
	fakeDisks(t, disksJSON)
	in, log := machine(t)
	if err := in.Start(answers(t, 1)); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, in); j.Phase != "done" {
		t.Fatalf("%+v", j)
	}
	got := log()
	for _, want := range []string{
		"wipefs --all --force /dev/sdb\n", "type=uefi", "mkfs.ext4 -F -q -L oberon /dev/sdb2", "mkfs.vfat -F 32 -n BOOT /dev/sdb1",
		"#default --no-root-passwd", "chpasswd <<<admin:correct horse",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "nvme") {
		t.Errorf("it touched another disk:\n%s", got)
	}
	conf, _ := os.ReadFile(filepath.Join(in.Root, "etc/nixos/configuration.nix"))
	for _, want := range []string{`hostName = "tv"`, `layout = "us,eg"`, `grp:alt_shift_toggle`, `timeZone = "Africa/Cairo"`} {
		if !strings.Contains(string(conf), want) {
			t.Errorf("no %q in\n%s", want, conf)
		}
	}
	mach, _ := os.ReadFile(filepath.Join(in.Root, "etc/nixos/machine.nix"))
	for _, want := range []string{`device = "/dev/sdb2"`, `systemd-boot.enable = lib.mkForce true`, `stateVersion = lib.mkDefault "27.05"`} {
		if !strings.Contains(string(mach), want) {
			t.Errorf("no %q in\n%s", want, mach)
		}
	}
	if strings.Contains(string(conf), "correct horse") || strings.Contains(string(conf), "2468") {
		t.Error("the config holds a secret")
	}
	if fi, err := os.Stat(filepath.Join(in.Root, "var/lib/oberon-store/pin.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("pin.json: %v %v", fi, err)
	}
}

func TestRefuses(t *testing.T) {
	fakeDisks(t, disksJSON)
	in, log := machine(t)
	for name, change := range map[string]func(*Answers){
		"locale":        func(a *Answers) { a.Locale = `C"; evil` },
		"keyboard":      func(a *Answers) { a.Keyboard = `us"; evil` },
		"time zone":     func(a *Answers) { a.Timezone = "../../etc/passwd" },
		"name":          func(a *Answers) { a.Name = "my tv" },
		"PIN":           func(a *Answers) { a.PIN = "12" },
		"password":      func(a *Answers) { a.Password = "longenough\nroot:x" },
		"unknown disk":  func(a *Answers) { a.Disk = "nope" },
		"too small":     func(a *Answers) { *a = answers(t, 2) },
		"not confirmed": func(a *Answers) { a.Erase = "another disk" },
	} {
		a := answers(t, 0)
		change(&a)
		if err := in.Start(a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The disk on the page was swapped for another before the last press.
	a := answers(t, 0)
	fakeDisks(t, strings.Replace(disksJSON, `"S1"`, `"S9"`, 1))
	if err := in.Start(a); err == nil {
		t.Error("a swapped disk: accepted")
	}
	if got := log(); got != "" {
		t.Errorf("commands ran:\n%s", got)
	}
}

func TestFailure(t *testing.T) {
	fakeDisks(t, disksJSON)
	in, _ := machine(t)
	bin := strings.Split(os.Getenv("PATH"), ":")[0]
	_ = os.WriteFile(filepath.Join(bin, "nixos-install"), []byte("#!/bin/sh\necho 'error: no space left' >&2\necho cleaning up\nexit 1\n"), 0o755)
	if err := in.Start(answers(t, 1)); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, in); j.Phase != "failed" || !strings.Contains(j.Error, "no space left") || !j.Erased || !strings.Contains(j.Log, "cleaning up") {
		t.Errorf("%+v", j)
	}
	// And it can be tried again.
	if err := in.Start(answers(t, 1)); err != nil {
		t.Error(err)
	}
	wait(t, in)
}

func TestOnlyItsOwnPage(t *testing.T) {
	in, _ := machine(t)
	for _, c := range []struct {
		host, header string
		want         int
	}{{"127.0.0.1:8096", "installer", 200}, {"127.0.0.1:8096", "", 403}, {"evil.example:8096", "installer", 403}} {
		r := httptest.NewRequest("POST", "http://"+c.host+"/api/keyboard", strings.NewReader(`{"keyboard":"de"}`))
		r.Header.Set("X-Oberon", c.header)
		w := httptest.NewRecorder()
		in.Handler().ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s %q: %d", c.host, c.header, w.Code)
		}
	}
	if b, _ := os.ReadFile(in.KeyboardFile); !strings.Contains(string(b), `layout = "de"`) {
		t.Errorf("keyboard file: %s", b)
	}
}

// TestLocales checks that the languages' keyboards and countries exist.
func TestLocales(t *testing.T) {
	xkb, zones := os.Getenv("OBERON_XKB"), os.Getenv("OBERON_ZONEINFO")
	if xkb == "" || zones == "" {
		t.Skip("OBERON_XKB and OBERON_ZONEINFO are not set")
	}
	keys, err := keyboards(xkb)
	if err != nil {
		t.Fatal(err)
	}
	all, err := timezones(zones)
	if err != nil {
		t.Fatal(err)
	}
	countries := map[string]bool{}
	for _, z := range all {
		countries[z.Country] = true
	}
	for _, l := range Languages {
		if !has(keys, l.Keyboard) || !countries[l.Country] || !localePattern.MatchString(l.Locale) {
			t.Errorf("%+v", l)
		}
	}
}

// TestInstallerPageGitHub installs a private config from GitHub, with a sign-in on
// the phone.
func TestInstallerPageGitHub(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	fakeDisks(t, disksJSON)
	in, _ := machine(t)
	joined := filepath.Join(filepath.Dir(in.Template), "joined")
	os.WriteFile(joined, nil, 0o644)
	gh := &githubtest.Fake{Expires: 28800, Say: "authorization_pending"}
	in.Access.ClientID, in.Access.App, in.Access.HTTP = "Iv1.test", "oberon-tv", gh.Client()
	sys := in.Sys.(*fakeSys)
	sys.plan = store.Plan{Oberon: true, Host: "living-room", NetworkManager: true}
	srv := httptest.NewServer(in.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/github.mjs", chromium, srv.URL+"/")
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for sc := bufio.NewScanner(stdout); sc.Scan(); io.WriteString(stdin, "\n") {
		switch sc.Text() {
		case "typed the code":
			gh.Lock()
			gh.Say = ""
			gh.Unlock()
		case "pushed":
			sys.commit = commit2
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(sys.env) != 1 || !strings.Contains(sys.env[0], "github.com/omar="+gh.Valid) {
		t.Error("Nix got no token")
	}
	dir := filepath.Join(in.Root, "etc/nixos")
	if text, _ := os.ReadFile(filepath.Join(dir, "flake.lock")); !strings.Contains(string(text), commit2) {
		t.Errorf("flake.lock: %s", text)
	}
	for _, f := range []string{"github.json", "deploy-key"} {
		if _, err := os.Stat(filepath.Join(in.Root, "var/lib/oberon-store", f)); err != nil {
			t.Error(err)
		}
	}
}

// TestInstallerPage goes through the installer in a real Chromium, by keyboard.
func TestInstallerPage(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	fakeDisks(t, disksJSON)
	in, log := machine(t)
	if x := os.Getenv("OBERON_XKB"); x != "" {
		in.XKB, in.Zoneinfo = x, os.Getenv("OBERON_ZONEINFO")
	}
	bin := strings.Split(os.Getenv("PATH"), ":")[0]
	_ = os.WriteFile(filepath.Join(bin, "nixos-install"), []byte("#!/bin/sh\nsleep 3\n"), 0o755)
	srv := httptest.NewServer(http.Handler(in.Handler()))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/installer.mjs", chromium, srv.URL+"/")
	cmd.Stderr = os.Stderr
	if out, err := cmd.Output(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := log(); !strings.Contains(got, "wipefs --all --force /dev/sdb") || strings.Contains(got, "nvme") {
		t.Errorf("commands:\n%s", got)
	}
	conf, _ := os.ReadFile(filepath.Join(in.Root, "etc/nixos/configuration.nix"))
	if s := string(conf); !strings.Contains(s, "Africa/Cairo") || !strings.Contains(s, `"us,eg"`) || !strings.Contains(s, `hostName = "tv"`) {
		t.Errorf("configuration.nix:\n%s", s)
	}
}

// A disk that is in a RAID or an LVM as a whole has no partitions, and isn't
// empty.
func TestWholeDiskMember(t *testing.T) {
	disks, err := parseDisks([]byte(`{"blockdevices":[
	{"name":"sda","path":"/dev/sda","type":"disk","size":500000000000,"fstype":"linux_raid_member","mountpoints":[null],"children":[
		{"name":"md0","path":"/dev/md0","type":"raid1","size":499000000000,"fstype":"ext4","label":"family","mountpoints":[null]}]},
	{"name":"sdb","path":"/dev/sdb","type":"disk","size":500000000000,"fstype":"LVM2_member","mountpoints":[null],"children":[
		{"name":"vg-films","type":"lvm","size":200000000000,"fstype":"xfs","mountpoints":[null]},
		{"name":"vg-none","type":"lvm","size":200000000000,"mountpoints":[null]}]},
	{"name":"sdc","path":"/dev/sdc","type":"disk","size":500000000000,"fstype":"linux_raid_member","mountpoints":[null],"children":[
		{"name":"md1","type":"raid1","size":499000000000,"mountpoints":[null],"children":[
			{"name":"md1p1","type":"part","size":100000000000,"fstype":"ntfs","mountpoints":[null]}]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{
		{"Part of a RAID", "Linux files “family”"},
		{"Linux files", "Linux files"},
		{"Part of a RAID", "Windows files"},
	} {
		var got []string
		for _, p := range disks[i].Holds {
			got = append(got, p.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s holds %q, want %q", disks[i].Path, got, want)
		}
	}
}
