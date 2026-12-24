// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	bridgeui "github.com/SukramJ/go-bridgeui"
	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
	"github.com/SukramJ/go-daikin2mqtt/internal/process"
)

// Onboarding offers the device actions of the diagnostics section: a
// device's management points and characteristics from the last cloud poll
// with what the bridge maps of each, and a learn recording of what the
// cloud reports while its user operates the unit. It satisfies
// go-bridgeui's Onboarding; the device is the ONECTA device id.
type Onboarding struct{ c *Coordinator }

// Onboarding returns the coordinator's device actions.
func (c *Coordinator) Onboarding() *Onboarding { return &Onboarding{c: c} }

func (o *Onboarding) device(id string) (model.Device, error) {
	d, ok := o.c.snapshot(id)
	if !ok {
		return model.Device{}, fmt.Errorf("%w: %s", bridgeui.ErrUnknownDevice, id)
	}
	return d, nil
}

// DeviceProfile reads the device's profile from the last cloud poll:
// every characteristic of every management point, its value and what the
// bridge makes of it. The catalog (characteristics.yaml) is the curation:
// a characteristic with an enabled entry that resolves becomes an entity;
// one with a disabled entry, or one that does not resolve, is skipped; one
// without an entry is unknown — daikin2mqtt-util catalog-check lists the
// same.
func (o *Onboarding) DeviceProfile(ctx context.Context, device string) (string, diagreport.DeviceProfile, error) {
	d, err := o.device(device)
	if err != nil {
		return "", diagreport.DeviceProfile{}, err
	}
	diagreport.FromContext(ctx).Identify("device", identifiers(d)...)
	resolved := map[string]bool{}
	points := process.ResolveAt([]model.Device{d}, o.c.deps.Catalog, o.c.deps.Clock())
	for i := range points {
		resolved[points[i].EmbeddedID+"/"+points[i].Entry.Match.Characteristic] = true
	}
	p := diagreport.DeviceProfile{Identity: []diagreport.Attr{{Key: "model", Value: d.Model}}}
	for _, mp := range d.ManagementPoints {
		p.Identity = append(p.Identity, diagreport.Attr{Key: "management_point", Value: mp.Type + " (" + mp.EmbeddedID + ")"})
		for _, name := range slices.Sorted(maps.Keys(mp.Characteristics)) {
			c := o.capability(mp, name, mp.Characteristics[name], resolved[mp.EmbeddedID+"/"+name])
			if c.Coverage == diagreport.CoverageCurated {
				p.Known = true
			}
			p.Capabilities = append(p.Capabilities, c)
		}
	}
	return d.Model, p, nil
}

// capability is one characteristic of a device profile.
func (o *Onboarding) capability(mp model.ManagementPoint, name string, ch model.Characteristic, resolved bool) diagreport.Capability {
	c := diagreport.Capability{
		Key:    mp.Type + "." + name,
		Access: "read",
		Range:  rangeOf(ch.MinValue, ch.MaxValue, ch.StepValue),
		Values: append([]string(nil), ch.Values...),
		Value:  compact(ch.Value),
	}
	if ch.Settable {
		c.Access = "readwrite"
	}
	entry, ok := o.c.deps.Catalog.Match(mp.Type, name)
	switch {
	case !ok:
		c.Coverage, c.Reason = diagreport.CoverageUnknown, "no catalog entry in characteristics.yaml"
		return c
	case !entry.IsEnabled():
		c.Coverage, c.Reason = diagreport.CoverageSkipped, "disabled in characteristics.yaml"
		return c
	case !resolved:
		c.Coverage, c.Reason = diagreport.CoverageSkipped, "catalog entry does not resolve on this device (value_path or {mode})"
		return c
	}
	c.Name, c.Unit = entry.Name, entry.Unit
	c.Coverage, c.Mapping = diagreport.CoverageCurated, "characteristics.yaml: "+entry.Topic
	if o.c.deps.HASS != nil && entry.Platform != "" {
		c.Entities = []diagreport.Entity{{Platform: entry.Platform, DeviceClass: entry.DeviceClass, Category: entry.Category}}
	}
	return c
}

// rangeOf renders ONECTA's bounds as "min..max/step".
func rangeOf(lo, hi, step *float64) string {
	if lo == nil && hi == nil && step == nil {
		return ""
	}
	num := func(v *float64) string {
		if v == nil {
			return ""
		}
		return strconv.FormatFloat(*v, 'g', -1, 64)
	}
	r := num(lo) + ".." + num(hi)
	if step != nil {
		r += "/" + num(step)
	}
	return r
}

// flatten is the device's characteristic values by key.
func flatten(d model.Device) map[string]string {
	out := map[string]string{}
	for _, mp := range d.ManagementPoints {
		for name, ch := range mp.Characteristics {
			out[mp.EmbeddedID+"/"+mp.Type+"."+name] = compact(ch.Value)
		}
	}
	return out
}

// Watch feeds the device's cloud polls into a learn recording: every
// value that differs from the one before as a change. It only listens: it
// polls nothing more, so its resolution is the poll interval, and it writes
// nothing.
func (o *Onboarding) Watch(_ context.Context, device string, rec *diagreport.Recorder) ([]diagreport.Attr, time.Duration, func(), error) {
	d, err := o.device(device)
	if err != nil {
		return nil, 0, nil, err
	}
	rec.SetModel(d.Model)
	rec.Identify("device", identifiers(d)...)
	last := flatten(d)
	baseline := make([]diagreport.Attr, 0, len(last))
	for _, k := range slices.Sorted(maps.Keys(last)) {
		baseline = append(baseline, diagreport.Attr{Key: k, Value: last[k]})
	}
	stop := o.c.diag.watch(device, func(next model.Device) {
		cur := flatten(next)
		for _, k := range slices.Sorted(maps.Keys(cur)) {
			if prev, seen := last[k]; !seen || prev != cur[k] {
				rec.Change(k, prev, cur[k])
			}
		}
		last = cur
	})
	return baseline, o.c.deps.Cfg.PollInterval(o.c.deps.Clock().Hour()), stop, nil
}
