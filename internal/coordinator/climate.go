// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"

	hamodel "sukramj.dev/go-hamqtt/model"

	"sukramj.dev/go-mqtt"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
)

// --- Local Faikin fan/swing translation -----------------------------------
//
// Faikin and the ONECTA cloud use different fan/swing vocabularies, so local
// fan/swing control needs an explicit mapping (not a passthrough):
//   - Fan: the cloud uses `auto`/`quiet`/`1`..`5`; Faikin's `command/<host>/fan`
//     matches its own names but falls back to the first character, so the
//     single-char codes `A`/`Q`/`1`..`5` work for any unit (3- or 5-speed).
//   - Swing: the cloud has two axes (vertical `swing_mode`, horizontal
//     `swing_h_mode`); Faikin has one combined `swing` (off/H/V/H+V/C/H+C). A
//     per-axis write is combined with the other axis's current state.

// cloudFanToFaikin maps a canonical cloud fan value to a `command/<host>/fan`
// payload (a single Faikin fan character). ok is false for values Faikin cannot
// express, so the caller falls back to the cloud.
func cloudFanToFaikin(v string) (string, bool) {
	switch v {
	case "auto":
		return "A", true
	case "quiet":
		return "Q", true
	case "1", "2", "3", "4", "5":
		return v, true
	}
	return "", false
}

// faikinFanToCloud maps the Faikin state document's `fan` word back to the
// canonical cloud fan value the climate fan_mode entity expects. ok is false
// for a word this function does not map, so the caller publishes nothing rather
// than a value that is not one of the entity's advertised fan_modes.
//
// The cloud side is auto, quiet and the numbered speeds 1..5: the ONECTA API
// (https://developer.cloud.daikineurope.com) gives a fanSpeed.currentMode of
// quiet, auto or fixed, with fixed an integer, and parseFanSpeed expands fixed
// into the numbers. These words map to themselves.
//
// The firmware names the speeds in words. By its source (ESP32-Faikout,
// ESP/main/Faikout.c, fans_5_auto and fans_3_auto) the state document says
// auto, low, lowMedium, medium, mediumHigh, high or night on a unit with five
// speeds, and auto, low, medium, high or quiet on one with three. Its commands
// name the same steps A, 1..5 and Q, on both kinds of unit: low is 1, medium 3
// and high 5, and Q is what one calls night and the other quiet.
//
// In local mode the Faikin read path OWNS fan_mode: the cloud poll is
// suppressed for a mapped device (see localFanSwing in publishClimateAux).
func faikinFanToCloud(v string) (string, bool) {
	switch v {
	case "auto", "quiet", "1", "2", "3", "4", "5":
		return v, true
	case "low":
		return "1", true
	case "lowMedium":
		return "2", true
	case "medium":
		return "3", true
	case "mediumHigh":
		return "4", true
	case "high":
		return "5", true
	case "night":
		return "quiet", true
	}
	return "", false
}

// faikinSwingAxes derives the (vertical, horizontal) cloud swing states from
// Faikin's combined `swing` value.
func faikinSwingAxes(s string) (vertical, horizontal string) {
	switch s {
	case "V":
		return "swing", "stop"
	case "H":
		return "stop", "swing"
	case "H+V", "on":
		return "swing", "swing"
	case "C":
		return "windnice", "stop" // comfort airflow is vertical
	case "H+C":
		return "windnice", "swing"
	default: // "off"
		return "stop", "stop"
	}
}

// faikinSwingCombine builds Faikin's combined `swing` command from the desired
// vertical+horizontal cloud states. knowsHC says that the firmware has a word
// for comfort airflow with horizontal swing; older firmware reads `H+C` as "no
// swing, no comfort", so there comfort is sent alone.
func faikinSwingCombine(vertical, horizontal string, knowsHC bool) string {
	if vertical == "windnice" {
		if horizontal == "swing" && knowsHC {
			return "H+C"
		}
		return "C" // comfort airflow
	}
	switch v, h := vertical == "swing", horizontal == "swing"; {
	case v && h:
		return "H+V"
	case v:
		return "V"
	case h:
		return "H"
	default:
		return "off"
	}
}

// faikinAux publishes a per-setting Faikin command (`command/<host>/<suffix>`).
func (c *Coordinator) faikinAux(ctx context.Context, host, suffix, value string) error {
	return c.deps.FaikinMQTT.Publish(ctx, faikin.CommandTopic(host, suffix), []byte(value), mqtt.QoS0, false)
}

// climateAux holds the fan / swing / preset option lists and current values
// extracted from a climateControl management point's fanControl (and
// powerfulMode) for the active operation mode.
type climateAux struct {
	fanMode     string
	fanModes    []string
	swing       string
	swingModes  []string
	swingH      string
	swingHModes []string
	preset      string
	presetModes []string
}

// langDE is the language code for which the climate aux dropdowns are
// localized; any other code keeps the raw (English) values.
const langDE = "de"

// German display labels for the climate fan/swing/preset dropdowns, keyed by
// the canonical (lower-cased) Daikin value. These are this project's own German
// renderings of the underlying technical concepts; values not listed here show
// as themselves (numeric fan speeds, unmapped modes).
//
// They are DISPLAY labels only. The status item carries the token
// (mqtt-smarthome 2.0 / openccu-loom ADR 0083), the discovery payload lists the
// label and maps one onto the other in both directions through the role's
// state and command templates, and the set path reverses a label that still
// arrives (see [canonicalAux]). Before 0.14 the label itself travelled on the
// wire, because MQTT discovery's option list is both the displayed text and
// the command value.
var (
	fanModeDE = map[string]string{
		"auto":  "Automatik",
		"quiet": "Leise",
	}
	swingModeDE = map[string]string{
		"stop":                "Aus",
		"swing":               "Schwenken",
		"windnice":            "Sanfter Luftstrom",
		"floorheatingairflow": "Luftstrom Fußbodenheizung",
	}
	presetModeDE = map[string]string{
		"boost": "Boost",
	}
)

// auxEnum is one option list as the token/label pairing discovery renders: the
// tokens in API order, with a German label where the table has one.
func auxEnum(codes []string, de map[string]string) *hamodel.Enum {
	if len(codes) == 0 {
		return nil
	}
	e := &hamodel.Enum{Codes: codes, Labels: map[string]hamodel.Localized{}}
	for _, code := range codes {
		if label, ok := de[code]; ok {
			e.Labels[code] = hamodel.Localized{Lang: map[string]string{langDE: label}}
		}
	}
	return e
}

// canonicalAux reverses a (possibly localized) value back to the canonical
// lower-cased Daikin token: a German label from the table in any language
// (a consumer written against 0.13's labels keeps working — spec §5.3's MAY),
// and any other value lower-cased, which is the case-insensitive token match
// §5.3 asks for. Numeric fan speeds pass through.
func canonicalAux(value string, table map[string]string) string {
	for canon, de := range table {
		if strings.EqualFold(de, value) {
			return canon
		}
	}
	return strings.ToLower(value)
}

// info converts the option lists into the discovery-facing [hass.ClimateInfo].
func (a climateAux) info() hass.ClimateInfo {
	return hass.ClimateInfo{
		FanModes:             auxEnum(a.fanModes, fanModeDE),
		SwingModes:           auxEnum(a.swingModes, swingModeDE),
		SwingHorizontalModes: auxEnum(a.swingHModes, swingModeDE),
		PresetModes:          auxEnum(a.presetModes, presetModeDE),
	}
}

// parseClimateAux extracts fan/swing/preset state and options for the active
// operation mode. mode is the current operationMode value.
func parseClimateAux(mp model.ManagementPoint, mode string) climateAux {
	var a climateAux

	if fc, ok := mp.Characteristics["fanControl"]; ok && mode != "" {
		modeObj, ok := jsonPath(fc.Value, "operationModes", mode)
		if ok {
			parseFanSpeed(modeObj, &a)
			parseFanDirection(modeObj, &a)
		}
	}

	// Presets: boost (powerfulMode). "none" is implicit in Home Assistant and
	// MUST NOT appear in preset_modes (HA rejects the whole climate config
	// otherwise), but it is still a valid current state. holidayMode (away) is
	// not yet settable through this bridge, so it is not advertised.
	if pm, ok := mp.Characteristics["powerfulMode"]; ok {
		a.presetModes = []string{"boost"}
		if s, _ := pm.String(); s == "on" {
			a.preset = "boost"
		} else {
			a.preset = "none"
		}
	}
	return a
}

// parseFanSpeed fills the fan-mode fields. "fixed" is expanded into the
// numeric speed range (e.g. 1..5).
func parseFanSpeed(modeObj json.RawMessage, a *climateAux) {
	fs, ok := jsonGet(modeObj, "fanSpeed")
	if !ok {
		return
	}
	cur, ok := jsonGet(fs, "currentMode")
	if !ok {
		return
	}
	curVal := jsonString(cur, "value")
	values := jsonStringSlice(cur, "values")

	var lo, hi float64 = 1, 5
	if fixed, ok := jsonPath(fs, "modes", "fixed"); ok {
		if v, ok := jsonFloat(fixed, "minValue"); ok {
			lo = v
		}
		if v, ok := jsonFloat(fixed, "maxValue"); ok {
			hi = v
		}
	}
	for _, v := range values {
		if v == "fixed" {
			for n := int(lo); n <= int(hi); n++ {
				a.fanModes = append(a.fanModes, strconv.Itoa(n))
			}
			continue
		}
		a.fanModes = append(a.fanModes, v)
	}

	if curVal == "fixed" {
		if fixed, ok := jsonPath(fs, "modes", "fixed"); ok {
			if v, ok := jsonFloat(fixed, "value"); ok {
				a.fanMode = strconv.Itoa(int(v))
			}
		}
	} else {
		a.fanMode = curVal
	}
}

// parseFanDirection fills the swing fields (lower-cased for HA).
func parseFanDirection(modeObj json.RawMessage, a *climateAux) {
	fd, ok := jsonGet(modeObj, "fanDirection")
	if !ok {
		return
	}
	if v, ok := jsonPath(fd, "vertical", "currentMode"); ok {
		a.swing = strings.ToLower(jsonString(v, "value"))
		for _, s := range jsonStringSlice(v, "values") {
			a.swingModes = append(a.swingModes, strings.ToLower(s))
		}
	}
	if h, ok := jsonPath(fd, "horizontal", "currentMode"); ok {
		a.swingH = strings.ToLower(jsonString(h, "value"))
		for _, s := range jsonStringSlice(h, "values") {
			a.swingHModes = append(a.swingHModes, strings.ToLower(s))
		}
	}
}

// climateInfos builds the discovery climate option lists keyed by
// deviceID|embeddedID.
func climateInfos(devices []model.Device) map[string]hass.ClimateInfo {
	out := map[string]hass.ClimateInfo{}
	for _, d := range devices {
		for _, mp := range d.ManagementPoints {
			if mp.Type != "climateControl" {
				continue
			}
			a := parseClimateAux(mp, currentMode(mp))
			out[d.ID+"|"+mp.EmbeddedID] = a.info()
		}
	}
	return out
}

// publishClimateAux publishes the synthetic fan/swing/preset state topics.
func (c *Coordinator) publishClimateAux(ctx context.Context, devices []model.Device) {
	for _, d := range devices {
		for _, mp := range d.ManagementPoints {
			if mp.Type != "climateControl" {
				continue
			}
			a := parseClimateAux(mp, currentMode(mp))
			pub := func(suffix, val string) {
				c.publishState(ctx, c.topicRoot.Slot(d.ID, mp.EmbeddedID, suffix).State(), noneIfEmpty(val))
			}
			// In local mode the Faikin read path owns fan/swing (the cloud poll's
			// values are stale for a locally-controlled unit), so skip them here.
			localFanSwing := c.localServes(d.ID, mp.EmbeddedID)
			// The status items carry the token; discovery maps it onto the
			// localized option Home Assistant lists.
			if len(a.fanModes) > 0 && !localFanSwing {
				pub(hass.FanModeTopic, a.fanMode)
			}
			if len(a.swingModes) > 0 && !localFanSwing {
				pub(hass.SwingModeTopic, a.swing)
			}
			if len(a.swingHModes) > 0 && !localFanSwing {
				pub(hass.SwingHModeTopic, a.swingH)
			}
			// In local mode the Faikin read path owns preset (mirrors powerful),
			// so skip the cloud value here — it is stale for a local unit and
			// would snap the preset back, making boost untoggleable.
			if len(a.presetModes) > 0 && !localFanSwing {
				pub(hass.PresetModeTopic, a.preset)
			}
		}
	}
}

// currentMode returns the climateControl active operationMode value.
func currentMode(mp model.ManagementPoint) string {
	if ch, ok := mp.Characteristics["operationMode"]; ok {
		if s, ok := ch.String(); ok {
			return s
		}
	}
	return ""
}

// --- climate aux write handlers --------------------------------------------

// handleFanModeWrite sets the fan speed. A numeric mode switches fanSpeed to
// "fixed" and sets the fixed value; named modes (auto/quiet) set currentMode.
func (c *Coordinator) handleFanModeWrite(ctx context.Context, req writeReq) {
	// The token, in any case; a localized label is reversed to it.
	payload := canonicalAux(strings.TrimSpace(req.payload), fanModeDE)
	// Local-first: route to Faikin's command/<host>/fan when mapped.
	if host, ok := c.localHost(req.deviceID); ok && c.localServes(req.deviceID, req.embeddedID) {
		if fv, ok := cloudFanToFaikin(payload); ok {
			if err := c.faikinAux(ctx, host, "fan", fv); err != nil {
				c.rejectWriteErr("coordinator.local_fan_failed", req, err)
			}
			return
		}
		// Unmappable fan value → fall through to the cloud.
	}
	mode := c.mode(req)
	if mode == "" {
		return
	}
	base := "/operationModes/" + mode + "/fanSpeed"
	if n, err := strconv.Atoi(payload); err == nil {
		c.patchClimate(ctx, req, "fanControl", base+"/currentMode", "fixed")
		c.patchClimate(ctx, req, "fanControl", base+"/modes/fixed", n)
		return
	}
	c.patchClimate(ctx, req, "fanControl", base+"/currentMode", payload)
}

// handleSwingWrite sets a swing direction (vertical / horizontal).
func (c *Coordinator) handleSwingWrite(ctx context.Context, req writeReq, direction string) {
	// The token, in any case; a localized label is reversed to it.
	daikinVal := canonicalAux(strings.TrimSpace(req.payload), swingModeDE)
	// Local-first: combine this axis with the other axis's current state into
	// Faikin's single `swing` command. floorheatingairflow has no Faikin
	// equivalent, so it still goes to the cloud.
	if host, ok := c.localHost(req.deviceID); ok && c.localServes(req.deviceID, req.embeddedID) &&
		daikinVal != "floorheatingairflow" {
		current := c.currentFaikinSwing(req.deviceID)
		v, h := faikinSwingAxes(current)
		if direction == "vertical" {
			v = daikinVal
		} else {
			h = daikinVal
		}
		if err := c.faikinAux(ctx, host, "swing", faikinSwingCombine(v, h, current == "H+C")); err != nil {
			c.rejectWriteErr("coordinator.local_swing_failed", req, err)
		}
		return
	}
	mode := c.mode(req)
	if mode == "" {
		return
	}
	// Restore the known mixed-case Daikin spellings (the cloud API is case-sensitive).
	switch daikinVal {
	case "windnice":
		daikinVal = "windNice"
	case "floorheatingairflow":
		daikinVal = "floorHeatingAirflow"
	}
	path := "/operationModes/" + mode + "/fanDirection/" + direction + "/currentMode"
	c.patchClimate(ctx, req, "fanControl", path, daikinVal)
}

// currentFaikinSwing returns the device's last-seen combined Faikin swing value
// (default "off"), used to combine a per-axis write with the other axis.
func (c *Coordinator) currentFaikinSwing(deviceID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if st, ok := c.lastLocal[deviceID]; ok && st != nil {
		return st.Swing
	}
	return "off"
}

// handlePresetWrite maps the HA preset to powerfulMode (boost/none).
func (c *Coordinator) handlePresetWrite(ctx context.Context, req writeReq) {
	switch canonicalAux(strings.TrimSpace(req.payload), presetModeDE) {
	case "boost":
		c.patchClimate(ctx, req, "powerfulMode", "", "on")
	case "none":
		c.patchClimate(ctx, req, "powerfulMode", "", "off")
	default:
		c.rejectWrite("coordinator.write_bad_preset", req)
	}
}

// mode returns the cached operationMode for the request's management point.
func (c *Coordinator) mode(req writeReq) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.modeCache[req.deviceID+"/"+req.embeddedID]
	if m == "" {
		c.deps.Logger.Warn("coordinator.write_no_mode",
			slog.String("topic", c.setTopic(req)), slog.String("payload", req.payload))
	}
	return m
}

// patchClimate applies a climate sub-setting via the active backend (local
// Faikin or cloud) and logs the outcome.
func (c *Coordinator) patchClimate(ctx context.Context, req writeReq, characteristic, path string, value any) {
	if err := c.setCharacteristic(ctx, req.deviceID, req.embeddedID, characteristic, value, path); err != nil {
		c.rejectWriteErr("coordinator.patch_failed", req, err,
			slog.String("characteristic", characteristic))
		return
	}
	c.deps.Logger.Info("coordinator.patched",
		slog.String("device", req.deviceID), slog.String("characteristic", characteristic),
		slog.String("path", path), slog.String("value", req.payload))
}

// --- small JSON helpers ----------------------------------------------------

func jsonGet(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	v, ok := m[key]
	return v, ok
}

func jsonPath(raw json.RawMessage, keys ...string) (json.RawMessage, bool) {
	cur := raw
	for _, k := range keys {
		v, ok := jsonGet(cur, k)
		if !ok {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func jsonString(raw json.RawMessage, key string) string {
	v, ok := jsonGet(raw, key)
	if !ok {
		return ""
	}
	var s string
	_ = json.Unmarshal(v, &s)
	return s
}

func jsonFloat(raw json.RawMessage, key string) (float64, bool) {
	v, ok := jsonGet(raw, key)
	if !ok {
		return 0, false
	}
	var f float64
	if json.Unmarshal(v, &f) != nil {
		return 0, false
	}
	return f, true
}

func jsonStringSlice(raw json.RawMessage, key string) []string {
	v, ok := jsonGet(raw, key)
	if !ok {
		return nil
	}
	var s []string
	_ = json.Unmarshal(v, &s)
	return s
}
