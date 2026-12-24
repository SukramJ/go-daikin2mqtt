// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"strconv"
	"strings"

	"sukramj.dev/go-mqtt"

	"github.com/SukramJ/go-daikin2mqtt/internal/diag"
	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
)

// setCharacteristic applies one setting change to a management point, choosing
// the control backend per point: the local Faikin interface when a Faikin module
// serves the point (see [Coordinator.localServes]) AND the characteristic is
// locally controllable, otherwise the ONECTA cloud (PATCH). Characteristics
// Faikin does not model (e.g. mode-scoped fan direction the local firmware
// expresses differently) fall through to the cloud, so local mode degrades
// gracefully rather than dropping a command.
func (c *Coordinator) setCharacteristic(ctx context.Context, deviceID, embeddedID, characteristic string, value any, path string) error {
	if err := c.applySet(ctx, deviceID, embeddedID, characteristic, value, path); err != nil {
		return err
	}
	c.noteWrite(deviceID, embeddedID, characteristic, value)
	return nil
}

// applySet routes one setting change to the local Faikin command topic or the
// ONECTA cloud (see setCharacteristic).
func (c *Coordinator) applySet(ctx context.Context, deviceID, embeddedID, characteristic string, value any, path string) error {
	if host, ok := c.localHost(deviceID); ok && c.localServes(deviceID, embeddedID) {
		if suffix, payload, ok := faikinCommand(characteristic, value); ok {
			topic := faikin.CommandTopic(host, suffix)
			if err := c.deps.FaikinMQTT.Publish(ctx, topic, []byte(payload), mqtt.QoS0, false); err != nil {
				return diag.FaikinWrite(err)
			}
			return nil
		}
		// Not locally controllable → fall through to the cloud below.
	}
	return c.deps.Client.Patch(ctx, deviceID, embeddedID, characteristic, value, path)
}

// noteWrite folds a successful power/mode write into the caches, so decisions
// taken before the next poll or Faikin status (the mode sync's off/conflict
// checks, {mode} PATCH paths) see the value just written instead of the stale
// last-snapshot one. econo feeds the group latch: a standby unit executes the
// econo command but never confirms it on the serial bus, so the written value
// is the only truth until a running unit reports it (see localOutdoorAgg).
func (c *Coordinator) noteWrite(deviceID, embeddedID, characteristic string, value any) {
	switch characteristic {
	case "onOffMode":
		c.mu.Lock()
		// The power of the unit, not that of its hot water tank.
		if emb, ok := c.climateEmbedded[deviceID]; !ok || emb == embeddedID {
			c.powerCache[deviceID] = truthy(value)
		}
		c.mu.Unlock()
	case "operationMode":
		if s := toStr(value); s != "" {
			c.mu.Lock()
			c.modeCache[deviceID+"/"+embeddedID] = s
			c.mu.Unlock()
		}
	case "econoMode":
		group := c.groupKey(deviceID) // locks c.mu; must stay outside the Lock below
		c.mu.Lock()
		c.econoLatch[group] = truthy(value)
		c.mu.Unlock()
	}
}

// localHost returns the Faikin host for a device when local control is active
// and the device is mapped, else ("", false).
func (c *Coordinator) localHost(deviceID string) (string, bool) {
	if c.deps.FaikinMQTT == nil || !c.deps.Cfg.LocalEnabled() {
		return "", false
	}
	return c.deps.Cfg.FaikinHost(deviceID)
}

// daikinToS21Mode maps an ONECTA operationMode value to the single-letter S21
// mode the Faikin `command/mode` topic expects.
var daikinToS21Mode = map[string]string{
	"cooling": "C",
	"heating": "H",
	"auto":    "A",
	"dry":     "D",
	"fanOnly": "F",
}

// faikinCommand translates a single ONECTA characteristic write into a Faikin
// command — the dedicated `command/<host>/<suffix>` topic's suffix and its
// payload (switches use `true`/`false`, matching the firmware's own HA
// discovery; the firmware also accepts "1"/"on"). ok is false for
// characteristics the local firmware does not model, so the caller falls back to
// the cloud.
func faikinCommand(characteristic string, value any) (suffix, payload string, ok bool) {
	// Faikin switches use a boolean payload (matching the firmware's own HA
	// discovery, pl_on/pl_off = true/false; checkbool also accepts "1"/"on").
	onoff := func(v any) string {
		if truthy(v) {
			return "true"
		}
		return "false"
	}
	switch characteristic {
	case "onOffMode":
		return "power", onoff(value), true
	case "powerfulMode":
		return "powerful", onoff(value), true
	case "econoMode":
		return "econo", onoff(value), true
	case "streamerMode":
		return "streamer", onoff(value), true
	case "outdoorSilentMode":
		return "quiet", onoff(value), true
	case "operationMode":
		m, ok := daikinToS21Mode[toStr(value)]
		if !ok {
			return "", "", false
		}
		return "mode", m, true
	case "temperatureControl":
		f, ok := toFloat(value)
		if !ok {
			return "", "", false
		}
		return "temp", strconv.FormatFloat(f, 'f', -1, 64), true
	case "demandControl":
		f, ok := toFloat(value)
		if !ok {
			return "", "", false
		}
		// Demand is a 0..100 % limit; out-of-range values fall through to the
		// cloud, which rejects them itself.
		if f < 0 || f > 100 {
			return "", "", false
		}
		return "demand", strconv.Itoa(int(f)), true
	}
	return "", "", false
}

// truthy interprets the on/off forms ONECTA and HA use as a boolean.
func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "on", "true", "1":
			return true
		}
		return false
	}
	return false
}

func toStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}
