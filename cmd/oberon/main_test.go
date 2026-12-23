package main

import (
	"strings"
	"testing"

	"github.com/OmarDardery/oberon/internal/config"
)

func TestContainerInterfacesAreSkipped(t *testing.T) {
	for name, want := range map[string]bool{
		"podman0": true, "docker0": true, "br-1a2b": true, "veth12": true, "virbr0": true,
		"enp3s0": false, "wlan0": false, "eth0": false, "br0": false,
	} {
		if got := containerIface(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRemoteURLs(t *testing.T) {
	for _, tc := range []struct{ listen, public, want string }{
		{"127.0.0.1:8095", "", ""},
		{"192.168.1.240:8095", "", "http://192.168.1.240:8095"},
		{"0.0.0.0:8095", "http://tv.home.arpa:8095", "http://tv.home.arpa:8095"},
	} {
		got := strings.Join(remoteURLs(&config.Config{Listen: tc.listen, PublicURL: tc.public}), " ")
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.listen, got, tc.want)
		}
	}
}
