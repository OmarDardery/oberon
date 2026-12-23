// Package network shows and changes the machine's connection through
// NetworkManager's nmcli.
package network

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// State is the machine's connection.
type State struct {
	// Online is "full", "limited", "portal", "none" or "unknown".
	Online string `json:"online"`
	Wired  bool   `json:"wired"`
	// WiFi is the network in use.
	WiFi string `json:"wifi,omitempty"`
	// HasWiFi is false without a Wi-Fi card that works.
	HasWiFi  bool      `json:"hasWifi"`
	Networks []Network `json:"networks"`
}

// Network is a Wi-Fi network in reach.
type Network struct {
	SSID   string `json:"ssid"`
	Signal int    `json:"signal"` // percent
	Open   bool   `json:"open"`
	InUse  bool   `json:"inUse,omitempty"`
}

// run is replaced in tests.
var run = func(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "nmcli", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

// fields splits a line of `nmcli -t`, where a backslash escapes colons.
func fields(line string) []string {
	var out []string
	var b strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line):
			i++
			b.WriteByte(line[i])
		case line[i] == ':':
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(line[i])
		}
	}
	return append(out, b.String())
}

// Read returns the connection and the Wi-Fi networks in reach.
func Read(ctx context.Context) (State, error) {
	st := State{Online: "unknown", Networks: []Network{}}
	out, err := run(ctx, "-t", "-f", "TYPE,STATE,CONNECTION", "device")
	if err != nil {
		return st, fmt.Errorf("NetworkManager doesn’t answer: %w", err)
	}
	for _, l := range strings.Split(out, "\n") {
		f := fields(l)
		if len(f) != 3 {
			continue
		}
		connected := f[1] == "connected"
		switch f[0] {
		case "ethernet":
			st.Wired = st.Wired || connected
		case "wifi":
			if f[1] != "unavailable" && f[1] != "unmanaged" {
				st.HasWiFi = true
			}
			if connected {
				st.WiFi = f[2]
			}
		}
	}
	if out, err := run(ctx, "-t", "-f", "CONNECTIVITY", "general"); err == nil {
		st.Online = strings.TrimSpace(out)
	}
	if !st.HasWiFi {
		return st, nil
	}
	out, err = run(ctx, "-t", "-f", "IN-USE,SSID,SIGNAL,SECURITY", "device", "wifi", "list", "--rescan", "auto")
	if err != nil {
		return st, nil // the card may be busy; the rest is still right
	}
	st.Networks = parseNetworks(out)
	return st, nil
}

func parseNetworks(out string) []Network {
	best := map[string]Network{}
	for _, l := range strings.Split(out, "\n") {
		f := fields(l)
		if len(f) != 4 || strings.TrimSpace(f[1]) == "" {
			continue // a hidden network
		}
		n := Network{SSID: f[1], Open: f[3] == "" || f[3] == "--", InUse: f[0] == "*"}
		n.Signal, _ = strconv.Atoi(f[2])
		if b, ok := best[n.SSID]; ok {
			n.InUse = n.InUse || b.InUse
			n.Signal = max(n.Signal, b.Signal)
		}
		best[n.SSID] = n
	}
	return slices.SortedFunc(maps.Values(best), func(a, b Network) int {
		if a.InUse != b.InUse {
			if a.InUse {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Signal, a.Signal), cmp.Compare(a.SSID, b.SSID))
	})
}

// Join connects to a Wi-Fi network and remembers it.
func Join(ctx context.Context, ssid, password string) error {
	if ssid == "" || len(ssid) > 32 {
		return errors.New("choose a network")
	}
	if password != "" && (len(password) < 8 || len(password) > 64) {
		return errors.New("a Wi-Fi password has at least 8 characters")
	}
	// An old profile with another password would be used again. Put it out of
	// the way, and bring it back if the new password doesn't work.
	old := ssid + " (before)"
	_, renamed := run(ctx, "connection", "modify", "id", ssid, "connection.id", old, "802-11-wireless.ssid", "oberon-before", "connection.autoconnect", "no")
	args := []string{"--wait", "45", "device", "wifi", "connect", ssid}
	if password != "" {
		args = append(args, "password", password)
	}
	_, err := run(ctx, args...)
	if err == nil {
		if renamed == nil {
			_, _ = run(ctx, "connection", "delete", "id", old)
		}
		return nil
	}
	// The request may be over by now; this has to happen anyway.
	back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	_, _ = run(back, "connection", "delete", "id", ssid)
	if renamed == nil {
		_, _ = run(back, "connection", "modify", "id", old, "connection.id", ssid, "802-11-wireless.ssid", ssid, "connection.autoconnect", "yes")
		_, _ = run(back, "connection", "up", "id", ssid)
	}
	switch msg := err.Error(); {
	case strings.Contains(msg, "Secrets were required"), strings.Contains(msg, "802-11-wireless-security"):
		return errors.New("the password isn’t right")
	case strings.Contains(msg, "No network with SSID"):
		return fmt.Errorf("“%s” is out of reach now", ssid)
	default:
		return fmt.Errorf("couldn’t join “%s”: %s", ssid, strings.TrimPrefix(msg, "Error: "))
	}
}

// Handle answers GET with the State, and POST {"ssid","password"} with the new
// one after joining that network.
func Handle(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(code int, err error) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
	if r.Method == http.MethodPost {
		var b struct{ SSID, Password string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b); err != nil {
			fail(http.StatusBadRequest, err)
			return
		}
		if err := Join(ctx, b.SSID, b.Password); err != nil {
			fail(http.StatusBadRequest, err)
			return
		}
	}
	st, err := Read(ctx)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	_ = json.NewEncoder(w).Encode(st)
}
