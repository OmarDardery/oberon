// Package sound moves the sound to a TV and back, through PipeWire's pw-dump
// and WirePlumber's wpctl.
//
// Laptops offer a TV's sound in one of two ways: as an output of its own for
// each port, or as another profile of the one sound card, which turns the
// speakers off.
package sound

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrNone means that no TV offers sound, or not yet: that takes a moment
// after it was plugged in.
var ErrNone = errors.New("no sound output for the TV")

// Control runs the commands.
type Control struct {
	Run func(ctx context.Context, argv ...string) ([]byte, error)
}

// Was is what to go back to.
type Was struct {
	// TV is the output that ToTV chose.
	TV string `json:"tv"`
	// Sink is the output that was chosen before. Empty: none was, and
	// WirePlumber picked one.
	Sink string `json:"sink,omitempty"`
	// Card had Profile before ToTV gave it TVProfile.
	Card      string `json:"card,omitempty"`
	Profile   string `json:"profile,omitempty"`
	TVProfile string `json:"tvProfile,omitempty"`
}

type profile struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	Priority  int    `json:"priority"`
	Available string `json:"available"`
}

type route struct {
	Direction string `json:"direction"`
	Name      string `json:"name"`
	Available string `json:"available"`
	Devices   []int  `json:"devices"`
}

type object struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	Info struct {
		Props struct {
			Class  string `json:"media.class"`
			Node   string `json:"node.name"`
			Card   string `json:"device.name"`
			CardID int    `json:"device.id"`
			Port   *int   `json:"card.profile.device"`
		} `json:"props"`
		Params struct {
			Profiles []profile `json:"EnumProfile"`
			Profile  []profile `json:"Profile"`
			Routes   []route   `json:"EnumRoute"`
		} `json:"params"`
	} `json:"info"`
	Metadata []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	} `json:"metadata"`
}

type state struct {
	cards, sinks []object
	chosen       string
}

func (c Control) look(ctx context.Context) (state, error) {
	var s state
	out, err := c.Run(ctx, "pw-dump")
	if err != nil {
		return s, err
	}
	// One object that looks different must not hide the others.
	var raw []json.RawMessage
	if err := json.Unmarshal(out, &raw); err != nil {
		return s, fmt.Errorf("pw-dump: %w", err)
	}
	for _, r := range raw {
		var o object
		if json.Unmarshal(r, &o) != nil {
			continue
		}
		switch {
		case o.Info.Props.Class == "Audio/Device":
			s.cards = append(s.cards, o)
		case o.Info.Props.Class == "Audio/Sink":
			s.sinks = append(s.sinks, o)
		}
		for _, m := range o.Metadata {
			var v struct{ Name string }
			if m.Key == "default.configured.audio.sink" && json.Unmarshal(m.Value, &v) == nil {
				s.chosen = v.Name
			}
		}
	}
	return s, nil
}

func forTV(name string) bool {
	name = strings.ToLower(name)
	return strings.Contains(name, "hdmi") || strings.Contains(name, "displayport")
}

// plugged says whether something is connected to a sink's port: "yes", "no"
// or "unknown".
func (s state) plugged(sink object) string {
	p := sink.Info.Props
	if i := slices.IndexFunc(s.cards, func(c object) bool { return c.ID == p.CardID }); i >= 0 && p.Port != nil {
		for _, r := range s.cards[i].Info.Params.Routes {
			if r.Direction == "Output" && slices.Contains(r.Devices, *p.Port) {
				return r.Available
			}
		}
	}
	return "unknown"
}

// tvSink is the sink of a TV that is plugged in.
func (s state) tvSink() (object, bool) {
	var maybe *object
	for i, o := range s.sinks {
		if !forTV(o.Info.Props.Node) {
			continue
		}
		switch s.plugged(o) {
		case "yes":
			return o, true
		case "no":
		default:
			if maybe == nil {
				maybe = &s.sinks[i]
			}
		}
	}
	if maybe == nil {
		return object{}, false
	}
	return *maybe, true
}

func (s state) sink(name string) (object, bool) {
	i := slices.IndexFunc(s.sinks, func(o object) bool { return o.Info.Props.Node == name })
	if i < 0 {
		return object{}, false
	}
	return s.sinks[i], true
}

func (c Control) wpctl(ctx context.Context, what string, args ...int) error {
	argv := []string{"wpctl", what}
	for _, a := range args {
		argv = append(argv, strconv.Itoa(a))
	}
	_, err := c.Run(ctx, argv...)
	return err
}

// ToTV sends the sound to the TV that is plugged in.
func (c Control) ToTV(ctx context.Context) (Was, error) {
	s, err := c.look(ctx)
	if err != nil {
		return Was{}, err
	}
	was := Was{Sink: s.chosen}
	sink, ok := s.tvSink()
	if !ok {
		card, now, tv, ok := s.tvProfile()
		if !ok {
			return Was{}, ErrNone
		}
		was.Card, was.Profile, was.TVProfile = card.Info.Props.Card, now, tv.Name
		if err := c.wpctl(ctx, "set-profile", card.ID, tv.Index); err != nil {
			return Was{}, err
		}
		sink, err = c.wait(ctx, state.tvSink)
		if err != nil {
			return was, err
		}
	}
	was.TV = sink.Info.Props.Node
	return was, c.wpctl(ctx, "set-default", sink.ID)
}

// wait looks until find has a sink: a card's new profile takes a moment.
func (c Control) wait(ctx context.Context, find func(state) (object, bool)) (object, error) {
	for try := 0; ; try++ {
		s, err := c.look(ctx)
		if err != nil {
			return object{}, err
		}
		if o, ok := find(s); ok {
			return o, nil
		}
		if try == 20 {
			return object{}, ErrNone
		}
		select {
		case <-ctx.Done():
			return object{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// tvProfile finds a card with a profile for a TV that is plugged in, and the
// name of its profile now.
func (s state) tvProfile() (card object, now string, tv profile, ok bool) {
	for _, d := range s.cards {
		p := d.Info.Params
		fit := slices.DeleteFunc(slices.Clone(p.Profiles), func(p profile) bool { return p.Available != "yes" || !forTV(p.Name) })
		if len(fit) == 0 || len(p.Profile) == 0 {
			continue
		}
		best := slices.MaxFunc(fit, func(a, b profile) int { return cmp.Compare(a.Priority, b.Priority) })
		return d, p.Profile[0].Name, best, true
	}
	return object{}, "", profile{}, false
}

// Back undoes ToTV. Where somebody chose something else since, that stays.
func (c Control) Back(ctx context.Context, was Was) error {
	s, err := c.look(ctx)
	if err != nil {
		return err
	}
	for _, d := range s.cards {
		p := d.Info.Params
		if was.Card == "" || d.Info.Props.Card != was.Card || len(p.Profile) == 0 || p.Profile[0].Name != was.TVProfile {
			continue
		}
		if i := slices.IndexFunc(p.Profiles, func(p profile) bool { return p.Name == was.Profile }); i >= 0 {
			err = c.wpctl(ctx, "set-profile", d.ID, p.Profiles[i].Index)
		}
	}
	if s.chosen != was.TV {
		return err
	}
	if was.Sink != "" {
		if old, e := c.wait(ctx, func(s state) (object, bool) { return s.sink(was.Sink) }); e == nil {
			return errors.Join(err, c.wpctl(ctx, "set-default", old.ID))
		}
	}
	return errors.Join(err, c.wpctl(ctx, "clear-default", 0))
}
