package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	v, err := Parse("# a comment\n\nA=1\nexport B = \"two words\" \nC='x=y'\nD=\n")
	if err != nil || v["A"] != "1" || v["B"] != "two words" || v["C"] != "x=y" || v["D"] != "" || len(v) != 4 {
		t.Fatal(v, err)
	}
	if _, err := Parse("A=1\nmy secret line"); err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}

func TestReadFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/a", []byte("X=1\nY=1"), 0o600)
	os.WriteFile(dir+"/b", []byte("Y=2"), 0o600)
	v, err := ReadFiles([]string{dir + "/a", dir + "/none", dir + "/b"})
	if v["X"] != "1" || v["Y"] != "2" || err == nil {
		t.Fatal(v, err)
	}
}

func TestAdded(t *testing.T) {
	a := &Added{Path: filepath.Join(t.TempDir(), "s", "env.json")}
	for _, bad := range [][2]string{{"1A", "x"}, {"A B", "x"}, {"A", "x\ny"}, {"A=", "x"}} {
		if a.Set("", bad[0], bad[1]) == nil {
			t.Errorf("took %q", bad)
		}
	}
	for _, v := range [][3]string{{"", "LANG", "de"}, {"vlc", "KEY", "secret"}, {"vlc", "KEY", "newer"}, {"vlc", "GONE", "x"}, {"vlc", "GONE", ""}} {
		if err := a.Set(v[0], v[1], v[2]); err != nil {
			t.Fatal(err)
		}
	}
	list, err := a.List()
	if err != nil || len(list) != 2 || list[0] != (Var{"", "LANG"}) || list[1] != (Var{"vlc", "KEY"}) {
		t.Fatal(list, err)
	}
	if v, _ := a.For("vlc"); v["KEY"] != "newer" || len(v) != 1 {
		t.Fatal(v)
	}
	if fi, _ := os.Stat(a.Path); fi.Mode().Perm() != 0o600 {
		t.Error(fi.Mode())
	}
}
