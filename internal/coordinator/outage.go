// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
	"github.com/SukramJ/go-daikin2mqtt/internal/devstore"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
	"github.com/SukramJ/go-daikin2mqtt/internal/process"
	"github.com/SukramJ/go-daikin2mqtt/internal/schedule"
)

// What the coordinator does about a broker, a cloud, a module or a device that
// is away, and about what it owes them afterwards.

const (
	// pollRetryFirst is how long after a failed poll the next one is made. It
	// doubles up to the configured interval.
	pollRetryFirst = 15 * time.Second
	// subscribeRetryMax caps the pause before a refused subscription is made
	// again.
	subscribeRetryMax = 30 * time.Second
	// commandMaxAge is how old a command may become while it waits for the ones
	// before it. Nobody expects an older one any more.
	commandMaxAge = 2 * time.Minute
	// moduleGrace is how long a Faikin module may be silent after its broker is
	// reached before its device counts as not reachable.
	moduleGrace = 2 * time.Minute
	// goneAfter is how many answers in a row a device has to be missing from
	// before it counts as gone. One answer may be short.
	goneAfter = 2
	// econoRetry is how long an econo mode that could not be written is tried
	// again.
	econoRetry = time.Hour
	// priorReads is how often the documents of an earlier run are looked for
	// before the first publish overwrites them.
	priorReads = 3
)

// brokerAway reports that the broker is known not to be connected.
func (c *Coordinator) brokerAway() bool {
	return c.deps.MQTTConnected != nil && !c.deps.MQTTConnected()
}

// publishLevel is the level a failed publish is logged at. While the broker is
// away every one fails, and the connection itself is logged by its owner.
func (c *Coordinator) publishLevel() slog.Level {
	if c.brokerAway() {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}

// subscribe makes the subscription of the commands unless it stands, and
// reports whether it does. Once the broker has acknowledged it, the client
// makes it again on every connection.
func (c *Coordinator) subscribe(ctx context.Context) bool {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	if c.commandsUp {
		return true
	}
	if err := c.subscribeWrites(ctx); err != nil {
		c.deps.Logger.Log(ctx, c.publishLevel(), "coordinator.subscribe_failed", slog.String("err", err.Error()),
			slog.String("consequence", "no command arrives until it succeeds; it is tried again"))
		return false
	}
	c.commandsUp = true
	return true
}

// keepSubscribed tries until the commands are subscribed. A connection that
// comes up subscribes by itself ([Coordinator.PublishOnline]).
func (c *Coordinator) keepSubscribed(ctx context.Context) {
	for backoff := time.Second; ; backoff = min(backoff*2, subscribeRetryMax) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if !c.brokerAway() && c.subscribe(ctx) {
			return
		}
	}
}

// noteConnected tells the poll loop that a connection has come up, which may be
// to a broker that holds nothing.
func (c *Coordinator) noteConnected() {
	select {
	case c.connected <- struct{}{}:
	default: // it is about to look
	}
}

// pollLoop polls the cloud, and after a failed poll sooner than after a good
// one.
func (c *Coordinator) pollLoop(ctx context.Context) error {
	retry := pollRetryFirst
	var counted time.Time // the failed poll that counted last
	for {
		interval := c.deps.Cfg.PollInterval(c.deps.Clock().Hour())
		c.mu.Lock()
		c.quickPoll = !counted.IsZero() && time.Since(counted) < interval
		quick := c.quickPoll
		c.mu.Unlock()
		wait := interval
		if c.pollOnce(ctx) {
			if !quick {
				counted = time.Now()
			}
			wait = min(retry, interval)
			retry = min(2*retry, max(interval, pollRetryFirst))
		} else {
			retry, counted = pollRetryFirst, time.Time{}
		}
		c.maybeSweepLegacy(ctx)
		c.deps.Logger.Debug("coordinator.poll_sleep", slog.Duration("interval", wait))
		if !c.untilPoll(ctx, wait) {
			return nil
		}
	}
}

// untilPoll waits for the time of the next poll or for a press of the refresh
// button. A connection that comes up meanwhile gets the documents of the last
// poll. It returns false when ctx is done.
func (c *Coordinator) untilPoll(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-c.refresh:
			// Manual refresh (the HA button): poll now and restart the interval.
			c.deps.Logger.Info("coordinator.refresh_polling")
			return true
		case <-c.connected:
			if d := c.lastDiscovery; d != nil {
				c.maybePublishDiscovery(ctx, *d)
			}
			c.maybeSweepLegacy(ctx)
		}
	}
}

// --- devices that come and go ------------------------------------------------

// loadDevices reads what an earlier run knew. A device a Faikin module serves is
// routed from it at once, without an answer of the cloud.
func (c *Coordinator) loadDevices() {
	c.known, c.missed = map[string]devstore.Device{}, map[string]int{}
	if c.deps.Devices == nil {
		return
	}
	known, err := c.deps.Devices.Load()
	if err != nil {
		c.deps.Logger.Warn("coordinator.devices_not_loaded", slog.String("err", err.Error()),
			slog.String("consequence", "the next poll writes the list anew; a device that left the account before that stays available"))
		return
	}
	maps.Copy(c.known, known)
	for id, d := range known {
		if !c.localActiveFor(id) || d.Climate == "" {
			continue
		}
		c.climateEmbedded[id] = d.Climate
		if d.Outdoor != "" {
			c.outdoorSerial[id] = d.Outdoor
		}
	}
}

// noteDevices keeps the devices of an answer and says `online` false for one
// that is missing from it [goneAfter] times in a row. Its values, its document
// and its history stay. Called after the caches have the answer.
func (c *Coordinator) noteDevices(ctx context.Context, devices []model.Device) {
	if len(devices) == 0 {
		return // an account that was just emptied looks like an answer that failed
	}
	here := map[string]bool{}
	var gone []string
	c.mu.Lock()
	for i := range devices {
		id := devices[i].ID
		here[id] = true
		delete(c.missed, id)
		if d := (devstore.Device{Climate: c.climateEmbedded[id], Outdoor: c.outdoorSerial[id]}); !c.isKnown(id, d) {
			c.known[id] = d
			c.knownUnsaved = true
		}
	}
	for id := range c.known {
		if here[id] {
			continue
		}
		c.missed[id]++
		if c.missed[id] >= goneAfter {
			gone = append(gone, id)
		}
	}
	c.mu.Unlock()
	slices.Sort(gone)
	for _, id := range gone {
		if c.localActiveFor(id) {
			continue // its `online` follows its Faikin module
		}
		if _, ok := c.publishState(ctx, c.topicRoot.Online(id), false); !ok {
			continue // with the next poll
		}
		c.deps.Logger.Info("coordinator.device_gone", slog.String("device", id),
			slog.String("hint", "the account does not list it any more; its values and its document stay on the broker"))
		c.forgetDevice(id)
	}
	c.saveDevices()
}

// isKnown reports whether the list has id with exactly d. The caller holds mu.
func (c *Coordinator) isKnown(id string, d devstore.Device) bool {
	have, ok := c.known[id]
	return ok && have == d
}

// forgetDevice drops what the coordinator remembers of a device.
func (c *Coordinator) forgetDevice(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.known, id)
	delete(c.missed, id)
	c.knownUnsaved = true
	delete(c.climateEmbedded, id)
	delete(c.outdoorSerial, id)
	delete(c.powerCache, id)
	delete(c.lastEnergy, id)
	delete(c.seen, id)
	maps.DeleteFunc(c.modeCache, func(k, _ string) bool { return strings.HasPrefix(k, id+"/") })
	maps.DeleteFunc(c.bounds, func(k string, _ numberBounds) bool { return strings.HasPrefix(k, id+"|") })
}

// saveDevices writes the list when it has changed. What fails is tried again
// with the next poll.
func (c *Coordinator) saveDevices() {
	c.mu.Lock()
	known, unsaved := maps.Clone(c.known), c.knownUnsaved
	c.mu.Unlock()
	if c.deps.Devices == nil || !unsaved {
		return
	}
	if err := c.deps.Devices.Save(known); err != nil {
		if !c.saveFailed {
			c.deps.Logger.Warn("coordinator.devices_not_saved", slog.String("err", err.Error()))
		}
		c.saveFailed = true
		return
	}
	c.saveFailed = false
	c.mu.Lock()
	c.knownUnsaved = false
	c.mu.Unlock()
}

// localRoutable reports whether the topics of a device that a Faikin module
// serves are known.
func (c *Coordinator) localRoutable() bool {
	for id := range c.deps.Cfg.LocalDeviceMap {
		if _, ok := c.climateEmbeddedID(id); ok && c.localActiveFor(id) {
			return true
		}
	}
	return false
}

// markSilentModules says `online` false for a device whose module has said
// nothing since the bridge reached its broker. What an earlier run published
// would stay true otherwise: the module's last will may be lost.
func (c *Coordinator) markSilentModules(ctx context.Context) {
	now := c.deps.Clock()
	if !c.faikinUp() {
		c.faikinSince = time.Time{}
		return
	}
	if c.faikinSince.IsZero() {
		c.faikinSince = now
	}
	if now.Sub(c.faikinSince) < moduleGrace {
		return
	}
	c.localMu.Lock()
	defer c.localMu.Unlock()
	for id, host := range c.deps.Cfg.LocalDeviceMap {
		c.mu.Lock()
		spoke := c.lastLocal[id] != nil || c.localGone[id] || c.localSilent[id]
		c.mu.Unlock()
		if spoke {
			continue
		}
		if _, ok := c.publishState(ctx, c.topicRoot.Online(id), false); !ok {
			continue
		}
		c.mu.Lock()
		c.localSilent[id] = true
		c.mu.Unlock()
		c.deps.Logger.Warn("coordinator.local_module_silent", slog.String("device", id), slog.String("host", host),
			slog.String("hint", "no state from the module; check its host name in LOCAL_DEVICE_MAP and its connection to the broker"))
	}
}

// absentPoints returns, without a value, the points this answer lacks although
// an earlier one of this run had them or another operation mode has them. Home
// Assistant deletes an entity its document no longer names, so one that has been
// published stays: the mode comes back, and an answer may be short once.
func (c *Coordinator) absentPoints(devices []model.Device, points []process.Point) []process.Point {
	c.mu.Lock()
	defer c.mu.Unlock()
	have := map[string]bool{}
	for i := range points {
		p := points[i]
		key := p.EmbeddedID + "/" + p.Topic
		have[p.DeviceID+"/"+key] = true
		if c.seen[p.DeviceID] == nil {
			c.seen[p.DeviceID] = map[string]process.Point{}
		}
		p.Value = nil
		c.seen[p.DeviceID][key] = p
	}
	var absent []process.Point
	for i := range devices {
		seen := c.seen[devices[i].ID]
		for _, key := range slices.Sorted(maps.Keys(seen)) {
			if full := devices[i].ID + "/" + key; !have[full] {
				have[full] = true
				absent = append(absent, seen[key])
			}
		}
	}
	other := process.OtherModes(devices, c.deps.Catalog)
	for i := range other {
		if p := &other[i]; !have[p.DeviceID+"/"+p.EmbeddedID+"/"+p.Topic] {
			absent = append(absent, *p)
		}
	}
	return absent
}

// withKept adds to the points of in those of in.kept whose entity the documents
// on the broker have and the catalogue still names. Called after
// [Coordinator.loadPriorComponents].
func (c *Coordinator) withKept(in discoveryInput) []process.Point {
	c.mu.Lock()
	published := map[string]bool{}
	for _, comps := range c.priorComponents {
		for k := range comps {
			published[comps[k].UniqueID] = true
		}
	}
	c.mu.Unlock()
	out := slices.Clone(in.points)
	for i := range in.kept {
		p := in.kept[i]
		if e, ok := c.deps.Catalog.ByTopic(p.Topic); !ok || !e.IsEnabled() {
			continue
		}
		if published[c.deps.HASS.UniqueID(p, in.infos[p.DeviceID])] {
			out = append(out, p)
		}
	}
	return out
}

// keepSubDevices gives a device the gateway and the outdoor unit an earlier
// answer named when this one lacks them: their entities are keyed by them.
func (c *Coordinator) keepSubDevices(infos map[string]hass.DeviceInfo) {
	if c.lastDiscovery == nil {
		return
	}
	for id := range infos {
		info, before := infos[id], c.lastDiscovery.infos[id]
		if info.Gateway == nil {
			info.Gateway = before.Gateway
		}
		if info.Outdoor == nil {
			info.Outdoor = before.Outdoor
		}
		infos[id] = info
	}
}

// --- writes that did not arrive ----------------------------------------------

// passing reports whether a write that failed with err may succeed later.
func passing(err error) bool {
	if err == nil || errorsIsAny(err, client.ErrUnknownPoint, context.Canceled) {
		return false
	}
	if se, ok := errorsAsStatus(err); ok {
		return se.Status >= http.StatusInternalServerError ||
			se.Status == http.StatusUnauthorized || se.Status == http.StatusRequestTimeout
	}
	return true
}

// enqueue queues a write with the time it was asked for. It reports false when
// the queue is full.
func (c *Coordinator) enqueue(req writeReq) bool {
	req.at = c.deps.Clock()
	select {
	case c.writes <- req:
		return true
	default:
		return false
	}
}

// tooOld refuses a command that has waited longer than [commandMaxAge].
func (c *Coordinator) tooOld(req writeReq) bool {
	if req.at.IsZero() || c.deps.Clock().Sub(req.at) <= commandMaxAge {
		return false
	}
	c.rejectWriteErr("coordinator.write_too_old", req, errTooOld)
	return true
}

var errTooOld = errors.New("the command waited more than two minutes for the ones before it")

// scheduleFailed has the schedule engine make a write again that came from it.
func (c *Coordinator) scheduleFailed(req writeReq, err error) {
	if req.schedule == "" || !passing(err) {
		return
	}
	if eng := c.scheduleEngine(); eng != nil {
		eng.Failed(req.schedule)
	}
}

// noteManual ends the repetitions of a scheduled write once someone has set the
// same thing by hand.
func (c *Coordinator) noteManual(req writeReq) {
	eng := c.scheduleEngine()
	if eng == nil || req.schedule != "" {
		return
	}
	switch req.topic {
	case outdoorSilentTopic, econoTopic, demandTopic:
		c.mu.Lock()
		serial := c.outdoorSerial[req.deviceID]
		c.mu.Unlock()
		if serial != "" {
			eng.Manual(schedule.Target{OutdoorSerial: serial}.Key())
		}
	default:
		eng.Manual(schedule.Target{DeviceID: req.deviceID}.Key())
	}
}

// --- counters ----------------------------------------------------------------

// lowCount counts how often in a row a counter was reported below its highest
// value, and rising.
type lowCount struct {
	last int64
	n    int
}

// next is the value a lifetime counter shows after v was reported: the highest
// one, because an idle unit reports 0, until three rising values below it show
// that the counter has started again, as after a repair.
func (l *lowCount) next(held, v int64) int64 {
	switch {
	case v >= held:
		*l = lowCount{}
		return v
	case v <= 0:
		return held
	case l.n == 0 || v > l.last:
		l.n++
	case v < l.last:
		l.n = 1
	}
	l.last = v
	if l.n < 3 {
		return held
	}
	*l = lowCount{}
	return v
}
