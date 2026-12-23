package sound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// machine is a PipeWire that knows pw-dump and wpctl.
type machine struct {
	devices []dev
	sinks   []snk
	def     string // the configured default sink
	ran     []string
}
type dev struct {
	id       int
	name     string
	profiles []prof
	profile  int
	routes   []rt
}
type prof struct {
	name, available string
	priority        int
	sinks           []snk // what turning it on brings
}
type rt struct {
	name, available string
	device          int
}
type snk struct {
	id         int
	name       string
	device, at int
}

func (m *machine) all() []snk {
	out := append([]snk(nil), m.sinks...)
	for _, d := range m.devices {
		if d.profile < len(d.profiles) {
			for _, s := range d.profiles[d.profile].sinks {
				s.device = d.id
				out = append(out, s)
			}
		}
	}
	return out
}

func (m *machine) run(_ context.Context, argv ...string) ([]byte, error) {
	type o = map[string]any
	if argv[0] == "pw-dump" {
		dump := []o{{"id": 0, "type": "PipeWire:Interface:Core", "info": o{"props": o{}}}}
		for _, d := range m.devices {
			var ps, rs []o
			for i, p := range d.profiles {
				ps = append(ps, o{"index": i, "name": p.name, "priority": p.priority, "available": p.available,
					"classes": []any{1, []any{"Audio/Sink", 1, "card.profile.devices", []int{0}}}})
			}
			for i, r := range d.routes {
				rs = append(rs, o{"index": i, "direction": "Output", "name": r.name, "available": r.available, "devices": []int{r.device}})
			}
			dump = append(dump, o{"id": d.id, "type": "PipeWire:Interface:Device", "info": o{
				"props":  o{"media.class": "Audio/Device", "device.name": d.name},
				"params": o{"EnumProfile": ps, "Profile": []o{ps[d.profile]}, "EnumRoute": rs}}})
		}
		for _, s := range m.all() {
			dump = append(dump, o{"id": s.id, "type": "PipeWire:Interface:Node", "info": o{
				"props": o{"media.class": "Audio/Sink", "node.name": s.name, "device.id": s.device, "card.profile.device": s.at}}})
		}
		meta := []o{{"subject": 0, "key": "default.audio.sink", "type": "Spa:String:JSON", "value": o{"name": "whatever"}}}
		if m.def != "" {
			meta = append(meta, o{"subject": 0, "key": "default.configured.audio.sink", "type": "Spa:String:JSON", "value": o{"name": m.def}})
		}
		dump = append(dump, o{"id": 40, "type": "PipeWire:Interface:Metadata", "props": o{"metadata.name": "default"}, "metadata": meta})
		return json.Marshal(dump)
	}
	m.ran = append(m.ran, strings.Join(argv, " "))
	switch argv[1] {
	case "set-default":
		for _, s := range m.all() {
			if fmt.Sprint(s.id) == argv[2] {
				m.def = s.name
				return nil, nil
			}
		}
	case "clear-default":
		m.def = ""
		return nil, nil
	case "set-profile":
		for i := range m.devices {
			if fmt.Sprint(m.devices[i].id) == argv[2] {
				_, err := fmt.Sscan(argv[3], &m.devices[i].profile)
				return nil, err
			}
		}
	}
	return nil, fmt.Errorf("no such thing: %q, have %+v", argv, m.all())
}

// A laptop whose sound card has the speakers and HDMI in separate profiles.
func profiles() *machine {
	return &machine{devices: []dev{{id: 50, name: "alsa_card.pci-0000_00_1f.3", profiles: []prof{
		{name: "off", available: "yes"},
		{name: "output:analog-stereo+input:analog-stereo", available: "yes", priority: 6565, sinks: []snk{{id: 60, name: "alsa_output.pci-0000_00_1f.3.analog-stereo"}}},
		{name: "output:hdmi-stereo", available: "yes", priority: 5900, sinks: []snk{{id: 61, name: "alsa_output.pci-0000_00_1f.3.hdmi-stereo"}}},
		{name: "output:hdmi-stereo+input:analog-stereo", available: "yes", priority: 5965, sinks: []snk{{id: 62, name: "alsa_output.pci-0000_00_1f.3.hdmi-stereo"}}},
		{name: "output:hdmi-stereo-extra1", available: "no", priority: 5700},
	}, profile: 1}}}
}

// A newer laptop, with a sink for the speakers and one for each HDMI port.
func ports() *machine {
	return &machine{
		devices: []dev{{id: 50, name: "alsa_card.sof", profiles: []prof{{name: "HiFi", available: "yes"}},
			routes: []rt{{"[Out] Speaker", "unknown", 0}, {"[Out] HDMI1", "no", 1}, {"[Out] HDMI2", "yes", 2}}}},
		sinks: []snk{{60, "alsa_output.sof.HiFi__Speaker__sink", 50, 0}, {61, "alsa_output.sof.HiFi__HDMI1__sink", 50, 1}, {62, "alsa_output.sof.HiFi__HDMI2__sink", 50, 2}},
	}
}

func TestSoundGoesToTheTVAndBack(t *testing.T) {
	for name, tt := range map[string]struct {
		m    *machine
		def  string
		tv   string
		back []string
	}{
		"in another profile": {profiles(), "", "alsa_output.pci-0000_00_1f.3.hdmi-stereo",
			[]string{"wpctl set-profile 50 3", "wpctl set-default 62", "wpctl set-profile 50 1", "wpctl clear-default 0"}},
		"in another profile, after a choice": {profiles(), "alsa_output.pci-0000_00_1f.3.analog-stereo", "alsa_output.pci-0000_00_1f.3.hdmi-stereo",
			[]string{"wpctl set-profile 50 3", "wpctl set-default 62", "wpctl set-profile 50 1", "wpctl set-default 60"}},
		"on another port": {ports(), "", "alsa_output.sof.HiFi__HDMI2__sink",
			[]string{"wpctl set-default 62", "wpctl clear-default 0"}},
		"after a choice": {ports(), "alsa_output.sof.HiFi__Speaker__sink", "alsa_output.sof.HiFi__HDMI2__sink",
			[]string{"wpctl set-default 62", "wpctl set-default 60"}},
	} {
		t.Run(name, func(t *testing.T) {
			tt.m.def = tt.def
			c := Control{Run: tt.m.run}
			was, err := c.ToTV(t.Context())
			if err != nil || tt.m.def != tt.tv {
				t.Fatalf("on %q: %v", tt.m.def, err)
			}
			if err := c.Back(t.Context(), was); err != nil {
				t.Fatal(err)
			}
			if tt.m.def != tt.def || !reflect.DeepEqual(tt.m.ran, tt.back) {
				t.Errorf("on %q after %q", tt.m.def, tt.m.ran)
			}
		})
	}
}

func TestNoSoundOnTheTV(t *testing.T) {
	m := ports()
	m.devices[0].routes[2].available = "no"
	if _, err := (Control{Run: m.run}).ToTV(t.Context()); !errors.Is(err, ErrNone) || m.ran != nil {
		t.Errorf("%v %q", err, m.ran)
	}
}

func TestBackLeavesAnotherChoice(t *testing.T) {
	m := ports()
	m.sinks = append(m.sinks, snk{70, "bluez_output.headphones", 0, 0})
	c := Control{Run: m.run}
	was, err := c.ToTV(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m.def, m.ran = "bluez_output.headphones", nil
	if err := c.Back(t.Context(), was); err != nil || m.ran != nil {
		t.Errorf("%v %q", err, m.ran)
	}
}
