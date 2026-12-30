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

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	return loc
}

// runNight evaluates eight hours from 22:00 on the given day and returns what
// was applied, as "<UTC weekday hh:mm> <action>": once with the engine's own
// timer only, once with an evaluation every ten minutes as polls cause it.
func runNight(t *testing.T, doc *Document, loc *time.Location, y int, m time.Month, d int) (timer, polls []string) {
	t.Helper()
	for _, polled := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			start := time.Date(y, m, d, 22, 0, 0, 0, loc)
			e, applier, _ := testEngine(t, doc, start)
			e.loc = loc
			log := &timedApplier{stubApplier: applier}
			e.applier = log
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { _ = e.Run(ctx); close(done) }()
			for range 8 * 6 {
				time.Sleep(10 * time.Minute)
				if polled {
					e.Wake()
				}
			}
			cancel()
			<-done
			if polled {
				polls = log.at
			} else {
				timer = log.at
			}
		})
	}
	return timer, polls
}

// TestClockChangeNights: a switch point in the hour the clock skips is written
// when the clock jumps, one in the hour it repeats the first time only.
func TestClockChangeNights(t *testing.T) {
	loc := zone(t, "Europe/Berlin")
	handBack := onEndDoc(onBlock("all", "00:00", "24:00", 18, weekdays...))
	handBack.Schedules = append(handBack.Schedules, sched("hi", 10, []string{"dev-1"}, onBlock("warm", "01:00", "02:30", 24, "sun")))
	for _, tc := range []struct {
		name           string
		doc            *Document
		march, october []string
	}{
		{
			"switch-off at 02:30", onEndDoc(endingOff(onBlock("n", "22:00", "02:30", 21, "sat"))),
			[]string{"Sat 21:00 heat 21", "Sun 01:00 off"},
			[]string{"Sat 20:00 heat 21", "Sun 00:30 off"},
		},
		{
			"block start at 02:30", onEndDoc(onBlock("n", "02:30", "05:00", 21, "sun")),
			[]string{"Sun 01:00 heat 21"},
			[]string{"Sun 00:30 heat 21"},
		},
		{
			"block start at 02:00", onEndDoc(onBlock("n", "02:00", "05:00", 21, "sun")),
			[]string{"Sun 01:00 heat 21"},
			[]string{"Sun 00:00 heat 21"},
		},
		{
			"hand-back at 02:30", handBack,
			[]string{"Sat 21:00 heat 18", "Sun 00:00 heat 24", "Sun 01:00 heat 18"},
			[]string{"Sat 20:00 heat 18", "Sat 23:00 heat 24", "Sun 00:30 heat 18"},
		},
		{
			"block 02:00 to 02:30", onEndDoc(endingOff(onBlock("n", "02:00", "02:30", 21, "sun"))),
			nil,
			[]string{"Sun 00:00 heat 21", "Sun 00:30 off"},
		},
		{
			"block 02:30 to 03:00", onEndDoc(endingOff(onBlock("n", "02:30", "03:00", 21, "sun"))),
			nil,
			[]string{"Sun 00:30 heat 21", "Sun 02:00 off"},
		},
		{
			"block 02:00 to 02:30 after another", onEndDoc(onBlock("a", "22:00", "02:00", 19, "sat"), endingOff(onBlock("n", "02:00", "02:30", 21, "sun"))),
			[]string{"Sat 21:00 heat 19", "Sun 01:00 off"},
			[]string{"Sat 20:00 heat 19", "Sun 00:00 heat 21", "Sun 00:30 off"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The whole-day block of the hand-back began at 00:00, so at 22:00 it
			// is only recorded.
			want := func(all []string) []string {
				if tc.doc == handBack {
					return all[1:]
				}
				return all
			}
			timer, polls := runNight(t, tc.doc, loc, 2026, time.March, 28)
			if w := want(tc.march); !slices.Equal(timer, w) || !slices.Equal(polls, w) {
				t.Errorf("March: timer %q, polls %q, want %q", timer, polls, w)
			}
			timer, polls = runNight(t, tc.doc, loc, 2026, time.October, 24)
			if w := want(tc.october); !slices.Equal(timer, w) || !slices.Equal(polls, w) {
				t.Errorf("October: timer %q, polls %q, want %q", timer, polls, w)
			}
		})
	}
}

// TestRestartAfterTheClockJumped: the catch-up window of a skipped switch
// point counts from the jump.
func TestRestartAfterTheClockJumped(t *testing.T) {
	loc := zone(t, "Europe/Berlin")
	for _, tc := range []struct{ minute, want int }{{20, 1}, {31, 0}} {
		synctest.Test(t, func(t *testing.T) {
			e, applier, _ := testEngine(t, onEndDoc(onBlock("n", "02:30", "05:00", 21, "sun")),
				time.Date(2026, 3, 29, 3, tc.minute, 0, 0, loc))
			e.loc = loc
			e.Evaluate(context.Background())
			if applier.n() != tc.want {
				t.Errorf("restart at 03:%d: %d writes, want %d", tc.minute, applier.n(), tc.want)
			}
		})
	}
}

// TestSlotsWithinAClockChange covers zones that change by half an hour and at
// midnight, where time.Date leaves the requested day.
func TestSlotsWithinAClockChange(t *testing.T) {
	for _, tc := range []struct {
		zone, now string // now in UTC
		slot      int    // the slot in force
		start     int    // the slot asked for
		since     time.Duration
	}{
		{"Europe/Berlin", "2026-10-25T00:45:00Z", slot(6, "02:30"), slot(6, "02:30"), 15 * time.Minute},
		{"Europe/Berlin", "2026-10-25T01:10:00Z", slot(6, "02:30"), slot(6, "02:30"), 40 * time.Minute},
		{"Europe/Berlin", "2026-10-25T02:00:00Z", slot(6, "03:00"), slot(6, "03:00"), 0},
		{"Europe/Berlin", "2026-03-29T01:00:00Z", slot(6, "03:00"), slot(6, "02:00"), 0},
		// 02:00 becomes 02:30 on 2026-10-04 and 01:30 on 2026-04-05.
		{"Australia/Lord_Howe", "2026-10-03T15:35:00Z", slot(6, "02:30"), slot(6, "02:00"), 5 * time.Minute},
		{"Australia/Lord_Howe", "2026-04-04T15:10:00Z", slot(6, "01:30"), slot(6, "01:30"), 40 * time.Minute},
		// 00:00 becomes 01:00 on 2026-09-06.
		{"America/Santiago", "2026-09-06T04:10:00Z", slot(6, "01:00"), slot(6, "00:00"), 10 * time.Minute},
		// 24:00 becomes 23:00 on 2026-04-04.
		{"America/Santiago", "2026-04-05T03:10:00Z", slot(5, "23:30"), slot(5, "23:00"), 70 * time.Minute},
	} {
		loc := zone(t, tc.zone)
		now, err := time.Parse(time.RFC3339, tc.now)
		if err != nil {
			t.Fatal(err)
		}
		now = now.In(loc)
		if got := SlotAt(now); got != tc.slot {
			t.Errorf("%s: SlotAt(%s) = %d, want %d", tc.zone, now, got, tc.slot)
		}
		if got := now.Sub(SlotStartBefore(tc.start, now, loc)); got != tc.since {
			t.Errorf("%s: at %s slot %d began %s ago, want %s", tc.zone, now, tc.start, got, tc.since)
		}
	}
}
