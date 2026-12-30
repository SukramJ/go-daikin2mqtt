// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package schedule

import (
	"sort"
	"time"
)

// Claim is a block's hold on one slot of the week ring, carrying enough
// context to explain (in the UI and the status sensor) which schedule won.
type Claim struct {
	ScheduleID   string
	ScheduleName string
	BlockID      string
	Label        string
	Priority     int
	Action       Action
	OnEnd        EndAction
	// Start is the ring index the winning block started at, and Age how many
	// slots ago that was. Age breaks ties between equal priorities: the block
	// that started later is the more recent instruction.
	Start int
	Age   int
}

// Key identifies the winning block. Two adjacent slots with the same key
// belong to the same effective block, so a key change is a switch point.
func (c *Claim) Key() string {
	if c == nil {
		return ""
	}
	return c.ScheduleID + "/" + c.BlockID
}

// Week is the resolved week: one winning claim per 30-minute slot, nil where
// no block applies (a gap means "no intervention").
type Week [SlotsPerWeek]*Claim

// Resolve resolves the whole week for one target (an indoor device id or an
// outdoor key, see [Target.Key]): for every slot the claim of the enabled
// schedule with the highest priority (ties go to the block that started later).
func Resolve(d *Document, targetKey string) *Week {
	var w Week
	if d == nil {
		return &w
	}
	for i := range d.Schedules {
		s := &d.Schedules[i]
		if !s.Enabled || !s.Applies(targetKey) {
			continue
		}
		for j := range s.Blocks {
			claimBlock(&w, s, &s.Blocks[j])
		}
	}
	return &w
}

// claimBlock lets one block stake its claim on every slot it covers.
func claimBlock(w *Week, s *Schedule, b *Block) {
	dur := b.Duration()
	start := b.StartMinute()
	for _, day := range b.Days {
		di, ok := dayIndex(day)
		if !ok {
			continue
		}
		first := di*SlotsPerDay + start/SlotMinutes
		for n := range dur / SlotMinutes {
			slot := (first + n) % SlotsPerWeek
			cand := &Claim{
				ScheduleID:   s.ID,
				ScheduleName: s.Name,
				BlockID:      b.ID,
				Label:        b.Label,
				Priority:     s.Priority,
				Action:       b.Action,
				OnEnd:        b.OnEnd,
				Start:        first % SlotsPerWeek,
				Age:          n,
			}
			if beats(cand, w[slot]) {
				w[slot] = cand
			}
		}
	}
}

// beats reports whether cand wins the slot over cur. Higher priority always
// wins; at equal priority the block that started more recently (smaller Age)
// wins, which is what "last instruction wins" means on a ring.
func beats(cand, cur *Claim) bool {
	switch {
	case cur == nil:
		return true
	case cand.Priority != cur.Priority:
		return cand.Priority > cur.Priority
	default:
		return cand.Age < cur.Age
	}
}

// At returns the claim covering a slot index (nil in a gap).
func (w *Week) At(slot int) *Claim {
	if w == nil {
		return nil
	}
	return w[w.slot(slot)]
}

// NextChange returns the number of slots from `from` to the next slot whose
// winner differs, and that slot's index. ok is false when the whole week
// resolves to the same block (or to nothing), i.e. there is no switch point.
func (w *Week) NextChange(from int) (slot, ahead int, ok bool) {
	if w == nil {
		return 0, 0, false
	}
	cur := w.At(from).Key()
	for n := 1; n <= SlotsPerWeek; n++ {
		s := (from + n) % SlotsPerWeek
		if w.At(s).Key() != cur {
			return s, n, true
		}
	}
	return 0, 0, false
}

// RunStart returns the slot in which the winner of `at` began to win: the
// block's own start, or the end of a block that covered it. A gap runs from the
// end of the block before it. In a week without any block it is `at`.
func (w *Week) RunStart(at int) int {
	same := func(a, b *Claim) bool {
		return a.Key() == b.Key() && (a == nil || a.Start == b.Start)
	}
	for n := range SlotsPerWeek {
		if !same(w.At(at-n-1), w.At(at)) {
			return w.slot(at - n)
		}
	}
	return w.slot(at)
}

// switchOff returns the block whose end asks to switch off in the gap now lies
// in, and when it ended; nil when now is not in a gap or nothing is asked for.
func (w *Week) switchOff(now time.Time) (*Claim, time.Time) {
	cur := SlotAt(now)
	if w.At(cur) != nil {
		return nil, time.Time{}
	}
	start := w.RunStart(cur)
	c := w.At(start - 1)
	if c == nil || c.OnEnd != EndOff {
		return nil, time.Time{}
	}
	return c, SlotStartBefore(start, now, now.Location())
}

// slot brings any slot number onto the ring.
func (*Week) slot(n int) int { return ((n % SlotsPerWeek) + SlotsPerWeek) % SlotsPerWeek }

// Segment is a run of consecutive slots resolving to the same block — one
// effective block of the calendar view.
type Segment struct {
	Claim *Claim
	// Day is the weekday the segment lies in (Monday = 0), FromMinute and
	// ToMinute its bounds within that day. A block crossing midnight yields
	// one segment per day, which is exactly how the calendar draws it.
	Day        int
	FromMinute int
	ToMinute   int
}

// Segments returns the effective blocks of one day, merging adjacent slots
// with the same winner. Gaps produce no segment.
func (w *Week) Segments(day int) []Segment {
	var out []Segment
	if w == nil || day < 0 || day >= 7 {
		return out
	}
	var run *Segment
	for i := range SlotsPerDay {
		c := w.At(day*SlotsPerDay + i)
		key := c.Key()
		if run != nil && run.Claim.Key() == key {
			run.ToMinute = (i + 1) * SlotMinutes
			continue
		}
		if run != nil {
			out = append(out, *run)
			run = nil
		}
		if c == nil {
			continue
		}
		run = &Segment{
			Claim:      c,
			Day:        day,
			FromMinute: i * SlotMinutes,
			ToMinute:   (i + 1) * SlotMinutes,
		}
	}
	if run != nil {
		out = append(out, *run)
	}
	return out
}

// --- wall-clock mapping ----------------------------------------------------

// The clock is taken to run forward only: where it is set back, the repeated
// time belongs to the slot that was in force when that happened, and where it is
// set forward, the skipped slots begin at that moment. So every slot begins once
// a week, and [SlotAt], [SlotStart] and [SlotStartBefore] agree on when.

// SlotAt returns the ring index of the slot in force at t (Monday = day 0).
func SlotAt(t time.Time) int {
	if back, by := setBack(t); by > 0 {
		t = back.Add(-1)
	}
	day := (int(t.Weekday()) + 6) % 7 // Go: Sunday = 0 → Monday = 0
	return day*SlotsPerDay + (t.Hour()*60+t.Minute())/SlotMinutes
}

// SlotStart returns the time at which the given slot next starts, at or after
// `from`. It is built from the wall clock in loc rather than by adding
// durations, so a DST transition shifts the schedule with the wall clock
// instead of drifting an hour off.
func SlotStart(slot int, from time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	from = from.In(loc)
	t := slotStartOn(slot, from, 0)
	if t.Before(from) {
		t = slotStartOn(slot, from, 7)
	}
	return t
}

// SlotStartBefore returns the most recent start of the given slot at or before
// `from` — used to decide whether a switch point is still inside the catch-up
// window.
func SlotStartBefore(slot int, from time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	from = from.In(loc)
	t := slotStartOn(slot, from, 0)
	if t.After(from) {
		t = slotStartOn(slot, from, -7)
	}
	return t
}

// slotStartOn returns when the slot starts on its weekday on or next after the
// day of `from`, moved by a number of days.
func slotStartOn(slot int, from time.Time, days int) time.Time {
	slot = ((slot % SlotsPerWeek) + SlotsPerWeek) % SlotsPerWeek
	curDay := (int(from.Weekday()) + 6) % 7
	days += (slot/SlotsPerDay - curDay + 7) % 7
	return wallClock(from.Year(), from.Month(), from.Day()+days, (slot%SlotsPerDay)*SlotMinutes, from.Location())
}

// wallClock returns the moment the clock in loc first shows the given minute of
// a day, or is set forward past it. time.Date does not say which side of a
// transition it answers for either case.
func wallClock(year int, month time.Month, day, minute int, loc *time.Location) time.Time {
	t := time.Date(year, month, day, 0, minute, 0, 0, loc)
	_, offset := t.Zone()
	shown := t.Add(time.Duration(offset) * time.Second)
	switch wanted := time.Date(year, month, day, 0, minute, 0, 0, time.UTC); {
	case shown.After(wanted): // skipped, t lies after the transition
		start, _ := t.ZoneBounds()
		return start
	case shown.Before(wanted): // skipped, t lies before it
		_, end := t.ZoneBounds()
		return end
	}
	_, by := setBack(t)
	return t.Add(-by)
}

// setBack reports whether the clock shows at t a time it has shown before: when
// it was set back and by how much, or zero.
func setBack(t time.Time) (at time.Time, by time.Duration) {
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return time.Time{}, 0
	}
	_, before := start.Add(-1).Zone()
	_, now := t.Zone()
	by = time.Duration(before-now) * time.Second
	if by <= 0 || t.Sub(start) >= by {
		return time.Time{}, 0
	}
	return start, by
}

// --- conflicts -------------------------------------------------------------

// Conflict is a window in which the devices of one outdoor unit are scheduled
// into opposite compressor directions — something a multi-split cannot do.
type Conflict struct {
	// Group identifies the outdoor unit (its serial), as passed in.
	Group string
	// FromSlot is inclusive, ToSlot exclusive.
	FromSlot int
	ToSlot   int
	// Heating and Cooling list the device ids on each side, sorted.
	Heating []string
	Cooling []string
}

// Conflicts finds the windows in which members of one outdoor group are
// scheduled to heat and to cool at the same time. Devices that are scheduled
// off (or not scheduled at all) take no side.
//
// It reports intent, not outcome: the runtime mode sync still resolves the
// clash as "last write wins". The point is to warn the operator while editing,
// when the fix is cheap.
func Conflicts(d *Document, group string, deviceIDs []string) []Conflict {
	if d == nil || len(deviceIDs) < 2 {
		return nil
	}
	weeks := make(map[string]*Week, len(deviceIDs))
	for _, id := range deviceIDs {
		weeks[id] = Resolve(d, id)
	}

	var out []Conflict
	var run *Conflict
	for slot := range SlotsPerWeek {
		heat, cool := sides(weeks, deviceIDs, slot)
		if len(heat) == 0 || len(cool) == 0 {
			if run != nil {
				out = append(out, *run)
				run = nil
			}
			continue
		}
		if run == nil {
			run = &Conflict{Group: group, FromSlot: slot}
		}
		run.ToSlot = slot + 1
		run.Heating = union(run.Heating, heat)
		run.Cooling = union(run.Cooling, cool)
	}
	if run != nil {
		out = append(out, *run)
	}
	return out
}

// sides splits the devices scheduled to run in a slot into the heating and
// cooling camps. Dry counts as cooling: it runs the compressor in the cooling
// direction.
func sides(weeks map[string]*Week, deviceIDs []string, slot int) (heat, cool []string) {
	for _, id := range deviceIDs {
		c := weeks[id].At(slot)
		if c == nil || c.Action.Power == PowerOff {
			continue
		}
		switch c.Action.HVACMode {
		case ModeHeat:
			heat = append(heat, id)
		case ModeCool, ModeDry:
			cool = append(cool, id)
		case ModeAuto, ModeFanOnly:
			// auto lets the unit choose and fan_only does not run the
			// compressor: neither commits to a direction.
		}
	}
	return heat, cool
}

// union merges b into a, keeping it sorted and free of duplicates.
func union(a, b []string) []string {
	for _, v := range b {
		i := sort.SearchStrings(a, v)
		if i < len(a) && a[i] == v {
			continue
		}
		a = append(a, "")
		copy(a[i+1:], a[i:])
		a[i] = v
	}
	return a
}
