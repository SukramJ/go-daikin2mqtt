// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package process

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/SukramJ/go-daikin2mqtt/internal/catalog"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/model"
)

// OtherModes returns the points, without a value, that [Resolve] skips because
// only another operation mode of the management point has them: the setpoint of a
// heat pump that ventilates. The first such mode, by name, gives the unit and the
// range.
func OtherModes(devices []model.Device, cat *catalog.Catalog) []Point {
	var points []Point
	for _, d := range devices {
		for _, mp := range d.ManagementPoints {
			mode := currentMode(mp)
			if mode == "" {
				continue
			}
			entries := cat.EntriesForType(mp.Type)
			for i := range entries {
				e := entries[i]
				char, ok := mp.Characteristics[e.Match.Characteristic]
				if !ok || !e.IsEnabled() {
					continue
				}
				before, after, ok := strings.Cut(e.ValuePath, "/{mode}/")
				if !ok {
					continue
				}
				if p, ok := otherMode(char.Value, splitPath(before), splitPath(after), mode); ok {
					p.DeviceID, p.EmbeddedID, p.MPType = d.ID, mp.EmbeddedID, mp.Type
					p.Topic, p.Entry, p.Settable = e.Topic, e, e.Settable
					if p.Unit == "" {
						p.Unit = e.Unit
					}
					points = append(points, p)
				}
			}
		}
	}
	return points
}

// otherMode finds the value below after in the first mode below before that has
// it, unless the current mode does.
func otherMode(value json.RawMessage, before, after []string, current string) (Point, bool) {
	for _, seg := range before {
		var ok bool
		if value, ok = objectField(value, seg); !ok {
			return Point{}, false
		}
	}
	var modes map[string]json.RawMessage
	if json.Unmarshal(value, &modes) != nil {
		return Point{}, false
	}
	if _, ok := navigate(modes[current], after); ok {
		return Point{}, false
	}
	for _, mode := range slices.Sorted(maps.Keys(modes)) {
		if w, ok := navigate(modes[mode], after); ok {
			return Point{Unit: w.Unit, Min: w.MinValue, Max: w.MaxValue, Step: w.StepValue}, true
		}
	}
	return Point{}, false
}
