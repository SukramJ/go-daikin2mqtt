// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package faikin

import (
	"testing"
)

// realState is a `state/<host>` payload in the form a Faikout module (revk
// firmware, app "Faikout") sends it, with an invented module id.
const realState = `{"ts":"2026-06-19T10:37:06Z","id":"020000000031","app":"Faikout","version":"158decaf","online":true,"power":true,"target":22.50,"actarget":22.50,"temp":21.00,"hum":66.00,"achome":21.00,"outside":28.00,"liquid":13.00,"demand":100,"energy":772600,"energyheat":71000,"energycool":117300,"consumption":0,"fanfreq":0.0,"comp":19,"mode":"cool","fan":"auto","streamer":false,"quiet":false,"econo":true,"comfort":false,"powerful":false,"sensor":false,"swing":"off","preset":"eco","autoe":true}`

func TestParseState(t *testing.T) {
	s, err := ParseState("Klima SZ", []byte(realState))
	if err != nil {
		t.Fatal(err)
	}
	if s.Host != "Klima SZ" {
		t.Errorf("Host = %q", s.Host)
	}
	if !s.HasAC {
		t.Error("full document should set HasAC=true")
	}
	cases := map[string]struct{ got, want any }{
		"power":       {s.Power, true},
		"mode":        {s.Mode, "cool"},
		"target":      {s.Target, 22.5},
		"temp":        {s.Temp, 21.0},
		"hum":         {s.Hum, 66.0},
		"outside":     {*s.Outside, 28.0},
		"fan":         {s.Fan, "auto"},
		"swing":       {s.Swing, "off"},
		"quiet":       {s.Quiet, false},
		"econo":       {s.Econo, true},
		"powerful":    {s.Powerful, false},
		"demand":      {s.Demand, 100},
		"energy":      {s.Energy, int64(772600)},
		"energyheat":  {s.EnergyHeat, int64(71000)},
		"energycool":  {s.EnergyCool, int64(117300)},
		"liquid":      {s.Liquid, 13.0},
		"consumption": {s.Consumption, 0},
		"fanfreq":     {s.FanFreq, 0.0},
		"comp":        {s.Comp, 19.0},
	}
	for name, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", name, c.got, c.want)
		}
	}
}

// TestCompressorFrequencyUnderEitherKey holds that the compressor frequency is
// read from the key of older firmware and from that of newer.
func TestCompressorFrequencyUnderEitherKey(t *testing.T) {
	for _, key := range []string{"comp", "compfreq"} {
		s, err := ParseState("Klima SZ", []byte(`{"power":true,"`+key+`":42}`))
		if err != nil {
			t.Fatal(err)
		}
		if s.Comp != 42 {
			t.Errorf("key %q: compressor frequency = %v, want 42", key, s.Comp)
		}
	}
}

func TestHAMode(t *testing.T) {
	cases := []struct {
		power bool
		mode  string
		want  string
	}{
		{true, "cool", "cool"},
		{true, "heat", "heat"},
		{true, "auto", "heat_cool"},
		{true, "dry", "dry"},
		{true, "fan", "fan_only"},
		// The words the firmware's state document uses for the two.
		{true, "heat_cool", "heat_cool"},
		{true, "fan_only", "fan_only"},
		{false, "cool", "off"}, // power off wins
		{true, "weird", "off"}, // unknown mode
	}
	for _, c := range cases {
		s := &State{Power: c.power, Mode: c.mode}
		if got := s.HAMode(); got != c.want {
			t.Errorf("HAMode(power=%v mode=%q) = %q, want %q", c.power, c.mode, got, c.want)
		}
	}
}

func TestTopics(t *testing.T) {
	if got := StateTopic("Klima SZ"); got != "state/Klima SZ" {
		t.Errorf("StateTopic = %q", got)
	}
	if got := CommandTopic("Klima SZ", "quiet"); got != "command/Klima SZ/quiet" {
		t.Errorf("CommandTopic = %q", got)
	}
}

// osHeartbeat is an OS/heartbeat document as Faikin interleaves it on
// state/<host> — it carries no AC fields and must not be treated as state.
const osHeartbeat = `{"ts":"2026-06-19T15:00:00Z","id":"020000000031","up":true,"uptime":332961,"mqtt-up":16744,"mem":87788,"spi":2086892,"rssi":-54}`

func TestParseStateSkipsOSHeartbeat(t *testing.T) {
	s, err := ParseState("Klima GA", []byte(osHeartbeat))
	if err != nil {
		t.Fatal(err)
	}
	if s.HasAC {
		t.Error("OS heartbeat must set HasAC=false (no AC fields)")
	}
}
