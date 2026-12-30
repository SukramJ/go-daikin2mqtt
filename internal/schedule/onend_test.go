// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package schedule

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func endingOff(b Block) Block {
	b.OnEnd = EndOff
	return b
}

func onEndDoc(blocks ...Block) *Document {
	return &Document{Version: SchemaVersion, Schedules: []Schedule{sched("s", 0, []string{"dev-1"}, blocks...)}}
}

// TestSwitchOffAtTheBlocksEnd: a block with "at block end: switch off" does so
// once, when no other block takes over, and under the catch-up rule.
func TestSwitchOffAtTheBlocksEnd(t *testing.T) {
	morning := endingOff(onBlock("m", "08:00", "10:00", 21, "mon"))
	handedOver := onEndDoc(morning)
	handedOver.Schedules = append(handedOver.Schedules, sched("base", -1, []string{"dev-1"}, onBlock("b", "06:00", "12:00", 18, "mon")))
	for _, tc := range []struct {
		name     string
		doc      *Document
		from, to time.Time
		want     []string
	}{
		{"at the end", onEndDoc(morning), monday(8, 0), monday(20, 0), []string{"Mon 08:00 heat 21", "Mon 10:00 off"}},
		{"without the option", onEndDoc(onBlock("m", "08:00", "10:00", 21, "mon")), monday(8, 0), monday(20, 0), []string{"Mon 08:00 heat 21"}},
		{
			"another block follows", onEndDoc(morning, onBlock("n", "10:00", "12:00", 19, "mon")), monday(8, 0), monday(20, 0),
			[]string{"Mon 08:00 heat 21", "Mon 10:00 heat 19"},
		},
		{"a block below takes over", handedOver, monday(8, 0), monday(20, 0), []string{"Mon 08:00 heat 21", "Mon 10:00 heat 18"}},
		{"restart soon after the end", onEndDoc(morning), monday(10, 20), monday(20, 0), []string{"Mon 10:20 off"}},
		{"restart long after the end", onEndDoc(morning), monday(14, 0), monday(20, 0), nil},
		{
			"an off block after the gap is written", onEndDoc(morning, Block{ID: "off", Days: []string{"mon"}, Start: "11:00", End: "12:00", Action: Action{Power: PowerOff}}),
			monday(8, 0), monday(20, 0),
			[]string{"Mon 08:00 heat 21", "Mon 10:00 off", "Mon 11:00 off"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if got := run(t, tc.doc, tc.from, tc.to); !slices.Equal(got, tc.want) {
					t.Errorf("applied %q, want %q", got, tc.want)
				}
			})
		})
	}
}

// TestSwitchOffIsWrittenOnceAndRetried: further evaluations in the gap leave
// the unit alone, a failed write is tried again, and the target is the
// schedule's.
func TestSwitchOffIsWrittenOnceAndRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doc := onEndDoc(endingOff(onBlock("m", "08:00", "10:00", 21, "mon")))
		doc.Schedules[0].Targets[0].EmbeddedID = "zone2"
		e, applier, _ := testEngine(t, doc, monday(10, 0))
		applier.setErr(errors.New("queue full"))
		e.Evaluate(context.Background())
		applier.setErr(nil)
		for _, at := range []time.Time{monday(10, 5), monday(10, 10), monday(10, 40), monday(15, 0)} {
			setNow(t, at)
			e.Evaluate(context.Background())
		}
		if applier.n() != 1 || applier.last().target.EmbeddedID != "zone2" {
			t.Errorf("%d switch-offs, last to %+v; want one to zone2", applier.n(), applier.last().target)
		}
	})
}

// TestAnOutdoorBlockHasNothingToSwitchOff: an outdoor unit's settings have no
// power, so on_end writes nothing there.
func TestAnOutdoorBlockHasNothingToSwitchOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		on := true
		doc := &Document{Version: SchemaVersion, Schedules: []Schedule{{
			ID: "o", Name: "o", Type: TypeOutdoor, Enabled: true, Targets: []Target{{OutdoorSerial: "OD1"}},
			Blocks: []Block{{ID: "b", Days: []string{"mon"}, Start: "08:00", End: "10:00", OnEnd: EndOff, Action: Action{OutdoorSilent: &on}}},
		}}}
		if got := run(t, doc, monday(8, 0), monday(20, 0)); len(got) != 1 {
			t.Errorf("applied %q, want the block's start only", got)
		}
	})
}
