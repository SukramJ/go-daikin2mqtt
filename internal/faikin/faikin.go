// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

// Package faikin decodes the local MQTT interface exposed by Faikin / Faikout
// ESP32 modules (revk/ESP32-Faikout) that replace the Daikin Wi-Fi adapter and
// talk to the indoor unit over its serial bus.
//
// Each module publishes its state to `state/<host>` (and the richer S21 view to
// `state/<host>/status`), and accepts per-setting commands on
// `command/<host>/<suffix>` (e.g. `command/<host>/quiet`, payload
// "true"/"false"). This package is the translation layer between that local
// representation and the daemon's domain model, so the coordinator can read and
// write a unit locally instead of via the ONECTA cloud. It performs no I/O.
package faikin

import (
	"encoding/json"
	"fmt"
)

// State is the decoded `state/<host>` document (the firmware's app-level view).
// Only the fields the daemon maps are modelled; unknown keys are ignored.
type State struct {
	Host string `json:"-"` // set by the caller from the topic, not the payload
	// HasAC reports whether the message actually carried the AC state. Faikin
	// also publishes OS/heartbeat documents to state/<host> (uptime, rssi, …)
	// with no AC fields; processing those would reset every entity to its zero
	// value (power off, temp 0, …), so callers must skip when this is false.
	HasAC bool `json:"-"`
	// Up is the module's own liveness, present on the OS documents: the
	// firmware's Last Will on this topic is `{"up":false}`. Nil when absent.
	Up *bool `json:"up"`

	Online   bool   `json:"online"`
	Power    bool   `json:"power"`
	Mode     string `json:"mode"`  // firmware word: cool|heat|heat_cool|dry|fan_only|off
	Fan      string `json:"fan"`   // firmware word: auto|low|…|high|night|quiet
	Swing    string `json:"swing"` // firmware word: off|H|V|H+V|C|H+C|on
	Quiet    bool   `json:"quiet"` // outdoor silent / low-noise
	Econo    bool   `json:"econo"`
	Powerful bool   `json:"powerful"`
	Streamer bool   `json:"streamer"`
	Comfort  bool   `json:"comfort"`
	Preset   string `json:"preset"`

	Target float64 `json:"target"` // setpoint °C
	Temp   float64 `json:"temp"`   // room temperature °C
	Hum    float64 `json:"hum"`    // relative humidity %
	// Outside is the outdoor temperature in °C. Nil when the document does not
	// carry it: the firmware leaves it out until the unit has told it.
	Outside *float64 `json:"outside"`
	Liquid  float64  `json:"liquid"` // refrigerant liquid-line temperature °C, this unit's own coil (per member, not shared)
	Demand  int      `json:"demand"` // demand-control limit %

	// Live telemetry the cloud does not expose (local-only).
	Consumption int     `json:"consumption"` // current power draw, W
	Comp        float64 `json:"comp"`        // compressor frequency, Hz (shared outdoor value); key comp or compfreq, see ParseState
	// FanFreq is this indoor unit's OWN fan (S21 `RL` reports the responding
	// unit; members differ), published by the firmware as rpm/60 in Hz with
	// the default ha.fanrpm=0 setting. Consumers convert ×60 back to rpm.
	FanFreq float64 `json:"fanfreq"`

	Energy     int64 `json:"energy"`     // lifetime total Wh
	EnergyHeat int64 `json:"energyheat"` // lifetime heating Wh
	EnergyCool int64 `json:"energycool"` // lifetime cooling Wh

	// The module's own addresses, used to link the HA device to its local web UI.
	IPv4 string `json:"ipv4"`
	IPv6 string `json:"ipv6"`
}

// WebURL returns a link to the module's local web UI (http://<ip>/), preferring
// IPv4. Empty when neither address is known.
func (s *State) WebURL() string {
	switch {
	case s.IPv4 != "":
		return "http://" + s.IPv4 + "/"
	case s.IPv6 != "":
		return "http://[" + s.IPv6 + "]/"
	default:
		return ""
	}
}

// ParseState decodes a `state/<host>` payload, tagging it with its host. It
// also sets [State.HasAC] from the presence of the "power" key so callers can
// ignore the OS/heartbeat documents Faikin interleaves on the same topic.
//
// The compressor frequency is read from either of its keys: `comp` in older
// firmware, `compfreq` since December 2026.
func ParseState(host string, payload []byte) (*State, error) {
	var s State
	if err := json.Unmarshal(payload, &s); err != nil {
		return nil, fmt.Errorf("faikin: parse state %q: %w", host, err)
	}
	s.Host = host
	var probe map[string]json.RawMessage
	if json.Unmarshal(payload, &probe) == nil {
		_, s.HasAC = probe["power"]
		if raw, ok := probe["compfreq"]; ok {
			if err := json.Unmarshal(raw, &s.Comp); err != nil {
				return nil, fmt.Errorf("faikin: parse state %q: compfreq: %w", host, err)
			}
		}
	}
	return &s, nil
}

// StateTopic returns the firmware's canonical state topic for a host
// (`state/<host>`). It is retained and the topic every entity in Faikin's own
// HA discovery reads from; the app document carries the full AC state
// (mode as a word, temp = room temperature, target = setpoint). OS/heartbeat
// documents lacking `power` are filtered by [State.HasAC].
func StateTopic(host string) string { return "state/" + host }

// CommandTopic returns a Faikin command topic for a host and setting suffix:
// `command/<host>/<suffix>`, e.g. "command/Klima SZ/quiet". This mirrors the
// firmware's own HA discovery (revk_topic(topiccommand)) — the app name
// ("Faikout") is not part of the path, just as the state topic is `state/<host>`.
// Faikin applies these dedicated per-setting topics (payload "true"/"false" for
// switches) reliably; the combined `command/control` JSON does not take effect
// for outdoor silent on multi-split units.
func CommandTopic(host, suffix string) string {
	return "command/" + host + "/" + suffix
}

// RestartSuffix is the command suffix the revk firmware reserves for restarting
// the module itself: `command/<host>/restart` reaches revk_command("restart"),
// which calls revk_restart(3, "Restart command") (ESP32-RevK revk.c) — the
// payload is not read. It is the command topic of the restart button the
// firmware's own HA discovery publishes (Faikout.c send_ha_config:
// `<topic.ha>/button/<id>restart/config`, cmd_t = command/<host>/restart).
const RestartSuffix = "restart"

// RestartPayload is the press payload Home Assistant's MQTT button sends when
// a discovery names no payload_press. The firmware's own restart button names
// none, so this is byte-for-byte the press the module already accepts from HA;
// the daemon sends the same rather than inventing a second form.
const RestartPayload = "PRESS"

// RestartTopic returns the module's restart command topic, `command/<host>/restart`.
func RestartTopic(host string) string { return CommandTopic(host, RestartSuffix) }

// HAMode maps the Faikin power flag + app mode to an HA climate hvac_mode.
func (s *State) HAMode() string {
	if !s.Power {
		return "off"
	}
	if ha, ok := faikinToHA[s.Mode]; ok {
		return ha
	}
	return "off"
}

// faikinToHA has the words of the firmware's state document (heat_cool and
// fan_only for the automatic and the fan-only mode) and the short forms auto
// and fan.
var faikinToHA = map[string]string{
	"cool":      "cool",
	"heat":      "heat",
	"heat_cool": "heat_cool",
	"auto":      "heat_cool",
	"dry":       "dry",
	"fan_only":  "fan_only",
	"fan":       "fan_only",
}
