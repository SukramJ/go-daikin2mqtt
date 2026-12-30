// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
	"github.com/SukramJ/go-daikin2mqtt/internal/diag"
	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
)

// commandFollow is how long a command report stays open after the
// refusal, so the log of the moments after it reaches it. A test shortens
// it.
var commandFollow = 3 * time.Second

// commandHistory is the log before the refusal a command report starts
// with: the dispatch of the command.
const commandHistory = 30 * time.Second

// rateLimiter is the cloud client's rate-limit snapshot, when it has one.
type rateLimiter interface {
	RateLimit() client.RateLimit
}

// diagState is the coordinator's part of the reports: the attempts, the
// open command reports, the last cloud snapshot and the learn recordings'
// watchers.
type diagState struct {
	cloud  *diag.Attempts
	faikin *diag.Attempts

	mu sync.Mutex
	// commandOpen holds the devices with an open command report.
	commandOpen map[string]bool
	// devices is the last parsed cloud snapshot, per device id.
	devices   map[string]model.Device
	watchers  map[string]map[int]func(model.Device)
	nextWatch int
}

// newDiagState builds the attempts over reports (nil records nothing). A
// poll's failure is a report at the cloudFailThreshold-th in a row, as it
// takes the level down; a dead token and a spent quota at once.
// identify names the home in every report.
func newDiagState(reports *diagreport.Store, identify func(*diagreport.Recorder)) diagState {
	return diagState{
		cloud: &diag.Attempts{Store: reports, FailAfter: cloudFailThreshold, Identify: identify, Immediate: func(err error) bool {
			return errorsIsAny(err, auth.ErrReauthRequired, client.ErrRateLimited)
		}},
		faikin: &diag.Attempts{Store: reports, FailAfter: 1, Identify: identify},
	}
}

// rateAttrs is the client's rate-limit snapshot as step attributes.
func (c *Coordinator) rateAttrs() []diagreport.Attr {
	rl, ok := c.deps.Client.(rateLimiter)
	if !ok {
		return nil
	}
	s := rl.RateLimit()
	if s.Updated.IsZero() {
		return nil
	}
	out := []diagreport.Attr{
		{Key: "ratelimit_remaining_minute", Value: strconv.Itoa(s.RemainingMinute) + "/" + strconv.Itoa(s.LimitMinute)},
		{Key: "ratelimit_remaining_day", Value: strconv.Itoa(s.RemainingDay) + "/" + strconv.Itoa(s.LimitDay)},
	}
	if s.RetryAfter > 0 {
		out = append(out, diagreport.Attr{Key: "retry_after", Value: (time.Duration(s.RetryAfter) * time.Second).String()})
	}
	return out
}

// noteSnapshot keeps the parsed devices for the profiles and feeds the
// learn recordings.
func (c *Coordinator) noteSnapshot(devices []model.Device) {
	c.diag.mu.Lock()
	if c.diag.devices == nil {
		c.diag.devices = map[string]model.Device{}
	}
	fns := map[string][]func(model.Device){}
	for _, d := range devices {
		c.diag.devices[d.ID] = d
		for _, fn := range c.diag.watchers[d.ID] {
			fns[d.ID] = append(fns[d.ID], fn)
		}
	}
	c.diag.mu.Unlock()
	for _, d := range devices {
		for _, fn := range fns[d.ID] {
			fn(d)
		}
	}
}

// snapshot returns the device's last parsed cloud state.
func (c *Coordinator) snapshot(id string) (model.Device, bool) {
	c.diag.mu.Lock()
	defer c.diag.mu.Unlock()
	d, ok := c.diag.devices[id]
	return d, ok
}

// watch registers fn for every cloud snapshot of the device and returns
// the func that removes it.
func (s *diagState) watch(id string, fn func(model.Device)) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchers == nil {
		s.watchers = map[string]map[int]func(model.Device){}
	}
	if s.watchers[id] == nil {
		s.watchers[id] = map[int]func(model.Device){}
	}
	s.nextWatch++
	n := s.nextWatch
	s.watchers[id][n] = fn
	return func() {
		s.mu.Lock()
		delete(s.watchers[id], n)
		s.mu.Unlock()
	}
}

// identifiers are the device's identifying values in the snapshot: its id,
// names, serial numbers, addresses and Wi-Fi network — what the public variant
// hashes.
func identifiers(d model.Device) []string {
	ids := []string{d.ID}
	for _, mp := range d.ManagementPoints {
		for name, ch := range mp.Characteristics {
			if !identifying(name) {
				continue
			}
			if s, ok := ch.String(); ok && s != "" {
				ids = append(ids, s)
			}
		}
	}
	return ids
}

// identifying reports whether a characteristic's value identifies the device or
// the home. Whatever carries a network's name counts, however it is called.
func identifying(characteristic string) bool {
	switch characteristic {
	case "name", "serialNumber", "macAddress", "ipAddress":
		return true
	}
	return strings.Contains(strings.ToLower(characteristic), "ssid")
}

// identifyHome names in rec what identifies this installation: the machine, the
// configuration and every device of the last cloud snapshot, because the log of
// one device's report may name another.
func (c *Coordinator) identifyHome(rec *diagreport.Recorder) {
	diag.IdentifyConfig(rec, c.deps.Cfg)
	c.diag.mu.Lock()
	ids := make([]string, 0, len(c.diag.devices))
	for _, d := range c.diag.devices {
		ids = append(ids, identifiers(d)...)
	}
	c.diag.mu.Unlock()
	rec.Identify("device", ids...)
}

// identify names the home and the device in rec, also when no snapshot is
// known yet.
func (c *Coordinator) identify(rec *diagreport.Recorder, id string) {
	c.identifyHome(rec)
	rec.Identify("device", id)
}

// modelOf names a device's product type for the reports.
func (c *Coordinator) modelOf(id string) string {
	if d, ok := c.snapshot(id); ok {
		return d.Model
	}
	return ""
}

// faikinState records a Faikin state document as an attempt of its device:
// the module's Last Will is a failure, an AC document a success or, with
// the serial link down, a failure. A heartbeat without AC fields says
// nothing about the unit and is no attempt.
func (c *Coordinator) faikinState(deviceID string, st *faikin.State) {
	var err error
	switch {
	case !st.HasAC && st.Up != nil && !*st.Up:
		err = diag.ErrFaikinGone
	case !st.HasAC:
		return
	case !st.Online:
		err = diag.ErrFaikinUnitOffline
	}
	host, _ := c.localHost(deviceID)
	ids := []string{deviceID}
	if host != "" {
		ids = append(ids, host)
	}
	c.diag.faikin.Attempt(diag.Attempt{
		Subject: deviceID, Model: c.modelOf(deviceID), Step: diag.StepFaikinState, Identifiers: ids,
	})(err)
}

// faikinEvents are the refusals whose error is the Faikin path's.
var faikinEvents = map[string]bool{
	"coordinator.local_fan_failed":      true,
	"coordinator.local_swing_failed":    true,
	"coordinator.faikin_restart_failed": true,
}

// reportCommand records a refused or failed set: the request, the typed
// cause, the characteristic as the last cloud snapshot has it and the log
// in between. One report per device at a time.
func (c *Coordinator) reportCommand(event string, req writeReq, err error) {
	if c.deps.Reports == nil || err == nil {
		return
	}
	if faikinEvents[event] && !errorsIsAny(err, diag.ErrFaikinWrite) {
		err = diag.FaikinWrite(err)
	}
	c.diag.mu.Lock()
	if c.diag.commandOpen[req.deviceID] {
		c.diag.mu.Unlock()
		return
	}
	if c.diag.commandOpen == nil {
		c.diag.commandOpen = map[string]bool{}
	}
	c.diag.commandOpen[req.deviceID] = true
	c.diag.mu.Unlock()

	rec := c.deps.Reports.Begin(diagreport.KindCommand, diagreport.Begin{
		Subject: req.deviceID, Model: c.modelOf(req.deviceID), Trigger: "set", History: commandHistory, KeepLog: true,
	})
	c.identify(rec, req.deviceID)
	attrs := []diagreport.Attr{
		{Key: "topic", Value: c.setTopic(req)},
		{Key: "payload", Value: req.payload},
		{Key: "event", Value: event},
		{Key: "path", Value: c.writePath(req)},
	}
	if se, ok := errorsAsStatus(err); ok && se.Method == http.MethodPatch && se.Body != "" {
		attrs = append(attrs, diagreport.Attr{Key: "response", Value: se.Body})
	}
	st := rec.Step(diag.StepSet, append(attrs, c.rateAttrs()...)...)
	st.End(err)
	go func() {
		time.Sleep(commandFollow)
		if s, ok := c.readback(req); ok {
			rec.Section(s)
		}
		rec.Finish(err)
		c.diag.mu.Lock()
		delete(c.diag.commandOpen, req.deviceID)
		c.diag.mu.Unlock()
	}()
}

// writePath names where the write goes: the local Faikin module or the
// cloud.
func (c *Coordinator) writePath(req writeReq) string {
	if c.localServes(req.deviceID, req.embeddedID) {
		return "faikin (cloud for what the module cannot set)"
	}
	return "cloud"
}

// readback is the characteristic a command named as the last cloud
// snapshot has it: what ONECTA reported, not what the unit physically did.
// The bridge polls again only SCAN_IGNORE after a PATCH, so the snapshot may
// still show the value from before the command.
func (c *Coordinator) readback(req writeReq) (diagreport.Section, bool) {
	entry, ok := c.deps.Catalog.ByTopic(req.topic)
	if !ok {
		return diagreport.Section{}, false
	}
	d, ok := c.snapshot(req.deviceID)
	if !ok {
		return diagreport.Section{}, false
	}
	for _, mp := range d.ManagementPoints {
		if mp.EmbeddedID != req.embeddedID {
			continue
		}
		ch, ok := mp.Characteristics[entry.Match.Characteristic]
		if !ok {
			return diagreport.Section{}, false
		}
		return diagreport.Section{
			Source: "onecta", Title: "Characteristic in the last cloud snapshot",
			Attrs: []diagreport.Attr{
				{Key: "characteristic", Value: entry.Match.Characteristic},
				{Key: "management_point", Value: mp.Type},
				{Key: "settable", Value: strconv.FormatBool(ch.Settable)},
				{Key: "value", Value: compact(ch.Value)},
			},
			Text: "The characteristic as the last cloud poll reported it. It says what ONECTA reported, not what the unit physically did; the bridge polls again only SCAN_IGNORE after a change, so it may still show the value from before.",
		}, true
	}
	return diagreport.Section{}, false
}

// compact renders a raw JSON value on one line.
func compact(raw []byte) string {
	return strings.Join(strings.Fields(string(raw)), " ")
}

func errorsIsAny(err error, targets ...error) bool {
	for _, t := range targets {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}

func errorsAsStatus(err error) (*client.StatusError, bool) {
	return errors.AsType[*client.StatusError](err)
}
