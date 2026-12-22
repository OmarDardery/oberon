package network

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func fake(t *testing.T, answers map[string]string) *[]string {
	old := run
	t.Cleanup(func() { run = old })
	var calls []string
	run = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		calls = append(calls, line)
		for k, v := range answers {
			if strings.Contains(line, k) {
				if msg, bad := strings.CutPrefix(v, "!"); bad {
					return "", errors.New(msg)
				}
				return v, nil
			}
		}
		return "", nil
	}
	return &calls
}

func TestRead(t *testing.T) {
	fake(t, map[string]string{
		"TYPE,STATE":   "wifi:connected:My\\:Net\nethernet:unavailable:\nloopback:connected (externally):lo\n",
		"CONNECTIVITY": "full\n",
		"IN-USE":       " :Far:20:WPA2\n*:My\\:Net:60:WPA2\n :My\\:Net:80:WPA2\n ::90:WPA2\n :Cafe:70:\n",
	})
	st, err := Read(context.Background())
	if err != nil || !st.HasWiFi || st.Wired || st.WiFi != "My:Net" || st.Online != "full" || len(st.Networks) != 3 {
		t.Fatalf("%+v %v", st, err)
	}
	if n := st.Networks[0]; n.SSID != "My:Net" || n.Signal != 80 || !n.InUse || n.Open {
		t.Errorf("%+v", n)
	}
	if n := st.Networks[1]; n.SSID != "Cafe" || !n.Open {
		t.Errorf("%+v", n)
	}
}

func TestJoin(t *testing.T) {
	calls := fake(t, map[string]string{"wifi connect": "!Error: Connection activation failed: Secrets were required, but not provided."})
	if err := Join(context.Background(), "Net", "short"); err == nil || len(*calls) != 0 {
		t.Error("tried a password that can't be right")
	}
	if err := Join(context.Background(), "Net", "long enough"); err == nil || err.Error() != "the password isn’t right" {
		t.Error(err)
	}
	if last := (*calls)[len(*calls)-1]; last != "connection delete id Net" {
		t.Errorf("a wrong password stays saved: %s", last)
	}
}
