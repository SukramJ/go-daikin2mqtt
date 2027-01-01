// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package schedule

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// TestEngineSeesACorrectedClock: a computer without a battery clock starts
// hours behind, and the time is set while nothing wakes the engine. The block is
// carried out at its time by the corrected clock.
func TestEngineSeesACorrectedClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, applier, _ := testEngine(t, weekdayDoc(), monday(6, 0).Add(-9*time.Hour))
		var ahead atomic.Int64
		e.now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = e.Run(ctx) }()
		synctest.Wait()

		ahead.Store(int64(9*time.Hour - 30*time.Second)) // it is 05:59:30 in fact
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if applier.n() != 1 {
			t.Errorf("applications = %d two minutes later, want the 06:00 block once", applier.n())
		}
	})
}

// TestEngineRepeatsAFailedWrite: the cloud is away at the switch point. The
// block is written again within the catch-up window, and no longer.
func TestEngineRepeatsAFailedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, applier, _ := testEngine(t, weekdayDoc(), monday(6, 0))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = e.Run(ctx) }()
		synctest.Wait()
		if applier.n() != 1 {
			t.Fatalf("applications = %d at the start of the block", applier.n())
		}
		e.Failed("dev-1")
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		if applier.n() != 2 {
			t.Fatalf("applications = %d six minutes after a failure, want a second", applier.n())
		}
		time.Sleep(20 * time.Minute) // 06:26, this one arrived
		synctest.Wait()
		if applier.n() != 2 {
			t.Errorf("applications = %d, a write that arrived was repeated", applier.n())
		}
		time.Sleep(3 * time.Minute)
		e.Failed("dev-1")
		time.Sleep(time.Hour)
		synctest.Wait()
		if applier.n() != 2 {
			t.Errorf("applications = %d, written outside the catch-up window", applier.n())
		}
	})
}

// TestEngineLeavesAManualCommandAlone: after a failed write someone has set the
// unit by hand.
func TestEngineLeavesAManualCommandAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, applier, _ := testEngine(t, weekdayDoc(), monday(6, 0))
		e.Evaluate(context.Background())
		e.Failed("dev-1")
		e.Manual("dev-1")
		time.Sleep(6 * time.Minute)
		e.Evaluate(context.Background())
		if applier.n() != 1 {
			t.Errorf("applications = %d, the schedule overwrote a manual command", applier.n())
		}
	})
}

// TestAFailedWriteEndsWithItsSchedule: nothing is left to repeat once the
// schedule is gone or its block has ended. Bite: forget it in applyDue only.
func TestAFailedWriteEndsWithItsSchedule(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *Engine){
		"schedule deleted": func(t *testing.T, e *Engine) {
			t.Helper()
			if err := e.Delete(e.Document().Schedules[0].ID); err != nil {
				t.Fatal(err)
			}
		},
		"block over": func(*testing.T, *Engine) { time.Sleep(20 * time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, _, _ := testEngine(t, weekdayDoc(), monday(6, 0))
				e.Evaluate(context.Background())
				e.Failed("dev-1")
				end(t, e)
				time.Sleep(6 * time.Minute)
				e.Evaluate(context.Background())
				if e.retryDue() {
					t.Error("a write is still to be repeated, and the engine runs every minute for it")
				}
			})
		})
	}
}
