// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"sukramj.dev/go-hamqtt/discovery"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
)

// `<name>/connected` and the per-device `online` items (mqtt-smarthome 2.0
// §3.1, openccu-loom ADR 0083).
//
// The level is 0 by the Last Will and on a graceful stop, 1 while the broker is
// up but the upstream this daemon reads and writes through is not usable, and 2
// while it is. Every entity's availability reads it at ≥ 2, beside its device's
// own `online` item.

// upstreamWatchInterval is how often local mode re-checks the Faikin link
// between polls. The cloud poll can be half an hour apart at night, and a
// Faikin broker that drops in between must not leave the level at 2 that long.
const upstreamWatchInterval = 15 * time.Second

// cloudFailThreshold is how many consecutive failed polls take the cloud
// level down. One is not enough: the client already retries a GET three times
// with backoff, so a single failed poll is usually one bad minute of ONECTA's,
// and dropping every entity to unavailable for a whole poll interval over it
// is worse than showing the last known values — which is all 0.13 ever did.
// Two in a row is a cloud that has been unusable for at least one interval.
const cloudFailThreshold = 2

// noteCloud records the outcome of one cloud poll and re-derives the level.
func (c *Coordinator) noteCloud(ctx context.Context, ok bool) {
	c.mu.Lock()
	c.cloudOK = ok
	if ok {
		c.devicesKnown = true
		c.cloudFails = 0
	}
	c.mu.Unlock()
	c.updateConnected(ctx)
}

// noteCloudFailure records one failed poll. The level goes down when the
// failure is definitive (a dead refresh token) or the [cloudFailThreshold]th
// in a row; a rate-limited poll is not recorded at all (see pollOnce).
func (c *Coordinator) noteCloudFailure(ctx context.Context, definitive bool) {
	c.mu.Lock()
	if c.quickPoll && !definitive {
		c.mu.Unlock()
		return // a repeat before its time, see pollLoop
	}
	c.cloudFails++
	down := definitive || c.cloudFails >= cloudFailThreshold
	c.mu.Unlock()
	if down {
		c.noteCloud(ctx, false)
	}
}

// noteAnswer records that the cloud answered without serving the poll: the day's
// requests are spent. Before the first good poll that proves the cloud and the
// login usable, so the values of an earlier run stay on screen.
func (c *Coordinator) noteAnswer(ctx context.Context) {
	c.mu.Lock()
	if !c.devicesKnown && c.cloudFails == 0 {
		c.cloudOK = true
	}
	c.mu.Unlock()
	c.updateConnected(ctx)
}

// upstreamLevel is the level the daemon's upstream justifies right now.
//
//   - Cloud mode: 2 while the cloud is usable. It becomes 1 on a dead refresh
//     token at once, and on any other failure — the cloud unreachable,
//     missing credentials, an unparsable answer — at the second consecutive
//     failed poll ([cloudFailThreshold]). A rate-limited poll, one
//     held back for the budget's reserve and a scan-ignore skip after a
//     write change nothing (see pollOnce). Before
//     the first successful poll the level is 1, or 2 when the answer is that
//     the day's requests are spent.
//   - Local mode: 2 while the connection the Faikin modules are reached over
//     is up and the device topology is known: from a cloud poll since the
//     start, or from an earlier run ([Deps.Devices]). The topology is what routes a Faikin state onto a
//     device's items, so before it the local path cannot work; after it a
//     cloud outage no longer matters, because reads and writes of the mapped
//     units go to Faikin.
func (c *Coordinator) upstreamLevel() int {
	c.mu.Lock()
	cloudOK, known := c.cloudOK, c.devicesKnown
	c.mu.Unlock()
	usable := cloudOK
	if c.deps.Cfg.LocalEnabled() {
		usable = (known || c.localRoutable()) && c.faikinUp()
	}
	if usable {
		return discovery.ConnectedOperational
	}
	return discovery.ConnectedBroker
}

// faikinUp reports whether the Faikin connection is up; unknown counts as up.
func (c *Coordinator) faikinUp() bool {
	return c.deps.FaikinConnected == nil || c.deps.FaikinConnected()
}

// updateConnected publishes `<name>/connected` at the level the upstream
// justifies. The library leaves out a level the broker has already taken, and
// sends one again that it has not. It holds connMu across the
// publish so a reconnect's runtime swap cannot interleave with it — see
// [Coordinator.PublishOnline], which re-announces the decided level on the
// fresh runtime.
func (c *Coordinator) updateConnected(ctx context.Context) {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	level := c.upstreamLevel()
	c.connLevel = level
	rt := c.ha()
	if rt == nil {
		return
	}
	if _, err := rt.SetConnected(ctx, level); err != nil {
		c.deps.Logger.Log(ctx, c.publishLevel(), "coordinator.connected_publish_failed",
			slog.Int("level", level), slog.String("err", err.Error()))
	}
}

// watchUpstream looks on a timer at the local-mode half, which changes without
// a poll: the level, subscriptions that are still missing and modules that say
// nothing.
func (c *Coordinator) watchUpstream(ctx context.Context) error {
	t := time.NewTicker(upstreamWatchInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			c.subscribeLocal(ctx)
			c.updateConnected(ctx)
			c.markSilentModules(ctx)
		}
	}
}

// publishCloudOnline publishes each cloud-served device's `online` item from
// the ONECTA device document's own isCloudConnectionUp. A locally mapped
// device is skipped: in local mode its reachability is the Faikin module's
// report (see publishLocalState), and the cloud's view of it lags.
func (c *Coordinator) publishCloudOnline(ctx context.Context, devices []model.Device) {
	for i := range devices {
		d := &devices[i]
		if c.localActiveFor(d.ID) {
			continue
		}
		c.publishState(ctx, c.topicRoot.Online(d.ID), cloudConnectionUp(d.Raw))
	}
}

// cloudConnectionUp reads a device document's isCloudConnectionUp. A document
// that does not carry it — every fixture before the field existed — counts as
// up: the device was just listed by the cloud, which is evidence of the link.
func cloudConnectionUp(raw json.RawMessage) bool {
	var doc struct {
		Up *struct {
			Value *bool `json:"value"`
		} `json:"isCloudConnectionUp"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Up == nil || doc.Up.Value == nil {
		return true
	}
	return *doc.Up.Value
}
