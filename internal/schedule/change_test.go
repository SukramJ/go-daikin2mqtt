// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package schedule

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

// TestAChangeNeverSwitchesOffForAPassedEnd: the end of a block switches off
// only when it was due before the document changed; the next end does again.
func TestAChangeNeverSwitchesOffForAPassedEnd(t *testing.T) {
	block := onBlock("m", "08:00", "10:00", 21, "mon", "tue")
	replace := func(change func(*Document)) func(*testing.T, *Engine) {
		return func(t *testing.T, e *Engine) {
			t.Helper()
			next := e.Document()
			change(next)
			if _, err := e.Replace(next, -1); err != nil {
				t.Fatal(err)
			}
		}
	}
	enable := func(t *testing.T, e *Engine) {
		t.Helper()
		if err := e.SetEnabled("s", true); err != nil {
			t.Fatal(err)
		}
	}
	disabled := onEndDoc(endingOff(block))
	disabled.Schedules[0].Enabled = false
	covered := onEndDoc(endingOff(block))
	covered.Schedules = append(covered.Schedules, sched("hi", 5, []string{"dev-1"}, onBlock("h", "09:00", "12:00", 25, "mon")))

	for _, tc := range []struct {
		name   string
		doc    *Document
		change func(*testing.T, *Engine)
		before []string // applied until the change at 10:10
	}{
		{"enabled", disabled, enable, nil},
		{"created", NewDocument(), replace(func(d *Document) { d.Schedules = onEndDoc(endingOff(block)).Schedules }), nil},
		{
			"on_end added", onEndDoc(block), replace(func(d *Document) { d.Schedules[0].Blocks[0].OnEnd = EndOff }),
			[]string{"Mon 08:00 heat 21"},
		},
		{
			"end moved into the past", onEndDoc(endingOff(onBlock("m", "08:00", "11:00", 21, "mon", "tue"))),
			replace(func(d *Document) { d.Schedules[0].Blocks[0].End = "10:00" }),
			[]string{"Mon 08:00 heat 21"},
		},
		{
			"covering schedule deleted", covered, func(t *testing.T, e *Engine) {
				t.Helper()
				if err := e.Delete("hi"); err != nil {
					t.Fatal(err)
				}
			},
			[]string{"Mon 08:00 heat 21", "Mon 09:00 heat 25"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, applier, _ := testEngine(t, tc.doc, monday(8, 0))
				log := &timedApplier{stubApplier: applier}
				e.applier = log
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { _ = e.Run(ctx); close(done) }()
				setNow(t, monday(10, 10))
				tc.change(t, e)
				setNow(t, monday(10, 15))
				e.Wake() // as a poll does
				replace(func(d *Document) { d.Schedules[0].Name = "Renamed" })(t, e)
				setNow(t, monday(20, 0))
				synctest.Wait()
				if got := log.applied(); !slices.Equal(got, tc.before) {
					t.Errorf("applied %q, want %q", got, tc.before)
				}
				setNow(t, monday(24+20, 0))
				synctest.Wait()
				want := append(slices.Clone(tc.before), "Tue 08:00 heat 21", "Tue 10:00 off")
				if got := log.applied(); !slices.Equal(got, want) {
					t.Errorf("a day later applied %q, want %q", got, want)
				}
				cancel()
				<-done
			})
		})
	}
}

// TestAnEndThatWasDueOutlivesAChange: a switch-off that could not be written
// yet is still written when the document is saved in between.
func TestAnEndThatWasDueOutlivesAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, applier, _ := testEngine(t, onEndDoc(endingOff(onBlock("m", "08:00", "10:00", 21, "mon"))), monday(10, 0))
		applier.setErr(errors.New("queue full"))
		e.Evaluate(context.Background())
		setNow(t, monday(10, 5))
		next := e.Document()
		next.Schedules[0].Name = "Renamed"
		if _, err := e.Replace(next, -1); err != nil {
			t.Fatal(err)
		}
		applier.setErr(nil)
		e.Evaluate(context.Background())
		if applier.n() != 1 || applier.last().action.Power != PowerOff {
			t.Errorf("%d writes, last %+v; want the switch-off", applier.n(), applier.last())
		}
	})
}
