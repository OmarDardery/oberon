package desktop

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	e, err := Parse(`# a comment
[Desktop Entry]
Type=Application
Name=Text Editor
Name[ar]=محرر
Comment=Edit\stext
Exec="/opt/my app/edit" --title="A \\"b\\"" --pct=50%% %U
Icon=org.example.Editor
Categories=Utility;TextEditor;
StartupWMClass=editor

[Desktop Action new]
Name=New window
Exec=edit --new
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/opt/my app/edit", `--title=A "b"`, "--pct=50%"}
	if e.Name != "Text Editor" || e.Comment != "Edit text" || !slices.Equal(e.Exec, want) || e.WMClass != "editor" || len(e.Categories) != 2 {
		t.Fatalf("%+v", e)
	}
	for _, bad := range []string{"", "[Desktop Entry]\nType=Link\nName=x", "[Desktop Entry]\nExec=\"open"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("no error for %q", bad)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFindAndIcon(t *testing.T) {
	pkg := t.TempDir()
	apps := pkg + "/share/applications/"
	write(t, apps+"a.desktop", "[Desktop Entry]\nType=Application\nName=Hidden\nExec=a\nNoDisplay=true\n")
	write(t, apps+"bb.desktop", "[Desktop Entry]\nType=Application\nName=Helper\nExec=helper\nIcon=helper\n")
	write(t, apps+"org.main.App.desktop", "[Desktop Entry]\nType=Application\nName=Main\nExec=main %F\nIcon=org.main.App\n")
	write(t, pkg+"/bin/main", "")
	write(t, pkg+"/share/icons/hicolor/48x48/apps/org.main.App.png", "")
	write(t, pkg+"/share/icons/hicolor/256x256/apps/org.main.App.png", "")

	e, err := Find(pkg, "main")
	if err != nil || e.ID != "org.main.App" || e.Exec[0] != pkg+"/bin/main" || len(e.Exec) != 1 {
		t.Fatalf("%+v %v", e, err)
	}
	if got := IconFile(pkg, e.Icon); got != pkg+"/share/icons/hicolor/256x256/apps/org.main.App.png" {
		t.Fatalf("icon %q", got)
	}
	if e, err := Find(pkg, ""); err != nil || e.Name != "Helper" {
		t.Fatalf("%+v %v", e, err)
	}
	if got := IconFile(pkg, "../../etc/passwd"); got != "" {
		t.Fatalf("icon outside the package: %q", got)
	}
	if _, err := Find(t.TempDir(), ""); err == nil {
		t.Fatal("found an entry in an empty package")
	}
}
