// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
	"github.com/SukramJ/go-daikin2mqtt/internal/schedule"
)

const (
	heatPumpID = "00000000-0000-4000-8000-00000000a004"
	boilerID   = "00000000-0000-4000-8000-00000000a005"
)

// tankFixture reads the snapshot of a device whose room heating is point "1"
// and whose hot water tank is point "2", both with an operationMode.
func tankFixture(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("../process/testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// tankCoordinator is a coordinator on the shipped catalogue. A non-nil module
// broker maps the device to a Faikin module.
func tankCoordinator(t *testing.T, cloud *stubCloud, deviceID string, module *stubMQTT) (*Coordinator, *stubMQTT) {
	t.Helper()
	main := newStubMQTT()
	deps := Deps{
		Cfg: testConfig(), Client: cloud, MQTT: main,
		Catalog: loadRealCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
	}
	if module != nil {
		deps.Cfg.LocalMode = true
		deps.Cfg.LocalDeviceMap = map[string]string{deviceID: "Heizung"}
		deps.FaikinMQTT = module
	}
	return New(deps), main
}

// TestAScheduleDrivesTheRoomPointNotTheTank holds that a schedule of a device
// with a hot water tank switches the room heating.
func TestAScheduleDrivesTheRoomPointNotTheTank(t *testing.T) {
	t.Parallel()
	for name, id := range map[string]string{"heatpump-tank": heatPumpID, "boiler-basement": boilerID} {
		cloud := &stubCloud{devices: tankFixture(t, name)}
		c, _ := tankCoordinator(t, cloud, id, nil)
		c.pollOnce(context.Background())
		err := c.ApplySchedule(context.Background(), schedule.Target{DeviceID: id}, schedule.Action{
			Power: schedule.PowerOn, HVACMode: schedule.ModeHeat, Setpoint: new(21.0),
		})
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if req := drainOne(t, c); req.embeddedID != "1" {
				t.Errorf("%s: schedule writes %s to point %q, want the room point \"1\"", name, req.topic, req.embeddedID)
			}
		}
	}
}

// TestTheTankDoesNotAnswerForThePowerOfTheUnit holds that neither a poll nor a
// write of the tank changes what the mode sync believes about the unit.
func TestTheTankDoesNotAnswerForThePowerOfTheUnit(t *testing.T) {
	t.Parallel()
	var devices []map[string]any
	if err := json.Unmarshal(tankFixture(t, "heatpump-tank"), &devices); err != nil {
		t.Fatal(err)
	}
	for _, mp := range devices[0]["managementPoints"].([]any) {
		if p := mp.(map[string]any); p["managementPointType"] == "domesticHotWaterTank" {
			p["onOffMode"].(map[string]any)["value"] = "off"
		}
	}
	raw, err := json.Marshal(devices)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := tankCoordinator(t, &stubCloud{devices: raw}, heatPumpID, nil)
	c.pollOnce(context.Background())
	if on, known := c.powerState(heatPumpID); !known || !on {
		t.Errorf("after a poll: unit on = %v (known %v), want on: only the tank is off", on, known)
	}
	c.handleWrite(context.Background(), writeReq{deviceID: heatPumpID, embeddedID: "2", topic: "dhw_power", payload: "false"})
	if on, _ := c.powerState(heatPumpID); !on {
		t.Error("switching the tank off marked the unit as off")
	}
}

// TestAFaikinModuleServesOnlyTheRoomPoint holds that in local mode the module's
// values land on the room point and a write to the tank goes to the cloud.
func TestAFaikinModuleServesOnlyTheRoomPoint(t *testing.T) {
	t.Parallel()
	cloud := &stubCloud{devices: tankFixture(t, "heatpump-tank")}
	module := newStubMQTT()
	c, main := tankCoordinator(t, cloud, heatPumpID, module)
	c.pollOnce(context.Background())
	c.publishLocalState(context.Background(), heatPumpID,
		&faikin.State{HasAC: true, Online: true, Power: true, Mode: "heat", Temp: 20.5, Demand: 100})
	base := "daikin/status/" + heatPumpID
	if v, ok := main.val(t, base+"/1/room_temperature"); !ok || v != 20.5 {
		t.Errorf("room temperature on the room point = %v (present %v), want 20.5", v, ok)
	}
	if _, ok := main.get(base + "/2/room_temperature"); ok {
		t.Error("the module's room temperature was published on the tank")
	}
	c.handleWrite(context.Background(), writeReq{deviceID: heatPumpID, embeddedID: "2", topic: "dhw_power", payload: "false"})
	if msg, ok := module.get("command/Heizung/power"); ok {
		t.Errorf("switching the tank off sent power=%s to the module, which switches the whole unit", msg.payload)
	}
	if cloud.patchCount() != 1 {
		t.Fatalf("cloud writes = %d, want the tank's one", cloud.patchCount())
	}
	if p := cloud.lastPatch(t); p.embeddedID != "2" || p.characteristic != "onOffMode" || p.value != "off" {
		t.Errorf("cloud write = %+v, want the tank's onOffMode off", p)
	}
}

// TestADeviceWithOnlyATankKeepsItsPoint holds that a device without a
// climateControl point still has one its own controls hang on.
func TestADeviceWithOnlyATankKeepsItsPoint(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`[{"id":"dev1","managementPoints":[
		{"embeddedId":"2","managementPointType":"domesticHotWaterTank",
		 "onOffMode":{"value":"on"},"operationMode":{"value":"heating"}}]}]`)
	c, _ := tankCoordinator(t, &stubCloud{devices: raw}, "dev1", nil)
	c.pollOnce(context.Background())
	if emb, ok := c.climateEmbeddedID("dev1"); !ok || emb != "2" {
		t.Errorf("point = %q (known %v), want \"2\"", emb, ok)
	}
}

// TestTheSweepClearsWhatStoodOnTheTank holds that the items earlier releases
// left on the tank go, the scheduler's and a Faikin module's included, and that
// the tank's own items and the room point's stay.
func TestTheSweepClearsWhatStoodOnTheTank(t *testing.T) {
	t.Parallel()
	const base = "daikin/status/" + heatPumpID
	for _, local := range []bool{false, true} {
		br := newRetainedBroker()
		gone := []string{
			base + "/2/climate/attributes", base + "/2/refresh/attributes",
			base + "/2/schedule_state", base + "/2/schedule_state/attributes",
			base + "/2/schedule_next_change",
			base + "/2/outdoor_schedule_state", base + "/2/outdoor_schedule_next_change",
		}
		if local {
			gone = append(gone, base+"/2/fan_mode", base+"/2/compressor_frequency")
		}
		for _, topic := range gone {
			br.retain(topic, `{"val":"x","ts":1,"lc":1}`)
		}
		kept := []string{base + "/1/schedule_next_change", "daikin/status/other/2/schedule_state"}
		for _, topic := range kept {
			br.retain(topic, `{"val":"x","ts":1,"lc":1}`)
		}
		deps := Deps{
			Cfg: testConfig(), Client: &stubCloud{devices: tankFixture(t, "heatpump-tank")}, MQTT: br,
			Catalog: loadRealCatalog(t), Logger: slog.New(slog.DiscardHandler), Clock: fixedClock(),
		}
		if local {
			deps.Cfg.LocalMode = true
			deps.Cfg.LocalDeviceMap = map[string]string{heatPumpID: "Heizung"}
			deps.FaikinMQTT = newStubMQTT()
		}
		c := New(deps)
		c.collectWindow = 20 * time.Millisecond
		c.AttachScheduler(&stubScheduler{doc: &schedule.Document{Schedules: []schedule.Schedule{{
			ID: "werktag", Name: "Werktag", Targets: []schedule.Target{{DeviceID: heatPumpID}},
		}}}})
		c.pollOnce(context.Background())
		c.maybeSweepLegacy(context.Background())
		for _, topic := range gone {
			if v, _ := br.retained(topic); v != "" {
				t.Errorf("local=%v: %s = %q, want it cleared", local, topic, v)
			}
		}
		for _, topic := range append(kept, base+"/2/dhw_power") {
			if v, _ := br.retained(topic); v == "" {
				t.Errorf("local=%v: %s was cleared", local, topic)
			}
		}
	}
}
