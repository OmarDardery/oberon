package nixexport

import (
	"archive/zip"
	"bytes"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/OmarDardery/oberon/internal/style"
)

var full = TV{
	Apps: []App{{ID: "vlc", Package: "vlc"}, {ID: "kate", Package: "kdePackages.kate"}, {ID: "0ad", Package: "_0ad"}, {ID: "spotify", Package: "spotify", Unfree: true},
		{ID: "mine", Package: "my\n} own", Unknown: true}},
	Sites: []Site{{ID: "web-news", Name: "News \"now\" ${x}\n", URL: "https://news.example/?a=1", Icon: "globe", Order: 1000}},
	Style: []style.Setting{{Key: "style", Value: "claude"}, {Key: "styles.claude.colors.accent", Value: "#E0A040"}, {Key: "styles.claude.roundness", Value: 30, InConfig: true},
		{Key: "wallpaper.image", Value: style.File{}}},
	Picture: "tv-wallpaper.jpg",
}

func file(t *testing.T, tv TV, old string) string {
	t.Helper()
	s, err := tv.File(old)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFile(t *testing.T) {
	got := file(t, full, "")
	want := `{ lib, pkgs, ... }:
{
  # The next export starts from this file.
  environment.etc."oberon/tv.nix".source = ./tv.nix;

  # Apps. A name after “pkgs.” is one from https://search.nixos.org/packages
  programs.oberon.apps.vlc.package = pkgs.vlc;
  programs.oberon.apps.kate.package = pkgs.kdePackages.kate;
  programs.oberon.apps."0ad".package = pkgs._0ad;
  programs.oberon.apps.spotify.package = pkgs.spotify;
  nixpkgs.config.allowUnfree = true; # for proprietary apps

  # Notes
  # Not in here: the app my } own, which isn’t in Oberon’s list. Add it by hand.

  # Websites
  programs.oberon.apps.web-news = { name = "News \"now\" \${x}\n"; url = "https://news.example/?a=1"; icon = "globe"; order = 1000; startOnBoot = false; };

  # The look
  programs.oberon.style = "claude";
  programs.oberon.styles.claude.colors.accent = "#E0A040";
  programs.oberon.styles.claude.roundness = lib.mkForce 30;
  programs.oberon.wallpaper.image = ./tv-wallpaper.jpg;
}
`
	if !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s", got)
	}
	if again := file(t, full, got); again != got {
		t.Errorf("the second export differs:\n%s", again)
	}
	if nix, err := exec.LookPath("nix-instantiate"); err == nil {
		cmd := exec.Command(nix, "--parse", "-")
		cmd.Stdin = strings.NewReader(got)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("Nix can't read it: %s", out)
		}
	}
}

func TestFileKeepsWhatIsThere(t *testing.T) {
	old := file(t, full, "")
	old = strings.Replace(old, "apps.vlc.package = pkgs.vlc;", "apps.vlc.package = pkgs.vlc; # films", 1)
	old = strings.Replace(old, "  # Websites\n", "  # Websites\n  programs.oberon.apps.mine = { url = \"http://x/\"; };\n", 1)
	old += "# the end\n"
	got := file(t, TV{
		Apps:  []App{{ID: "gimp", Package: "gimp"}},
		Sites: []Site{{ID: "web-a", Name: "A", URL: "https://a.example", Icon: "globe", Order: 1001}},
		Style: []style.Setting{{Key: "style", Value: "vercel", InConfig: true}, {Key: "wallpaper.dim", Value: 20}},
	}, old)
	for _, want := range []string{
		"apps.vlc.package = pkgs.vlc; # films\n", "apps.mine = {", "# the end\n",
		"  nixpkgs.config.allowUnfree = true; # for proprietary apps\n  programs.oberon.apps.gimp.package = pkgs.gimp;\n\n",
		"startOnBoot = false; };\n  programs.oberon.apps.web-a = {",
		// It replaces the line, so it needn't win over another.
		"  programs.oberon.style = \"vercel\";\n",
		"  programs.oberon.wallpaper.image = ./tv-wallpaper.jpg;\n  programs.oberon.wallpaper.dim = 20;\n}\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, `"claude"`) {
		t.Error("the old style is still there")
	}
	if _, err := full.File("{ programs.oberon.enable = true; }"); err == nil {
		t.Error("a file without an end of its own: accepted")
	}
}

func TestFlake(t *testing.T) {
	installed := "# Where this comes from.\n{\n  inputs.oberon.url = \"github:OmarDardery/oberon\";\n  outputs = { oberon, ... }: {\n    nixosConfigurations = oberon.lib.tv [ ./configuration.nix ./machine.nix ];\n  };\n}\n"
	got := Flake(installed)
	if !strings.Contains(got, "oberon.lib.tv [ ./configuration.nix ./tv.nix ];") || strings.Contains(got, "machine.nix") || !strings.HasPrefix(got, "# This TV's system") {
		t.Errorf("%s", got)
	}
	if got := Flake("{\n outputs = _: { };\n}"); got != "" {
		t.Errorf("another flake: %s", got)
	}
}

func TestMissingAndSecrets(t *testing.T) {
	code := "imports = [ ./foo.nix ./tv.nix ../up.nix ];\n# ./old.nix\nx = \"http://a/./b\";\nusers.users.me.hashedPassword = \"$6$x\";\n# password = \"no\"\npasswordFile = \"/run/x\";\nenv.API_KEY = \"abc\";\n"
	if got := Missing(code, []string{"tv.nix"}); !reflect.DeepEqual(got, []string{"foo.nix", "../up.nix"}) {
		t.Error(got)
	}
	if got := Secrets(code); !reflect.DeepEqual(got, []int{4, 7}) {
		t.Error(got)
	}
}

func TestSecretURL(t *testing.T) {
	for address, want := range map[string]bool{
		"http://tv.lan:8123/dash?view=1":          false,
		"https://www.youtube.com/watch?v=abc":     false,
		"https://a.example/#/room/1":              false,
		"https://a.example/?token=":               false,
		"http://me:pass@cam.lan/":                 true,
		"http://cam.lan/?api_key=abc":             true,
		"https://a.example/d?authToken=abc":       true,
		"https://a.example/#access_token=abc":     true,
		"https://a.example/#/board?key=abc&kiosk": true,
	} {
		if SecretURL(address) != want {
			t.Error(address, !want)
		}
	}
}

func TestZip(t *testing.T) {
	data, err := Zip([]File{{"tv.nix", []byte("{ }")}, {"flake.nix", nil}})
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 2 || z.File[0].Name != "tv.nix" {
		t.Fatal(z, err)
	}
}
