package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRead(t *testing.T) {
	dir := t.TempDir()
	if apps, err := Read(dir); err != nil || len(apps) != 0 {
		t.Fatal("empty profile:", apps, err)
	}
	// As Nix 2.35 writes it.
	text := `{"elements":{
	  "vlc":{"active":true,"attrPath":"legacyPackages.x86_64-linux.vlc","originalUrl":"flake:nixpkgs","outputs":null,"priority":6,"storePaths":["/nix/store/a-vlc"],"url":"path:/nix/store/x-source?narHash=y"},
	  "kate":{"active":true,"attrPath":"legacyPackages.x86_64-linux.kdePackages.kate","originalUrl":"flake:nixpkgs","outputs":null,"priority":7,"storePaths":["/nix/store/b-kate"],"url":"path:/nix/store/x-source?narHash=y"}},"version":3}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	apps, err := Read(dir)
	if err != nil || len(apps) != 2 {
		t.Fatal(apps, err)
	}
	if a := apps[0]; a.Name != "kate" || a.Package != "kdePackages.kate" || a.Paths[0] != "/nix/store/b-kate" || a.Priority != 7 {
		t.Errorf("%+v", a)
	}
}

func TestID(t *testing.T) {
	for pkg, want := range map[string]string{
		"vlc": "vlc", "kdePackages.kate": "kate", "home": "app-home", "_0ad": "0ad", "foo_bar+": "foo-bar",
		"a-very-long-name-of-a-package-indeed": "a-very-long-name-of-a-packag",
	} {
		if got := ID(pkg); got != want {
			t.Errorf("ID(%q) = %q, want %q", pkg, got, want)
		}
	}
}
