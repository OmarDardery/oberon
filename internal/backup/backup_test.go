package backup

import (
	"bytes"
	"reflect"
	"testing"
)

func TestSealAndOpen(t *testing.T) {
	want := Backup{Version: 1, Host: "tv", Repo: "me/tv", Vars: map[string]map[string]string{"": {"API_KEY": "s3cret"}},
		Apps: []string{"vlc"}, Sites: []Site{{"News", "https://news.example", "globe"}}, Style: []byte(`{"dim":3}`), Wallpaper: []byte("picture")}
	if _, err := Seal(want, "short"); err == nil {
		t.Error("a short password: accepted")
	}
	file, err := Seal(want, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(file, []byte("s3cret")) || bytes.Contains(file, []byte("API_KEY")) {
		t.Error("the file can be read without the password")
	}
	if got, err := Open(file, "correct horse"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	damaged := bytes.Clone(file)
	damaged[len(damaged)-3] ^= 1
	for name, tc := range map[string]struct {
		file     []byte
		password string
	}{
		"wrong password": {file, "wrong horse"}, "no password": {file, ""}, "damaged": {damaged, "correct horse"},
		"cut off": {file[:len(file)-20], "correct horse"}, "half a header": {file[:60], "correct horse"}, "something else": {[]byte("hello"), "correct horse"}, "empty": {nil, "x"},
	} {
		if b, err := Open(tc.file, tc.password); err == nil || !reflect.DeepEqual(b, Backup{}) {
			t.Errorf("%s: %+v %v", name, b, err)
		}
	}
}
