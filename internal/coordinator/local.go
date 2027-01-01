// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"sukramj.dev/go-mqtt"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
	"github.com/SukramJ/go-daikin2mqtt/internal/process"
)

// localOnlyTopics are catalog topics the local Faikin interface provides but
// that the ONECTA cloud does not expose for some units (econo/streamer/outdoor
// silent/demand on the FTXA range, read off the serial bus locally). In local
// mode the daemon synthesizes discovery points for them so the entities appear
// in Home Assistant even though the cloud poll cannot resolve them.
var localOnlyTopics = []string{
	"econo_mode", "streamer", "outdoor_silent", "demand_control",
	// The module's own restart button (an action on the Faikin, not an AC
	// setting; see handleFaikinRestart).
	FaikinRestartTopic,
	// Telemetry the cloud does not expose, read straight off the Faikin state.
	// Per indoor unit (own value):
	"energy_total", "heating_energy_total", "cooling_energy_total", "power_consumption",
	"fan_speed", "refrigerant_temperature",
	// System total per outdoor unit (sum):
	"outdoor_energy_total", "outdoor_heating_energy_total", "outdoor_cooling_energy_total", "outdoor_power",
	// Shared outdoor values (identical per unit) → one per outdoor unit:
	"compressor_frequency",
}

// FaikinRestartTopic is the catalog topic of the per-unit button that restarts
// the unit's Faikin/Faikout module. Its catalog entry matches the synthetic
// faikinLocal characteristic, so the point exists only for a mapped device in
// local mode (localOnlyPoints). A press is forwarded to the firmware's own
// restart command and nothing else happens: no cloud PATCH, no cache update.
const FaikinRestartTopic = "faikin_restart"

// handleFaikinRestart presses the Faikin module's restart. The revk firmware
// handles `command/<host>/restart` itself (revk_command → revk_restart(3,
// "Restart command")) and ignores the payload, so the daemon publishes the same
// bytes Home Assistant sends to the firmware's own discovery button (PRESS).
// The module counts down on `state/<host>`, publishes a last document with
// up:false (still carrying the AC fields, so the online item keeps following
// its own `online` flag), is silent for about six seconds and comes back on its
// own; nothing needs restoring. A device not mapped to a Faikin host — or local
// mode off — has no module to restart, so the press is rejected rather than
// sent to the cloud.
func (c *Coordinator) handleFaikinRestart(ctx context.Context, req writeReq) {
	host, ok := c.localHost(req.deviceID)
	if !ok {
		c.rejectWrite("coordinator.write_not_local", req)
		return
	}
	topic := faikin.RestartTopic(host)
	if err := c.deps.FaikinMQTT.Publish(ctx, topic, []byte(faikin.RestartPayload), mqtt.QoS0, false); err != nil {
		c.rejectWriteErr("coordinator.faikin_restart_failed", req, err)
		return
	}
	c.deps.Logger.Info("coordinator.faikin_restart",
		slog.String("device", req.deviceID), slog.String("host", host), slog.String("topic", topic))
}

// faikinToDaikinMode is the inverse of [daikinToFaikinMode]: it maps a Faikin
// app mode back to the ONECTA operationMode code, so a local state update
// publishes the same token the cloud path does.
var faikinToDaikinMode = map[string]string{
	"cool":      "cooling",
	"heat":      "heating",
	"heat_cool": "auto",
	"auto":      "auto",
	"dry":       "dry",
	"fan_only":  "fanOnly",
	"fan":       "fanOnly",
}

// localTopics is the set of per-unit state topics the local Faikin path
// publishes. In local mode the cloud poll skips these for mapped devices to
// avoid redundant publishes (the synthetic hvac_mode is handled separately).
var localTopics = map[string]bool{
	"power":                true,
	"operation_mode":       true,
	"room_temperature":     true,
	"room_humidity":        true,
	"outdoor_temperature":  true,
	"temperature_setpoint": true,
	"powerful_mode":        true,
	"econo_mode":           true,
	"streamer":             true,
	"outdoor_silent":       true,
	"demand_control":       true,
}

// localActiveFor reports whether reads/writes for a device run through the
// local Faikin interface.
func (c *Coordinator) localActiveFor(deviceID string) bool {
	_, ok := c.localHost(deviceID)
	return ok
}

// localServes reports whether the Faikin module serves this management point: a
// module speaks for the indoor unit, so for the device's climateControl point
// and no other. A hot water tank of the same device stays with the cloud. While
// no poll has named the climateControl point, the module serves any.
func (c *Coordinator) localServes(deviceID, embeddedID string) bool {
	if !c.localActiveFor(deviceID) {
		return false
	}
	emb, ok := c.climateEmbeddedID(deviceID)
	return !ok || emb == embeddedID
}

// localOwnedTopic reports whether the local Faikin read path publishes this
// topic's state (so its data source is "local" for a locally-active device).
func localOwnedTopic(topic string) bool {
	if localTopics[topic] {
		return true
	}
	switch topic {
	case hass.HVACModeTopic, hass.FanModeTopic, hass.SwingModeTopic, hass.SwingHModeTopic, hass.PresetModeTopic:
		return true
	}
	return slices.Contains(localOnlyTopics, topic)
}

// dataSource reports where an entity's value comes from: the local Faikin
// interface for a locally-controlled, locally-owned topic, else the ONECTA cloud.
func (c *Coordinator) dataSource(deviceID, embeddedID, topic string) string {
	if c.localServes(deviceID, embeddedID) && localOwnedTopic(topic) {
		return "local"
	}
	return "cloud"
}

// applyFaikinConfigURLs points each locally-controlled device's HA configuration
// URL at its Faikin module web UI (from the module's reported IP), mirroring
// Faikin's own discovery. Cloud-only devices keep the default (ONECTA) link.
func (c *Coordinator) applyFaikinConfigURLs(infos map[string]hass.DeviceInfo) {
	if !c.deps.Cfg.LocalEnabled() {
		return
	}
	for id := range infos {
		if !c.localActiveFor(id) {
			continue
		}
		c.mu.Lock()
		st := c.lastLocal[id]
		c.mu.Unlock()
		if st == nil {
			continue
		}
		if u := st.WebURL(); u != "" {
			info := infos[id]
			info.ConfigurationURL = u
			infos[id] = info
		}
	}
}

// localOnlyPoints synthesizes discovery points for the local-only topics of
// every mapped device, skipping any the cloud already resolved (so cloud-backed
// units are unaffected). These points seed HA discovery only — their live state
// comes from the Faikin read path, and the cloud poll skips them via
// [localTopics]. resolved is the current cloud-resolved point set.
func (c *Coordinator) localOnlyPoints(devices []model.Device, resolved []process.Point) []process.Point {
	have := make(map[string]bool, len(resolved))
	for i := range resolved {
		have[resolved[i].DeviceID+"|"+resolved[i].Topic] = true
	}
	var out []process.Point
	for _, d := range devices {
		if _, ok := c.localHost(d.ID); !ok {
			continue
		}
		emb, ok := c.climateEmbeddedID(d.ID)
		if !ok {
			continue
		}
		for _, topic := range localOnlyTopics {
			if have[d.ID+"|"+topic] {
				continue
			}
			entry, ok := c.deps.Catalog.ByTopic(topic)
			if !ok {
				continue
			}
			p := process.Point{
				DeviceID:   d.ID,
				EmbeddedID: emb,
				MPType:     "climateControl",
				Topic:      topic,
				Entry:      *entry,
				Settable:   entry.Settable,
				Unit:       entry.Unit,
			}
			// demand_control is a number; give HA sensible bounds (a limit in
			// percent, in the firmware's own range and steps).
			if entry.Platform == "number" {
				mn, mx, st := 30.0, 100.0, 5.0
				p.Min, p.Max, p.Step = &mn, &mx, &st
			}
			out = append(out, p)
		}
	}
	return out
}

// subscribeLocal subscribes to the `state/<host>` topic of every mapped Faikin
// module and republishes each update to the daemon's per-unit state topics.
// No-op when local mode is off or no Faikin connection is configured, and for a
// topic that is subscribed: the client makes an acknowledged subscription again
// on every connection. [Coordinator.watchUpstream] calls it for the others.
func (c *Coordinator) subscribeLocal(ctx context.Context) {
	if c.deps.FaikinMQTT == nil || !c.deps.Cfg.LocalEnabled() || !c.faikinUp() {
		return
	}
	c.subMu.Lock()
	defer c.subMu.Unlock()
	for deviceID, host := range c.deps.Cfg.LocalDeviceMap {
		// `state/<host>` is the firmware's canonical state topic — the one its own
		// HA discovery points every entity at (app form: mode "cool", temp = room
		// temperature, target = setpoint). It is retained and published on change.
		// Non-AC (OS heartbeat) messages lacking `power` are ignored downstream.
		topic := faikin.StateTopic(host)
		if c.localSubs[topic] || !c.subscribeFaikin(ctx, deviceID, host, topic, faikin.ParseState) {
			continue
		}
		c.localSubs[topic] = true
		c.deps.Logger.Info("coordinator.local_subscribed",
			slog.String("device", deviceID), slog.String("host", host))
	}
}

// subscribeFaikin subscribes to one Faikin topic, parsing each message with the
// given parser and handing the state to the drain goroutine. The callback runs
// on the MQTT read loop, so it must not block: the (blocking) republish work —
// bulk MQTT publishes and possibly cloud writes — happens in drainLocalStates.
func (c *Coordinator) subscribeFaikin(ctx context.Context, deviceID, host, topic string,
	parse func(host string, payload []byte) (*faikin.State, error),
) bool {
	_, err := c.deps.FaikinMQTT.Subscribe(ctx, topic, mqtt.QoS0, func(msg *mqtt.Message) {
		st, err := parse(host, msg.Payload)
		if err != nil {
			c.deps.Logger.Warn("coordinator.local_parse_failed",
				slog.String("topic", topic), slog.String("device", deviceID), slog.String("err", err.Error()))
			return
		}
		select {
		case c.localStates <- localStateMsg{deviceID: deviceID, st: st}:
		default:
			c.deps.Logger.Warn("coordinator.local_state_queue_full", slog.String("topic", topic))
		}
	})
	if err != nil {
		c.deps.Logger.Warn("coordinator.local_subscribe_failed",
			slog.String("topic", topic), slog.String("err", err.Error()))
	}
	return err == nil
}

// FaikinOnline is for the connection to the modules' broker what
// [Coordinator.PublishOnline] is for the main one: call it on every connect.
func (c *Coordinator) FaikinOnline(ctx context.Context) {
	if !c.running.Load() {
		return // Run subscribes
	}
	c.subscribeLocal(ctx)
	c.updateConnected(ctx)
}

// drainLocalStates republishes queued Faikin states sequentially, off the MQTT
// read loop.
func (c *Coordinator) drainLocalStates(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case m := <-c.localStates:
			c.publishLocalState(ctx, m.deviceID, m.st)
		}
	}
}

// publishLocalState renders a Faikin state document onto the daemon's per-unit
// state topics. The embeddedID is taken from the cloud-derived cache, so a
// device must have been seen by at least one cloud poll (which also publishes
// HA discovery) before its local state can be routed.
func (c *Coordinator) publishLocalState(ctx context.Context, deviceID string, st *faikin.State) {
	c.localMu.Lock()
	defer c.localMu.Unlock()
	c.faikinState(deviceID, st)
	// Faikin interleaves OS/heartbeat documents (no AC fields) on state/<host>;
	// processing them would reset every entity to its zero value, so skip them.
	// The one thing such a document can say is that the module itself is gone
	// — the firmware's Last Will is `{"up":false}` — and that is the device's
	// reachability.
	if !st.HasAC {
		if st.Up != nil && !*st.Up {
			c.mu.Lock()
			c.localGone[deviceID] = true
			c.mu.Unlock()
			c.publishState(ctx, c.topicRoot.Online(deviceID), false)
		}
		return
	}
	// Remember the latest AC state so it can be (re)published once the embeddedID
	// is known — the retained Faikin state often arrives at subscribe time,
	// before the first cloud poll has populated the embeddedID cache.
	c.mu.Lock()
	c.lastLocal[deviceID] = st
	delete(c.localRouted, deviceID)
	delete(c.localGone, deviceID)
	// Faikin state is the freshest power source for a mapped device; the mode
	// sync relies on it to never write to (Faikin: wake) a unit that is off.
	c.powerCache[deviceID] = st.Power
	// Hold each per-unit energy counter at its highest seen value, so an idle
	// unit reporting 0 does not drop the summed outdoor total (lowCount.next).
	e, low := c.lastEnergy[deviceID], c.lowEnergy[deviceID]
	if low == nil {
		low = &[3]lowCount{}
		c.lowEnergy[deviceID] = low
	}
	e.total = low[0].next(e.total, st.Energy)
	e.heat = low[1].next(e.heat, st.EnergyHeat)
	e.cool = low[2].next(e.cool, st.EnergyCool)
	c.lastEnergy[deviceID] = e
	c.mu.Unlock()
	c.routeLocalState(ctx, deviceID, st)
}

// routeLocalState publishes the last AC state of a mapped device onto the topics
// of its climateControl point, once a poll has named that point. The caller
// holds localMu.
func (c *Coordinator) routeLocalState(ctx context.Context, deviceID string, st *faikin.State) {
	emb, ok := c.climateEmbeddedID(deviceID)
	if !ok {
		c.deps.Logger.Debug("coordinator.local_no_embedded_id",
			slog.String("device", deviceID), slog.String("hint", "awaiting first cloud poll"))
		return
	}
	c.mu.Lock()
	c.localRouted[deviceID] = emb
	gone := c.localGone[deviceID]
	c.mu.Unlock()
	// Keep the mode cache on the local value too: mode-scoped {mode} PATCH
	// paths and the mode sync's conflict check must see the live mode, not the
	// lagging cloud snapshot.
	if dk, ok := faikinToDaikinMode[st.Mode]; ok {
		c.mu.Lock()
		c.modeCache[deviceID+"/"+emb] = dk
		c.mu.Unlock()
	}
	for suffix, v := range c.localStateMessages(deviceID, st) {
		c.publishState(ctx, c.topicRoot.Slot(deviceID, emb, suffix).State(), c.statusValue(suffix, v))
	}
	// The Faikin module owns this device's reachability in local mode: it is
	// what reads and writes it. `online` is the firmware's own report that the
	// serial link to the indoor unit is up; it holds until the module's will.
	c.publishState(ctx, c.topicRoot.Online(deviceID), st.Online && !gone)
	// React to a powerful change before publishing the shared econo state, so a
	// suspend/restore write sets the optimistic hold that publishOutdoorShared
	// then reads through. agg.powerful/econo are the group OR.
	agg := c.localOutdoorAgg(deviceID)
	c.reconcileEconoSuspend(ctx, deviceID, agg.powerful, agg.econo)
	c.publishOutdoorShared(ctx, deviceID)
}

// publishOutdoorShared publishes the group-aggregated outdoor-shared settings to
// every member of the device's outdoor unit. On a multi-split only the active
// indoor unit applies an outdoor-unit setting (outdoor silent, econo, demand),
// so the aggregate is what's actually in effect: outdoor silent is on if ANY
// member reports it, econo if any RUNNING member does (with all of them off, the
// last known value stands, see localOutdoorAgg), demand is the most restrictive
// (lowest) value.
// Publishing to all members means the single HA entity (which reads one fixed
// member) reflects it.
func (c *Coordinator) publishOutdoorShared(ctx context.Context, deviceID string) {
	agg := c.localOutdoorAgg(deviceID)
	group := c.groupKey(deviceID)
	vals := map[string]any{
		"outdoor_silent": c.heldOutdoorValue(group, "outdoor_silent", onOff(agg.quiet)),
		"econo_mode":     c.heldOutdoorValue(group, "econo_mode", onOff(agg.econo)),
		"demand_control": c.heldOutdoorValue(group, "demand_control", strconv.Itoa(agg.demand)),
		// System total (sum across the indoor units).
		"outdoor_power": agg.powerW,
		// Shared outdoor values (identical on every unit) → one entity.
		"compressor_frequency": agg.compHz,
	}
	if agg.outsideC != nil {
		vals["outdoor_temperature"] = *agg.outsideC
	}
	// Energy is a lifetime total (total_increasing); never publish 0 — when no
	// member currently reports it (all idle), keep the retained last value
	// instead of resetting the counter.
	if agg.energyWh > 0 {
		vals["outdoor_energy_total"] = float64(agg.energyWh) / 1000
	}
	if agg.energyHeatWh > 0 {
		vals["outdoor_heating_energy_total"] = float64(agg.energyHeatWh) / 1000
	}
	if agg.energyCoolWh > 0 {
		vals["outdoor_cooling_energy_total"] = float64(agg.energyCoolWh) / 1000
	}
	for _, member := range c.groupMembers(deviceID) {
		emb, ok := c.climateEmbeddedID(member)
		if !ok {
			continue
		}
		for suffix, v := range vals {
			c.publishState(ctx, c.topicRoot.Slot(member, emb, suffix).State(), c.statusValue(suffix, v))
		}
	}
}

// publishOptimistic immediately reflects a just-written value on every member of
// the device's outdoor unit, so the single HA entity updates at once instead of
// snapping back while waiting for the sparse Faikin status.
//
// Callers reach it only after the write itself succeeded, which is what makes
// it the adapter's own state rather than an echo of the request (spec §3.3).
func (c *Coordinator) publishOptimistic(ctx context.Context, deviceID, topic, value string) {
	for _, member := range c.groupMembers(deviceID) {
		emb, ok := c.climateEmbeddedID(member)
		if !ok {
			continue
		}
		c.publishState(ctx, c.topicRoot.Slot(member, emb, topic).State(), c.statusValue(topic, value))
	}
}

// outdoorHoldDuration is how long a just-written outdoor-shared value is held
// before a status report may revert it (the active indoor unit reports the
// change only on its next, sparse status publish).
const outdoorHoldDuration = 2 * time.Minute

// groupKey returns the cache key for a device's outdoor group: its outdoor
// serial, or the device id when it has none.
func (c *Coordinator) groupKey(deviceID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.outdoorSerial[deviceID]; s != "" {
		return s
	}
	return deviceID
}

// holdOutdoor records a just-written outdoor-shared value so heldOutdoorValue
// keeps returning it until a status confirms it (or the hold expires).
func (c *Coordinator) holdOutdoor(deviceID, suffix, value string) {
	group := c.groupKey(deviceID)
	c.mu.Lock()
	c.pendingOutdoor[group+"|"+suffix] = outdoorHold{value: value, until: c.deps.Clock().Add(outdoorHoldDuration)}
	c.mu.Unlock()
}

// heldOutdoorValue returns the value to publish for an outdoor-shared topic: the
// held (just-written) value while a write is pending and unconfirmed, otherwise
// the raw aggregate. The hold clears once the aggregate matches it or it expires.
func (c *Coordinator) heldOutdoorValue(group, suffix, raw string) string {
	key := group + "|" + suffix
	c.mu.Lock()
	defer c.mu.Unlock()
	h, ok := c.pendingOutdoor[key]
	if !ok {
		return raw
	}
	if raw == h.value || c.deps.Clock().After(h.until) {
		delete(c.pendingOutdoor, key) // confirmed or expired
		return raw
	}
	return h.value
}

// outdoorAggregate holds the outdoor-unit values combined across a multi-split
// group. Settings (quiet/econo/demand) and telemetry (power/compressor/energy)
// are all reported per indoor unit but describe the one outdoor unit.
type outdoorAggregate struct {
	quiet                                bool
	econo                                bool // econo on if any RUNNING member reports it, else the group latch
	powerful                             bool // any member boosting (drives econo save/restore)
	demand                               int
	powerW                               int      // sum across units (system total)
	compHz                               float64  // shared outdoor value (max)
	outsideC                             *float64 // shared outdoor value (max); nil when no member reports it
	energyWh, energyHeatWh, energyCoolWh int64    // sum across units (system total)
}

// heldEnergy returns the per-unit held lifetime energy counters (see lastEnergy).
func (c *Coordinator) heldEnergy(deviceID string) energyTotals {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastEnergy[deviceID]
}

// localOutdoorAgg combines the outdoor values across a device's outdoor group
// from the cached Faikin states. The aggregation rule differs by physics:
//   - Settings: outdoor silent is on if any member reports it; demand is the
//     most restrictive (lowest).
//   - econo: only a RUNNING unit reports it back on the serial bus — a standby
//     unit accepts the econo command (the Daikin app confirms it) but its G7
//     status always reads econo off, so Faikin gives up ("failed-set") and keeps
//     reporting false. Standby states therefore carry no econo information:
//     when at least one member runs, econo is the OR over the running members
//     (and refreshes the group latch); when the whole group is off, the latch —
//     the last reliably observed or successfully written value (see noteWrite)
//     — is what's actually in effect.
//   - Power and energy are reported per indoor unit, so the outdoor (system)
//     total is the SUM across members. Power is instantaneous (an idle unit
//     reports ~0, which is correct); energy uses the per-unit held value so an
//     idle unit reporting 0 does not drop the monotonic total. Energy uses
//     [aggregateEnergy], which falls back to a shared value when every member
//     reports the same counter (a single shared meter rather than per-unit).
//   - Compressor frequency is a single outdoor value every member reports
//     identically, so it is the MAX (any reporting member).
//   - Outdoor temperature is shared too: the MAX over the members that report
//     one. It may be below zero, so a member without it does not count as 0.
func (c *Coordinator) localOutdoorAgg(deviceID string) outdoorAggregate {
	members := c.groupMembers(deviceID)
	c.mu.Lock()
	defer c.mu.Unlock()
	agg := outdoorAggregate{demand: 100}
	var totals, heats, cools []int64
	var anyOn, econoOn bool
	for _, m := range members {
		st, ok := c.lastLocal[m]
		if !ok {
			continue
		}
		if st.Quiet {
			agg.quiet = true
		}
		if st.Power {
			anyOn = true
			if st.Econo {
				econoOn = true
			}
		}
		if st.Powerful {
			agg.powerful = true
		}
		if st.Demand < agg.demand {
			agg.demand = st.Demand
		}
		agg.powerW += st.Consumption
		agg.compHz = max(agg.compHz, st.Comp)
		if st.Outside != nil && (agg.outsideC == nil || *st.Outside > *agg.outsideC) {
			agg.outsideC = st.Outside
		}
		e := c.lastEnergy[m]
		totals = append(totals, e.total)
		heats = append(heats, e.heat)
		cools = append(cools, e.cool)
	}
	agg.energyWh = aggregateEnergy(totals)
	agg.energyHeatWh = aggregateEnergy(heats)
	agg.energyCoolWh = aggregateEnergy(cools)
	// Resolve econo against the group latch (inline group key: mu is held).
	group := c.outdoorSerial[deviceID]
	if group == "" {
		group = deviceID
	}
	if anyOn {
		agg.econo = econoOn
		c.econoLatch[group] = econoOn
	} else if v, ok := c.econoLatch[group]; ok {
		agg.econo = v
	}
	return agg
}

// aggregateEnergy combines per-member lifetime energy counters into the outdoor
// total. Per-unit meters (the common case) carry different values and sum to the
// system total. But the Faikin `energy` field is the outside power meter, which
// on some hardware is a single shared counter every indoor unit reports
// identically — summing that would multiply it by the unit count. So when every
// reporting member shows the *same* value, it is treated as one shared counter
// and returned as-is. Zero (non-reporting) members are ignored.
func aggregateEnergy(vals []int64) int64 {
	var sum, shared int64
	seen, differ := false, false
	for _, v := range vals {
		if v == 0 {
			continue
		}
		sum += v
		switch {
		case !seen:
			shared, seen = v, true
		case v != shared:
			differ = true
		}
	}
	switch {
	case !seen:
		return 0
	case differ:
		return sum // per-unit meters → system total
	default:
		return shared // all members identical → one shared meter
	}
}

// flushLocalStates publishes the AC states that had nowhere to go when they
// arrived: the retained one usually comes at subscribe time, before the first
// cloud poll has named the device's climateControl point. Called after a poll,
// which may also have moved that point. A state already published is left
// alone, because it may be older than a write or the module's Last Will.
//
// The outdoor values are published again where a hold on a written one has run
// out, which no document of a module announces.
func (c *Coordinator) flushLocalStates(ctx context.Context) {
	c.localMu.Lock()
	defer c.localMu.Unlock()
	c.mu.Lock()
	waiting := map[string]*faikin.State{}
	for deviceID, st := range c.lastLocal {
		if emb, ok := c.localRouted[deviceID]; !ok || emb != c.climateEmbedded[deviceID] {
			waiting[deviceID] = st
		}
	}
	now := c.deps.Clock()
	expired := map[string]bool{}
	for key, h := range c.pendingOutdoor {
		if group, _, ok := strings.Cut(key, "|"); ok && now.After(h.until) {
			expired[group] = true
		}
	}
	mapped := slices.Sorted(maps.Keys(c.lastLocal))
	c.mu.Unlock()

	for deviceID, st := range waiting {
		c.routeLocalState(ctx, deviceID, st)
	}
	for _, deviceID := range mapped {
		if group := c.groupKey(deviceID); expired[group] {
			delete(expired, group)
			c.publishOutdoorShared(ctx, deviceID)
		}
	}
}

// localStateMessages maps a Faikin state to {topic-suffix: value}, in the same
// vocabulary as the cloud path's points — "on"/"off", operationMode codes,
// numbers — so [Coordinator.statusValue] renders both the same way and HA sees
// identical entities whichever backend is active.
func (c *Coordinator) localStateMessages(deviceID string, st *faikin.State) map[string]any {
	out := map[string]any{
		"power":                onOff(st.Power),
		hass.HVACModeTopic:     st.HAMode(),
		"room_temperature":     st.Temp,
		"room_humidity":        st.Hum,
		"temperature_setpoint": st.Target,
		"powerful_mode":        onOff(st.Powerful),
		"streamer":             onOff(st.Streamer),
		// Per-indoor-unit telemetry (own value). Power is instantaneous; energy
		// uses the per-unit held value so an idle unit reporting 0 does not reset
		// the total_increasing counter.
		"power_consumption": st.Consumption,
		// Faikin reports the unit's own fan as rpm/60 (Hz, firmware default
		// ha.fanrpm off); convert back to rpm for the fan_speed sensor.
		"fan_speed": st.FanFreq * 60,
		// The unit's own liquid-line (coil) temperature — per member, not shared.
		"refrigerant_temperature": st.Liquid,
	}
	e := c.heldEnergy(deviceID)
	if e.total > 0 {
		out["energy_total"] = float64(e.total) / 1000
	}
	if e.heat > 0 {
		out["heating_energy_total"] = float64(e.heat) / 1000
	}
	if e.cool > 0 {
		out["cooling_energy_total"] = float64(e.cool) / 1000
	}
	// outdoor_silent, econo_mode, demand_control, the outdoor-unit sums
	// (outdoor_power, outdoor_*_energy_total) and the shared outdoor values
	// (compressor frequency, outdoor temperature) are scope: outdoor and
	// published group-aggregated by publishOutdoorShared, not per unit.
	if dk, ok := faikinToDaikinMode[st.Mode]; ok {
		out["operation_mode"] = dk
	}
	// Synthetic climate fan/swing tokens, translated from Faikin's vocabulary
	// to the cloud values HA's lists are built from.
	if cloud, ok := faikinFanToCloud(st.Fan); ok {
		out[hass.FanModeTopic] = cloud
	}
	v, h := faikinSwingAxes(st.Swing)
	out[hass.SwingModeTopic] = v
	out[hass.SwingHModeTopic] = h
	// Climate preset mirrors powerful (boost) from the local state, so the
	// preset stays in sync with the powerful switch instead of the stale cloud.
	preset := "none"
	if st.Powerful {
		preset = "boost"
	}
	out[hass.PresetModeTopic] = preset
	return out
}

// climateEmbeddedID returns the cached climateControl embeddedID for a device
// (see [climatePoint]).
func (c *Coordinator) climateEmbeddedID(deviceID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.climateEmbedded[deviceID]
	return id, ok
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
