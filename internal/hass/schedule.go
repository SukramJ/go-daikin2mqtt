// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package hass

import (
	"context"
	"encoding/json"

	"sukramj.dev/go-mqtt"

	"github.com/SukramJ/go-daikin2mqtt/internal/layout"
)

// SchedulerDeviceID is the reserved device id the schedule switches live
// under. It used to be declared here as a third copy beside
// schedule.SchedulerDeviceID and layout.SchedulerDeviceID; it is now an alias
// of the layout's, because the leaf segment beside it ("enabled") was a bare
// literal here and a named constant in the coordinator, and nothing compared
// the two topics they built (F3).
const SchedulerDeviceID = layout.SchedulerDeviceID

// schedulerIdentifier is the HA device the schedule switches are grouped
// under. It is the daemon's own device, not a Daikin one.
const schedulerIdentifier = "daikin_scheduler"

// SchedulerNodeID is the device-document node id the scheduler's switches are
// published under, i.e. the last variable segment of
// "<prefix>/device/<node id>/config".
//
// It is a COMPILE-TIME LITERAL, identical in every installation, which is
// exactly why it is exported: two instances write this one document topic, so
// nothing may take a retained document found there to be its own prior state
// (F-A). [Discovery.BundleIsOwnConfig] already declines it, because the
// scheduler's reserved topic segment is not a claimed device segment; the
// coordinator's read-back names it a second time, so that closing the hole
// does not depend on one predicate alone.
//
// Pinned against what the renderer actually produces by
// TestTheSchedulerNodeIDIsTheOneTheRendererProduces.
const SchedulerNodeID = schedulerIdentifier

// ScheduleInfo is one schedule as Home Assistant needs to see it. Name is the
// operator's own text and is published verbatim in every language — a schedule
// is user data, so there is nothing to localize.
type ScheduleInfo struct {
	ID   string
	Name string
}

// schedulerDevice builds the HA device block for the daemon's scheduler.
// configURL points at the web UI when known, so the device page links to the
// calendar that owns these switches.
func schedulerDevice(configURL string) device {
	return device{
		Identifiers:      []string{schedulerIdentifier},
		Name:             "daikin2mqtt Scheduler",
		Manufacturer:     "go-daikin2mqtt",
		ConfigurationURL: configURL,
	}
}

// ScheduleStateTopic returns the retained enable status item of a schedule,
// `<name>/status/scheduler/<id>/enabled`.
func (d *Discovery) ScheduleStateTopic(scheduleID string) string {
	return d.state.Schedule(scheduleID).State()
}

// ScheduleCommandTopic returns the enable set item of a schedule. It fits the
// coordinator's one <name>/set/+/+/+ subscription, so toggling a schedule from
// Home Assistant needs no extra subscription.
func (d *Discovery) ScheduleCommandTopic(scheduleID string) string {
	return d.state.Schedule(scheduleID).Command()
}

// PublishSchedules emits a retained switch config per schedule and returns the
// set of config topics it published, so the caller can fold them into the
// orphan reconcile — a deleted schedule's config is then cleared like any
// other entity that stopped being published.
func (d *Discovery) PublishSchedules(ctx context.Context, schedules []ScheduleInfo, configURL string) (map[string]bool, error) {
	published := map[string]bool{}
	var firstErr error
	dev := schedulerDevice(configURL)

	for _, s := range schedules {
		topic, payload, ok := d.buildScheduleConfig(s, dev)
		if !ok {
			continue
		}
		published[topic] = true
		if err := d.pub.Publish(ctx, topic, payload, mqtt.QoS0, true); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return published, firstErr
}

// buildScheduleConfig renders one schedule's switch config, on the frozen 0.13
// layout like every builder [Discovery.Publish] keeps.
//
// The entity id is seeded from the schedule's slug, not from its display name:
// the slug is frozen at creation, so renaming a schedule leaves
// switch.daikin_schedule_<slug> untouched. HA never renames a registered
// entity, so a slug that tracked the name would strand the old one.
func (d *Discovery) buildScheduleConfig(s ScheduleInfo, dev device) (topic string, payload []byte, ok bool) {
	if s.ID == "" {
		return "", nil, false
	}
	uid := sanitize("daikin_schedule_" + s.ID)
	cfg := configPayload{
		Name:                s.Name,
		DefaultEntityID:     "switch." + uid,
		UniqueID:            uid,
		Icon:                "mdi:calendar-check",
		EntityCategory:      "config",
		StateTopic:          d.legacy.Schedule(s.ID).State(),
		CommandTopic:        d.legacy.Schedule(s.ID).Command(),
		PayloadOn:           "on",
		PayloadOff:          "off",
		StateOn:             "on",
		StateOff:            "off",
		AvailabilityTopic:   d.legacy.BridgeStatus(),
		PayloadAvailable:    "online",
		PayloadNotAvailable: "offline",
		Device:              dev,
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", nil, false
	}
	return d.ConfigTopic("switch", uid), b, true
}
