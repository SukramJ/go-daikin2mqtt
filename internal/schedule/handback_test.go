// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package schedule

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// run lets the engine run from from to to and returns what it applied, as
// "<weekday hh:mm> <hvac payload> <setpoint>".
func run(t *testing.T, doc *Document, from, to time.Time) []string {
	t.Helper()
	e, applier, _ := testEngine(t, doc, from)
	log := &timedApplier{stubApplier: applier}
	e.applier = log
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.Run(ctx); close(done) }()
	setNow(t, to)
	cancel()
	<-done
	return log.at
}

type timedApplier struct {
	*stubApplier
	at []string
}

func (a *timedApplier) ApplySchedule(ctx context.Context, target Target, act Action) error {
	line := time.Now().UTC().Format("Mon 15:04") + " " + act.HVACPayload()
	if act.Setpoint != nil {
		line += " " + act.SetpointPayload()
	}
	a.mu.Lock()
	a.at = append(a.at, line)
	a.mu.Unlock()
	return a.stubApplier.ApplySchedule(ctx, target, act)
}

// applied returns what was applied so far.
func (a *timedApplier) applied() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.at)
}

// layered is a base programme around the clock with an override on Monday
// from 08:00 to 10:00.
func layered() *Document {
	return &Document{Version: SchemaVersion, Schedules: []Schedule{
		sched("base", 0, []string{"dev-1"}, onBlock("all", "00:00", "24:00", 18, weekdays...)),
		sched("override", 10, []string{"dev-1"}, onBlock("warm", "08:00", "10:00", 24, "mon")),
	}}
}

var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// TestTheProgrammeBelowComesBack: when an override ends, the block below it is
// written, however long ago that block itself began.
func TestTheProgrammeBelowComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got := run(t, layered(), monday(0, 0), monday(47, 0))
		if want := []string{"Mon 00:00 heat 18", "Mon 08:00 heat 24", "Mon 10:00 heat 18"}; !slices.Equal(got, want) {
			t.Errorf("applied %q, want %q", got, want)
		}
	})
}

// TestTheHandBackHasTheCatchUpRule: a restart soon after the override's end
// still writes the base block, one hours later leaves the unit alone.
func TestTheHandBackHasTheCatchUpRule(t *testing.T) {
	for _, tc := range []struct {
		at   time.Time
		want int
	}{{monday(10, 20), 1}, {monday(14, 0), 0}} {
		synctest.Test(t, func(t *testing.T) {
			if got := run(t, layered(), tc.at, tc.at.Add(time.Hour)); len(got) != tc.want {
				t.Errorf("restart at %s applied %q, want %d writes", tc.at.Format("15:04"), got, tc.want)
			}
		})
	}
}

// TestRunStart covers the ring's cases, the week's seam and an unbroken week
// included.
func TestRunStart(t *testing.T) {
	whole := &Document{Schedules: []Schedule{sched("s", 0, []string{"dev-1"}, onBlock("a", "00:00", "24:00", 18, "mon"))}}
	night := &Document{Schedules: []Schedule{sched("s", 0, []string{"dev-1"}, onBlock("n", "23:00", "05:00", 18, "sun"))}}
	for _, tc := range []struct {
		name     string
		doc      *Document
		at, want int
	}{
		{"after an override", layered(), 47, 20},
		{"a daily block starts anew", layered(), 50, 48},
		{"a gap", whole, 100, 48},
		{"across the week's seam", night, 3, 334},
		{"a gap across the seam", &Document{Schedules: []Schedule{sched("s", 0, []string{"dev-1"}, onBlock("a", "10:00", "12:00", 18, "wed"))}}, 0, 2*48 + 24},
		{"an empty week", &Document{}, 5, 5},
	} {
		if got := Resolve(tc.doc, "dev-1").RunStart(tc.at); got != tc.want {
			t.Errorf("%s: RunStart(%d) = %d, want %d", tc.name, tc.at, got, tc.want)
		}
	}
}
