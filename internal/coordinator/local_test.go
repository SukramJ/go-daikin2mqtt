// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"sukramj.dev/go-mqtt"

	"github.com/SukramJ/go-daikin2mqtt/internal/catalog"
	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
	"github.com/SukramJ/go-daikin2mqtt/internal/process"
)

// realFaikinState is a `state/<host>` payload with the fields of a Faikin module
// this package reads.
const realFaikinState = `{"online":true,"power":true,"target":22.50,"temp":21.00,"hum":66.00,"outside":28.00,"liquid":13.00,"demand":100,"consumption":120,"comp":25.0,"fanfreq":9.5,"energy":772600,"energyheat":71000,"energycool":117300,"mode":"cool","fan":"auto","streamer":false,"quiet":false,"econo":true,"comfort":false,"powerful":false,"swing":"off","preset":"eco"}`

func localReadCoordinator(t *testing.T, faikinMQTT, mainMQTT *stubMQTT) *Coordinator {
	t.Helper()
	cfg := &config.Config{
		MQTTTopic:         "daikin",
		Language:          "de",
		LocalMode:         true,
		LocalFaikinPrefix: "Faikout",
		LocalDeviceMap:    map[string]string{"dev1": "Klima SZ"},
	}
	return New(Deps{
		Cfg: cfg, Client: &stubCloud{}, MQTT: mainMQTT, FaikinMQTT: faikinMQTT,
		Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	})
}

func TestPublishLocalState(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	// Simulate a prior cloud poll having learned the device's embeddedID.
	c.climateEmbedded["dev1"] = "climateControl"

	st, err := faikin.ParseState("Klima SZ", []byte(realFaikinState))
	if err != nil {
		t.Fatal(err)
	}
	c.publishLocalState(context.Background(), "dev1", st)

	// The same vocabulary as the cloud path: booleans, numbers, API tokens.
	want := map[string]any{
		"power":                true,
		"hvac_mode":            "cool",
		"room_temperature":     21.0,
		"temperature_setpoint": 22.5,
		"operation_mode":       "cooling", // the token, not the label (Language=de)
		"powerful_mode":        false,
		"econo_mode":           true,  // econo:true in the payload
		"streamer":             false, // streamer:false
		"outdoor_silent":       false, // quiet:false
		"demand_control":       100.0, // demand:100
		// Local-only telemetry; energy Wh -> kWh.
		"energy_total":            772.6,
		"heating_energy_total":    71.0,
		"cooling_energy_total":    117.3,
		"power_consumption":       120.0,
		"compressor_frequency":    25.0,
		"fan_speed":               570.0, // fanfreq 9.5 Hz × 60 = rpm
		"refrigerant_temperature": 13.0,
	}
	for leaf, exp := range want {
		topic := "daikin/status/dev1/climateControl/" + leaf
		got, ok := main.val(t, topic)
		if !ok {
			t.Errorf("missing local publish %q", topic)
			continue
		}
		if got != exp {
			t.Errorf("%s = %#v, want %#v", leaf, got, exp)
		}
		if msg, _ := main.get(topic); !msg.retain {
			t.Errorf("%s should be retained", leaf)
		}
	}
	// The module's own report of the serial link is the device's reachability.
	if got, ok := main.val(t, "daikin/status/dev1/online"); !ok || got != true {
		t.Errorf("online = %v (published %v), want true", got, ok)
	}
}

// TestFaikinLastWillMarksTheDeviceOffline pins the one thing an OS document
// may change: the firmware's `{"up":false}` will on state/<host> takes the
// device's online item to false, and leaves every value alone.
func TestFaikinLastWillMarksTheDeviceOffline(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	c.climateEmbedded["dev1"] = "climateControl"
	st, err := faikin.ParseState("Klima SZ", []byte(realFaikinState))
	if err != nil {
		t.Fatal(err)
	}
	c.publishLocalState(context.Background(), "dev1", st)
	before := main.count()

	will, err := faikin.ParseState("Klima SZ", []byte(`{"up":false}`))
	if err != nil {
		t.Fatal(err)
	}
	c.publishLocalState(context.Background(), "dev1", will)
	if got, _ := main.val(t, "daikin/status/dev1/online"); got != false {
		t.Errorf("online after the module's will = %v, want false", got)
	}
	if got, _ := main.val(t, "daikin/status/dev1/climateControl/power"); got != true {
		t.Errorf("the will reset a value: power = %v", got)
	}
	if main.count() != before {
		t.Errorf("the will published %d new topics, want only the online item rewritten", main.count()-before)
	}
}

func TestPublishLocalStateSkipsWithoutEmbeddedID(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	// No climateEmbedded entry → cannot route; nothing published.
	st, _ := faikin.ParseState("Klima SZ", []byte(realFaikinState))
	c.publishLocalState(context.Background(), "dev1", st)
	if main.count() != 0 {
		t.Errorf("expected no publishes without embeddedID, got %d", main.count())
	}
}

func TestSubscribeLocalRoutesStateMessages(t *testing.T) {
	faikinMQTT := newStubMQTT()
	main := newStubMQTT()
	c := localReadCoordinator(t, faikinMQTT, main)
	c.climateEmbedded["dev1"] = "climateControl"

	c.subscribeLocal(context.Background())
	// The Faikin broker subscription must target the host's state topic.
	if faikinMQTT.filter != "state/Klima SZ" {
		t.Fatalf("subscribed filter = %q, want state/Klima SZ", faikinMQTT.filter)
	}
	// Simulate an inbound Faikin state message → the (non-blocking) callback
	// queues it for the drain goroutine, which republishes it.
	faikinMQTT.handler(&mqtt.Message{Topic: "state/Klima SZ", Payload: []byte(realFaikinState), Retain: false})
	select {
	case m := <-c.localStates:
		c.publishLocalState(context.Background(), m.deviceID, m.st)
	default:
		t.Fatal("inbound Faikin state was not queued for the drain goroutine")
	}
	if _, ok := main.get("daikin/status/dev1/climateControl/hvac_mode"); !ok {
		t.Error("inbound Faikin state was not republished to the main broker")
	}
}

func TestLocalOnlyPoints(t *testing.T) {
	const cy = `
- match: {managementPointType: climateControl, characteristic: econoMode}
  topic: econo_mode
  platform: switch
  settable: true
  scope: outdoor
- match: {managementPointType: climateControl, characteristic: streamerMode}
  topic: streamer
  platform: switch
  settable: true
- match: {managementPointType: climateControl, characteristic: outdoorSilentMode}
  topic: outdoor_silent
  platform: switch
  settable: true
  scope: outdoor
- match: {managementPointType: climateControl, characteristic: demandControl}
  topic: demand_control
  platform: number
  settable: true
  scope: outdoor
`
	cat, err := catalog.Load(strings.NewReader(cy))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		MQTTTopic: "daikin", Language: "de", LocalMode: true,
		LocalFaikinPrefix: "Faikout", LocalDeviceMap: map[string]string{"dev1": "Klima SZ"},
	}
	c := New(Deps{
		Cfg: cfg, Client: &stubCloud{}, MQTT: newStubMQTT(), FaikinMQTT: newStubMQTT(),
		Catalog: cat, Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	})
	c.climateEmbedded["dev1"] = "climateControl"

	devs := []model.Device{{ID: "dev1"}}
	pts := c.localOnlyPoints(devs, nil)

	got := map[string]process.Point{}
	for _, p := range pts {
		got[p.Topic] = p
	}
	for _, want := range []string{"econo_mode", "streamer", "outdoor_silent", "demand_control"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing synthesized point %q", want)
		}
	}
	// demand_control (number) gets HA bounds.
	if d := got["demand_control"]; d.Min == nil || d.Max == nil || *d.Min != 30 || *d.Max != 100 {
		t.Errorf("demand_control bounds = %v..%v, want 30..100", deref(d.Min, -1), deref(d.Max, -1))
	}
	// Unmapped device → nothing.
	if n := len(c.localOnlyPoints([]model.Device{{ID: "other"}}, nil)); n != 0 {
		t.Errorf("unmapped device synthesized %d points, want 0", n)
	}
	// A topic already resolved from the cloud is skipped.
	resolved := []process.Point{{DeviceID: "dev1", Topic: "econo_mode"}}
	for _, p := range c.localOnlyPoints(devs, resolved) {
		if p.Topic == "econo_mode" {
			t.Error("econo_mode should be skipped when already cloud-resolved")
		}
	}
}

func TestPublishLocalStateSkipsOSHeartbeat(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	c.climateEmbedded["dev1"] = "climateControl"
	// An OS heartbeat (HasAC=false) must not publish anything (else every AC
	// entity would be reset to its zero value).
	c.publishLocalState(context.Background(), "dev1", &faikin.State{Host: "Klima SZ", HasAC: false})
	if main.count() != 0 {
		t.Errorf("OS heartbeat published %d topics, want 0", main.count())
	}
}

func TestFlushLocalStatesAfterEmbeddedID(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	st, _ := faikin.ParseState("Klima SZ", []byte(realFaikinState))

	// Before the embeddedID is known, the state is cached but not published
	// (mirrors the retained Faikin state arriving at subscribe, pre-poll).
	c.publishLocalState(context.Background(), "dev1", st)
	if main.count() != 0 {
		t.Fatalf("expected no publish before embeddedID, got %d", main.count())
	}

	// After the cloud poll populates the embeddedID, the flush publishes it.
	c.climateEmbedded["dev1"] = "climateControl"
	c.flushLocalStates(context.Background())
	if _, ok := main.get("daikin/status/dev1/climateControl/room_temperature"); !ok {
		t.Error("flush did not publish the cached Faikin state once embeddedID was known")
	}
}

func TestPublishOutdoorSharedAggregates(t *testing.T) {
	main := newStubMQTT()
	cfg := &config.Config{
		MQTTTopic: "daikin", Language: "de", LocalMode: true, LocalFaikinPrefix: "Faikout",
		LocalDeviceMap: map[string]string{"a": "Klima A", "b": "Klima B"},
	}
	c := New(Deps{
		Cfg: cfg, Client: &stubCloud{}, MQTT: main, FaikinMQTT: newStubMQTT(),
		Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	})
	// Same outdoor unit; a is idle (quiet/econo off), b (running) reports them
	// on. econo only counts from running units (standby never reports it).
	c.outdoorSerial = map[string]string{"a": "OD1", "b": "OD1"}
	c.climateEmbedded = map[string]string{"a": "climateControl", "b": "climateControl"}
	c.lastLocal = map[string]*faikin.State{
		"a": {HasAC: true, Quiet: false, Econo: false, Demand: 100},
		"b": {HasAC: true, Power: true, Quiet: true, Econo: true, Demand: 80},
	}

	c.publishOutdoorShared(context.Background(), "a")

	// The aggregate (any-on / most-restrictive) is published to BOTH members,
	// so the single HA entity reflects it whichever member it reads.
	for _, dev := range []string{"a", "b"} {
		if got, _ := main.val(t, "daikin/status/"+dev+"/climateControl/outdoor_silent"); got != true {
			t.Errorf("%s outdoor_silent = %v, want true (OR across group)", dev, got)
		}
		if got, _ := main.val(t, "daikin/status/"+dev+"/climateControl/econo_mode"); got != true {
			t.Errorf("%s econo_mode = %v, want true (OR across group)", dev, got)
		}
		if got, _ := main.val(t, "daikin/status/"+dev+"/climateControl/demand_control"); got != 80.0 {
			t.Errorf("%s demand_control = %v, want 80 (min across group)", dev, got)
		}
	}
}

func TestOutdoorHold(t *testing.T) {
	c := newCoordinator(t, &stubCloud{}, newStubMQTT())
	c.outdoorSerial = map[string]string{"dev1": "OD1"}

	// Write ON: the value is held even though the aggregate is still "off"
	// (the active indoor unit has not reported the change yet) → no snap-back.
	c.holdOutdoor("dev1", "outdoor_silent", "on")
	if got := c.heldOutdoorValue("OD1", "outdoor_silent", "off"); got != "on" {
		t.Errorf("held = %q, want on (held while unconfirmed)", got)
	}
	// A status that matches the held value confirms and clears the hold.
	if got := c.heldOutdoorValue("OD1", "outdoor_silent", "on"); got != "on" {
		t.Errorf("confirm = %q, want on", got)
	}
	// Hold cleared → the raw aggregate passes through again.
	if got := c.heldOutdoorValue("OD1", "outdoor_silent", "off"); got != "off" {
		t.Errorf("after confirm raw should pass through, got %q", got)
	}
	// No pending → raw is returned unchanged.
	if got := c.heldOutdoorValue("OD2", "demand_control", "80"); got != "80" {
		t.Errorf("no pending should return raw, got %q", got)
	}
}

// newLocalPairCoordinator builds a local-mode coordinator with two mapped
// devices a/b on the same outdoor unit OD1 (the multi-split test fixture).
func newLocalPairCoordinator(t *testing.T, main *stubMQTT) *Coordinator {
	t.Helper()
	cfg := &config.Config{
		MQTTTopic: "daikin", Language: "de", LocalMode: true,
		LocalDeviceMap: map[string]string{"a": "Klima A", "b": "Klima B"},
	}
	c := New(Deps{
		Cfg: cfg, Client: &stubCloud{}, MQTT: main, FaikinMQTT: newStubMQTT(),
		Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	})
	c.outdoorSerial = map[string]string{"a": "OD1", "b": "OD1"}
	c.climateEmbedded = map[string]string{"a": "climateControl", "b": "climateControl"}
	return c
}

// A standby FTXA accepts an econo command but never confirms it on the serial
// bus (its G7 status keeps reading econo off; Faikin reports failed-set and
// publishes econo:false — verified live). The group latch keeps the written
// value in effect while no unit runs, so the HA switch no longer snaps back to
// off once the 2-minute outdoor hold expires.
func TestEconoLatchHoldsWriteWhileGroupOff(t *testing.T) {
	main := newStubMQTT()
	c := newLocalPairCoordinator(t, main)
	// Whole group in standby: econo reads false even though the units took it.
	c.lastLocal = map[string]*faikin.State{
		"a": {HasAC: true, Econo: false, Demand: 100},
		"b": {HasAC: true, Econo: false, Demand: 100},
	}

	// The econo write records the latch (setCharacteristic → noteWrite).
	c.noteWrite("a", "climateControl", "econoMode", "on")

	// No hold is pending here — this is the state after outdoorHoldDuration
	// expired. The standby aggregate must not revert the switch: the latched
	// written value is what's actually in effect (the Daikin app shows eco on).
	c.publishOutdoorShared(context.Background(), "a")
	for _, dev := range []string{"a", "b"} {
		if got, _ := main.val(t, "daikin/status/"+dev+"/climateControl/econo_mode"); got != true {
			t.Errorf("%s econo_mode = %v, want true (latched while group off)", dev, got)
		}
	}
}

// A running unit's econo report is the truth: it refreshes the latch in both
// directions and survives the group turning off afterwards.
func TestEconoLatchFollowsRunningUnit(t *testing.T) {
	c := newLocalPairCoordinator(t, newStubMQTT())

	// A unit running with econo on refreshes the latch...
	c.lastLocal = map[string]*faikin.State{
		"a": {HasAC: true, Power: true, Econo: true},
		"b": {HasAC: true},
	}
	if agg := c.localOutdoorAgg("a"); !agg.econo {
		t.Fatalf("running unit reports econo on, agg = off")
	}
	// ...so when the whole group goes to standby (reads econo:false), the
	// setting is still known to be on.
	c.lastLocal["a"] = &faikin.State{HasAC: true}
	if agg := c.localOutdoorAgg("a"); !agg.econo {
		t.Errorf("group off after running with econo on: agg = off, want latched on")
	}

	// The reverse: a running unit reporting econo off (e.g. cleared via IR
	// remote) overrides a stale latch and re-latches off.
	c.econoLatch["OD1"] = true
	c.lastLocal["a"] = &faikin.State{HasAC: true, Power: true, Econo: false}
	if agg := c.localOutdoorAgg("a"); agg.econo {
		t.Fatalf("running unit reports econo off, agg = on (stale latch won)")
	}
	c.lastLocal["a"] = &faikin.State{HasAC: true}
	if agg := c.localOutdoorAgg("a"); agg.econo {
		t.Errorf("group off after running with econo off: agg = on, want latched off")
	}
}

func TestOutdoorTelemetryAggregate(t *testing.T) {
	main := newStubMQTT()
	cfg := &config.Config{
		MQTTTopic: "daikin", Language: "de", LocalMode: true, LocalFaikinPrefix: "Faikout",
		LocalDeviceMap: map[string]string{"a": "Klima A", "b": "Klima B"},
	}
	c := New(Deps{
		Cfg: cfg, Client: &stubCloud{}, MQTT: main, FaikinMQTT: newStubMQTT(),
		Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	})
	c.outdoorSerial = map[string]string{"a": "OD1", "b": "OD1"}
	c.climateEmbedded = map[string]string{"a": "climateControl", "b": "climateControl"}
	// Both units are active and report their OWN per-unit power/energy; the
	// compressor frequency is the shared outdoor value (identical). Feed them
	// through publishLocalState so the held energy totals populate naturally.
	c.publishLocalState(context.Background(), "a",
		&faikin.State{HasAC: true, Power: true, Demand: 100, Consumption: 80, Comp: 22, Energy: 778300, EnergyHeat: 71000, EnergyCool: 118700})
	c.publishLocalState(context.Background(), "b",
		&faikin.State{HasAC: true, Power: true, Demand: 100, Consumption: 90, Comp: 22, Energy: 785500, EnergyHeat: 164000, EnergyCool: 197200})

	// Per indoor unit: each shows its OWN energy/power.
	perUnit := map[string]map[string]any{
		"a": {"energy_total": 778.3, "power_consumption": 80.0},
		"b": {"energy_total": 785.5, "power_consumption": 90.0},
	}
	for dev, want := range perUnit {
		for suffix, exp := range want {
			if got, ok := main.val(t, "daikin/status/"+dev+"/climateControl/"+suffix); !ok || got != exp {
				t.Errorf("per-unit %s %s = %v (ok=%v), want %v", dev, suffix, got, ok, exp)
			}
		}
	}
	// At the outdoor unit: power/energy SUMMED (system total), compressor shared.
	// Published identically to every member (discovery dedups to one entity).
	outdoor := map[string]any{
		"outdoor_power":                170.0,  // 80 + 90
		"compressor_frequency":         22.0,   // shared
		"outdoor_energy_total":         1563.8, // 778.300 + 785.500
		"outdoor_heating_energy_total": 235.0,  // 71.000 + 164.000
		"outdoor_cooling_energy_total": 315.9,  // 118.700 + 197.200
	}
	for _, dev := range []string{"a", "b"} {
		for suffix, exp := range outdoor {
			if got, ok := main.val(t, "daikin/status/"+dev+"/climateControl/"+suffix); !ok || got != exp {
				t.Errorf("outdoor %s %s = %v (ok=%v), want %v", dev, suffix, got, ok, exp)
			}
		}
	}
}

// TestOutdoorTemperatureBelowZero holds that frost is reported as frost, also
// when a unit of the group does not report the outdoor temperature, and that
// nothing is published while none does.
func TestOutdoorTemperatureBelowZero(t *testing.T) {
	const topic = "daikin/status/a/climateControl/outdoor_temperature"
	for _, tc := range []struct {
		name, a, b string
		want       any
	}{
		{"both report", `{"power":true,"outside":-7.00}`, `{"power":true,"outside":-7.00}`, -7.0},
		{"one reports", `{"power":true,"outside":-7.00}`, `{"power":true}`, -7.0},
		{"zero", `{"power":true,"outside":0.00}`, `{"power":true}`, 0.0},
		{"none reports", `{"power":true}`, `{"power":true}`, nil},
	} {
		main := newStubMQTT()
		cfg := &config.Config{
			MQTTTopic: "daikin", LocalMode: true,
			LocalDeviceMap: map[string]string{"a": "Klima A", "b": "Klima B"},
		}
		c := New(Deps{
			Cfg: cfg, Client: &stubCloud{}, MQTT: main, FaikinMQTT: newStubMQTT(),
			Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
		})
		c.outdoorSerial = map[string]string{"a": "OD1", "b": "OD1"}
		c.climateEmbedded = map[string]string{"a": "climateControl", "b": "climateControl"}
		for dev, doc := range map[string]string{"a": tc.a, "b": tc.b} {
			st, err := faikin.ParseState("Klima", []byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			c.publishLocalState(context.Background(), dev, st)
		}
		if got, ok := main.val(t, topic); got != tc.want || ok != (tc.want != nil) {
			t.Errorf("%s: outdoor_temperature = %v (published %v), want %v", tc.name, got, ok, tc.want)
		}
	}
}

// TestLocalModeWordsReachTheModeItem holds that automatic and fan-only
// operation reach the operating mode under the cloud's codes.
func TestLocalModeWordsReachTheModeItem(t *testing.T) {
	for word, want := range map[string]struct{ mode, hvac string }{
		"heat_cool": {"auto", "heat_cool"},
		"fan_only":  {"fanOnly", "fan_only"},
	} {
		main := newStubMQTT()
		c := localCoordinator(&stubCloud{}, main, newStubMQTT())
		c.climateEmbedded["dev1"] = "climateControl"
		c.publishLocalState(context.Background(), "dev1", &faikin.State{HasAC: true, Power: true, Mode: word})
		const base = "daikin/status/dev1/climateControl/"
		if got, _ := main.val(t, base+"operation_mode"); got != want.mode {
			t.Errorf("%s: operation_mode = %v, want %s", word, got, want.mode)
		}
		if got, _ := main.val(t, base+"hvac_mode"); got != want.hvac {
			t.Errorf("%s: hvac_mode = %v, want %s", word, got, want.hvac)
		}
		if got, _ := c.cachedMode("dev1", "climateControl"); got != want.mode {
			t.Errorf("%s: mode for the next write = %q, want %s", word, got, want.mode)
		}
	}
}

func TestOutdoorEnergyNotResetToZero(t *testing.T) {
	main := newStubMQTT()
	c := newCoordinator(t, &stubCloud{}, main)
	c.outdoorSerial = map[string]string{"dev1": "OD1"}
	c.climateEmbedded = map[string]string{"dev1": "climateControl"}
	// No member reports energy (all idle) → energy totals must NOT be published
	// (publishing 0 would reset the total_increasing counter in HA).
	c.lastLocal = map[string]*faikin.State{"dev1": {HasAC: true, Demand: 100}}

	c.publishOutdoorShared(context.Background(), "dev1")

	for _, suffix := range []string{"outdoor_energy_total", "outdoor_heating_energy_total", "outdoor_cooling_energy_total"} {
		if _, ok := main.get("daikin/status/dev1/climateControl/" + suffix); ok {
			t.Errorf("%s should not be published when aggregate is 0", suffix)
		}
	}
	// System power (0 W is a valid reading) is still published.
	if got, ok := main.val(t, "daikin/status/dev1/climateControl/outdoor_power"); !ok || got != 0.0 {
		t.Errorf("outdoor_power = %v (ok=%v), want 0", got, ok)
	}
}

func TestOutdoorEnergyHoldAcrossIdle(t *testing.T) {
	main := newStubMQTT()
	cfg := &config.Config{
		MQTTTopic: "daikin", Language: "de", LocalMode: true, LocalFaikinPrefix: "Faikout",
		LocalDeviceMap: map[string]string{"a": "Klima A", "b": "Klima B"},
	}
	c := New(Deps{
		Cfg: cfg, Client: &stubCloud{}, MQTT: main, FaikinMQTT: newStubMQTT(),
		Catalog: loadTestCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	})
	c.outdoorSerial = map[string]string{"a": "OD1", "b": "OD1"}
	c.climateEmbedded = map[string]string{"a": "climateControl", "b": "climateControl"}

	// Both report energy → summed system total at the outdoor unit.
	c.publishLocalState(context.Background(), "a",
		&faikin.State{HasAC: true, Power: true, Demand: 100, Energy: 100000})
	c.publishLocalState(context.Background(), "b",
		&faikin.State{HasAC: true, Power: true, Demand: 100, Energy: 50000})
	if got, _ := main.val(t, "daikin/status/a/climateControl/outdoor_energy_total"); got != 150.0 {
		t.Fatalf("outdoor_energy_total = %v, want 150 (100+50)", got)
	}

	// b goes idle and stops reporting energy (0). The held 50 kWh must persist,
	// so the total stays 150 — not drop to 100.
	c.publishLocalState(context.Background(), "b",
		&faikin.State{HasAC: true, Power: false, Demand: 100, Energy: 0})
	if got, _ := main.val(t, "daikin/status/a/climateControl/outdoor_energy_total"); got != 150.0 {
		t.Errorf("outdoor_energy_total after b idle = %v, want 150 (held, no reset)", got)
	}
}

func TestAggregateEnergySharedVsPerUnit(t *testing.T) {
	cases := []struct {
		name string
		vals []int64
		want int64
	}{
		{"per-unit differ → sum", []int64{778300, 788600, 785500}, 2352400},
		{"shared identical → as-is", []int64{500000, 500000, 500000}, 500000},
		{"one reporter, rest idle → that value", []int64{0, 600000, 0}, 600000},
		{"none reporting → 0", []int64{0, 0, 0}, 0},
		{"two differ, one idle → sum of reporters", []int64{100000, 0, 50000}, 150000},
	}
	for _, tc := range cases {
		if got := aggregateEnergy(tc.vals); got != tc.want {
			t.Errorf("%s: aggregateEnergy(%v) = %d, want %d", tc.name, tc.vals, got, tc.want)
		}
	}
}

func TestApplyFaikinConfigURLs(t *testing.T) {
	c := localReadCoordinator(t, newStubMQTT(), newStubMQTT()) // dev1 -> Klima SZ
	c.lastLocal["dev1"] = &faikin.State{HasAC: true, IPv4: "192.0.2.35", IPv6: "2001:db8::35"}

	infos := map[string]hass.DeviceInfo{
		"dev1":  {Name: "Schlafzimmer"}, // locally mapped → Faikin URL
		"other": {Name: "Cloud only"},   // not mapped → unchanged
	}
	c.applyFaikinConfigURLs(infos)

	if got := infos["dev1"].ConfigurationURL; got != "http://192.0.2.35/" {
		t.Errorf("dev1 config URL = %q, want http://192.0.2.35/ (Faikin, IPv4 preferred)", got)
	}
	if got := infos["other"].ConfigurationURL; got != "" {
		t.Errorf("unmapped device config URL = %q, want empty (keeps cloud default)", got)
	}
}

func TestLocalPresetMirrorsPowerful(t *testing.T) {
	main := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), main)
	c.climateEmbedded["dev1"] = "climateControl"

	// Powerful on → climate preset must read "boost" (so it stays toggleable).
	c.publishLocalState(context.Background(), "dev1", &faikin.State{HasAC: true, Power: true, Powerful: true})
	// The token, in every language — Home Assistant shows the label.
	if got, _ := main.val(t, "daikin/status/dev1/climateControl/preset_mode"); got != "boost" {
		t.Errorf("preset with powerful on = %v, want boost", got)
	}
	if got, _ := main.val(t, "daikin/status/dev1/climateControl/powerful_mode"); got != true {
		t.Errorf("powerful switch = %v, want true", got)
	}

	// Powerful off → preset "none".
	c.publishLocalState(context.Background(), "dev1", &faikin.State{HasAC: true, Power: true, Powerful: false})
	if got, _ := main.val(t, "daikin/status/dev1/climateControl/preset_mode"); got != "none" {
		t.Errorf("preset with powerful off = %v, want none", got)
	}
}

func TestDataSource(t *testing.T) {
	c := localReadCoordinator(t, newStubMQTT(), newStubMQTT()) // dev1 -> Klima SZ (local)
	cases := []struct {
		dev, topic, want string
	}{
		{"dev1", "room_temperature", "local"},   // in localTopics
		{"dev1", "energy_total", "local"},       // in localOnlyTopics
		{"dev1", hass.HVACModeTopic, "local"},   // synthetic climate topic
		{"dev1", hass.PresetModeTopic, "local"}, // preset mirrors local powerful
		{"dev1", "error_code", "cloud"},         // cloud-only diagnostic
		{"dev1", "gateway_ip_address", "cloud"}, // cloud-only
		{"other", "room_temperature", "cloud"},  // device not mapped to Faikin
	}
	for _, tc := range cases {
		if got := c.dataSource(tc.dev, "climateControl", tc.topic); got != tc.want {
			t.Errorf("dataSource(%q, %q) = %q, want %q", tc.dev, tc.topic, got, tc.want)
		}
	}
}

// TestTheArmedSweepClearsOnlyItsOwnOrphans drives the real armed sweep over the
// four classes a shared discovery tree actually carries.
//
// The window, the ownership predicate and the retraction are one path.
func TestTheArmedSweepClearsOnlyItsOwnOrphans(t *testing.T) {
	br := newRetainedBroker()
	c, _ := sweepCoordinator(t, br)
	// What this instance polls. Without it nothing is claimed and nothing is
	// cleared — see TestIsOwnConfigClaimsNothingBeforeTheFirstPoll.
	c.deps.HASS.ClaimDevices([]string{"dev1"})

	const (
		currentTopic = "homeassistant/sensor/daikin_dev1_room_temperature/config"
		orphanTopic  = "homeassistant/sensor/daikin_dev1_old_sensor/config"
		foreignTopic = "homeassistant/sensor/zigbee2mqtt_x/config"
		siblingTopic = "homeassistant/sensor/daikin_dev2_room_temperature/config"
	)
	br.retain(currentTopic,
		`{"unique_id":"daikin_dev1_room_temperature","state_topic":"daikin/dev1/climateControl/room_temperature/state"}`)
	br.retain(orphanTopic,
		`{"unique_id":"daikin_dev1_old_sensor","state_topic":"daikin/dev1/climateControl/old_sensor/state"}`)
	br.retain(foreignTopic, `{"unique_id":"zigbee2mqtt_x","state_topic":"zigbee2mqtt/x"}`)
	// A second go-daikin2mqtt instance's config: same namespace, same MQTT
	// root, same topic form, a device this instance does not poll.
	br.retain(siblingTopic,
		`{"unique_id":"daikin_dev2_room_temperature","state_topic":"daikin/dev2/climateControl/room_temperature/state"}`)

	// The still-current config is claimed on the runtime rather than handed in
	// as a published document, because that is what it is: a per-entity topic
	// this process wrote. The claim set the sweep subtracts is `published` plus
	// publisher.Runtime.Declared(), and this exercises the second half.
	if _, err := c.ha().Publish(context.Background(), currentTopic,
		[]byte(`{"unique_id":"daikin_dev1_room_temperature","state_topic":"daikin/dev1/climateControl/room_temperature/state"}`)); err != nil {
		t.Fatalf("seed the claim: %v", err)
	}

	runArmedSweep(t, c, aClaimedDocument())

	if got, _ := br.retained(orphanTopic); got != "" {
		t.Errorf("the orphan was not cleared: %q", got)
	}
	for _, topic := range []string{currentTopic, foreignTopic, siblingTopic} {
		if got, ok := br.retained(topic); !ok || got == "" {
			t.Errorf("%s was cleared and must never be", topic)
		}
	}
}
