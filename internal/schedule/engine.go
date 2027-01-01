// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

// ErrNotFound is returned when a schedule id does not exist.
var ErrNotFound = errors.New("schedule: not found")

// ErrStaleRevision is returned when a write is based on an outdated revision,
// so a second editor cannot silently overwrite the first one's changes.
var ErrStaleRevision = errors.New("schedule: stale revision")

// Applier applies a resolved target state to one device. The coordinator
// implements it by feeding the daemon's regular write path, which is what
// makes the scheduler inherit multi-split mode sync, the local/cloud backend
// choice and the cloud lock.
//
// ErrDeviceUnknown signals "not yet, try again": the device has not been seen
// in a poll, so nothing was written and the engine must not record the action
// as applied.
type Applier interface {
	ApplySchedule(ctx context.Context, target Target, a Action) error
}

// ErrDeviceUnknown is returned by an [Applier] that does not (yet) know the
// device — before the first successful cloud poll, the daemon has neither the
// management point nor the current mode the setpoint path needs.
var ErrDeviceUnknown = errors.New("schedule: device unknown")

// StatePublisher receives the per-device scheduler status after every
// evaluation, for the two Home Assistant status sensors. Optional.
type StatePublisher interface {
	PublishScheduleState(ctx context.Context, target Target, st DeviceState)
	PublishScheduleSwitches(ctx context.Context, doc *Document)
}

// DeviceState is what the status sensors report: the block in force now and
// when the next change is due. Both are intent, not a device reading.
type DeviceState struct {
	// Active is the winning claim, or nil when no block applies right now.
	Active *Claim
	// NextChange is the wall-clock time of the next switch point; zero when the
	// week holds no further change.
	NextChange time.Time
}

// Options configure an [Engine].
type Options struct {
	Store  *Store
	Logger *slog.Logger
	// Timezone is the IANA zone the wall-clock times are read in. Empty uses
	// the document's zone, then the system zone.
	Timezone string
	// Catchup is how long after a missed switch point it is still carried out.
	// Zero uses DefaultCatchup.
	Catchup time.Duration
	Applier Applier
	States  StatePublisher
}

// DefaultCatchup is the default catch-up window: one slot. A restart inside
// the slot that just started still establishes its state; anything older is
// left alone, because a manual change may have happened since.
const DefaultCatchup = 30 * time.Minute

// heartbeat is how long the engine sleeps when the week holds no switch point
// at all — no schedules, or a single block covering every slot. Everything
// else is driven by an exact timer, and every external change (API, HA switch,
// a poll making devices known) calls Wake.
const heartbeat = time.Hour

// clockLook is how long the engine sleeps at most before it looks at the clock
// again. A timer runs on elapsed time, and a computer without a battery clock
// gets its time minutes after the start.
const clockLook = time.Minute

// failedRetry is how long after a write that did not arrive it is made again.
const failedRetry = 5 * time.Minute

// Engine evaluates the schedules and applies the resulting target states.
//
// It writes at switch points only: between two boundaries a manual change from
// Home Assistant, the Daikin app or the remote stays untouched. Two mechanisms
// keep that promise across restarts — an idempotence cache (an action equal to
// the last applied one is not written again) and the catch-up window (a switch
// point older than Catchup is recorded but not applied).
type Engine struct {
	store   *Store
	log     *slog.Logger
	catchup time.Duration
	applier Applier
	states  StatePublisher

	mu   sync.RWMutex
	doc  *Document
	loc  *time.Location
	last map[string]string // deviceID → last applied action signature
	// passed holds per target when a change of the document last brought in a
	// switch-off whose time had passed. An end up to then is not written.
	passed map[string]time.Time

	// wake carries "re-evaluate now" requests (config changed, devices became
	// known). Capacity 1: a pending wake-up already covers any further one.
	wake chan struct{}

	// failed is when the last write for a target did not arrive, see
	// [Engine.Failed]; guarded by mu.
	failed map[string]time.Time
	// now is the wall clock; time.Now but in a test.
	now func() time.Time
}

// NewEngine builds an engine and loads the current document. A store error is
// returned; a missing file is not an error (it yields an empty document).
func NewEngine(o Options) (*Engine, error) {
	if o.Store == nil {
		return nil, errors.New("schedule: store is required")
	}
	log := o.Logger
	if log == nil {
		log = slog.Default()
	}
	catchup := o.Catchup
	if catchup <= 0 {
		catchup = DefaultCatchup
	}

	doc, err := o.Store.Load()
	if err != nil {
		return nil, err
	}
	e := &Engine{
		store:   o.Store,
		log:     log,
		catchup: catchup,
		applier: o.Applier,
		states:  o.States,
		doc:     doc,
		last:    map[string]string{},
		passed:  map[string]time.Time{},
		wake:    make(chan struct{}, 1),
		failed:  map[string]time.Time{},
		now:     time.Now,
	}
	e.loc = resolveLocation(o.Timezone, doc.Timezone, log)
	return e, nil
}

// resolveLocation picks the time zone: the explicit option wins, then the
// document's, then the system zone. An unknown zone falls back to local with a
// warning rather than failing the daemon — a typo in a config field must not
// take the bridge down.
func resolveLocation(optZone, docZone string, log *slog.Logger) *time.Location {
	for _, name := range []string{optZone, docZone} {
		if name == "" {
			continue
		}
		loc, err := time.LoadLocation(name)
		if err == nil {
			return loc
		}
		log.Warn("schedule.unknown_timezone",
			slog.String("timezone", name), slog.String("err", err.Error()))
	}
	return time.Local
}

// Location returns the zone the schedules are interpreted in.
func (e *Engine) Location() *time.Location {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.loc
}

// Document returns a deep copy of the current document.
func (e *Engine) Document() *Document {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.doc.Clone()
}

// Wake asks the engine to re-evaluate now. It never blocks. The coordinator
// calls it after a poll (devices became known) and the API after every change.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Failed says that the last write for a target did not arrive. It is made again
// while its switch point is within the catch-up window.
func (e *Engine) Failed(targetKey string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last[targetKey] != "" {
		e.failed[targetKey] = time.Now()
	}
}

// Manual says that someone has set the target by hand, which ends the
// repetitions after [Engine.Failed].
func (e *Engine) Manual(targetKey string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.failed, targetKey)
}

// takeFailed reports whether the last write for a target is to be made again,
// and forgets it.
func (e *Engine) takeFailed(targetKey string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, failed := e.failed[targetKey]
	delete(e.failed, targetKey)
	return failed
}

// retryDue reports whether it is time to make a failed write again.
func (e *Engine) retryDue() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, at := range e.failed {
		if time.Since(at) >= failedRetry {
			return true
		}
	}
	return false
}

// install puts a changed document into force. The caller holds mu.
//
// A change can put an end with "switch off" into the past: a schedule is
// enabled, the option added or a block shortened after that end. Nothing was
// due then, so it is not written. An end that was due before the change stays
// due, for a write that has not succeeded yet.
func (e *Engine) install(next *Document) {
	now := e.now().In(e.loc)
	for _, key := range next.TargetKeys() {
		end, at := Resolve(next, key).switchOff(now)
		if end == nil {
			continue
		}
		if old, oldAt := Resolve(e.doc, key).switchOff(now); old == nil || !oldAt.Equal(at) {
			e.passed[key] = now
		}
	}
	e.doc = next
}

// Replace validates, persists and installs a new document. When expectRev is
// non-negative it must match the current revision, otherwise ErrStaleRevision
// is returned and nothing is written. The stored revision is bumped on success.
func (e *Engine) Replace(doc *Document, expectRev int) (*Document, error) {
	if doc == nil {
		return nil, errors.New("schedule: nil document")
	}
	e.mu.Lock()
	if expectRev >= 0 && expectRev != e.doc.Revision {
		cur := e.doc.Revision
		e.mu.Unlock()
		return nil, fmt.Errorf("%w: have %d, sent %d", ErrStaleRevision, cur, expectRev)
	}
	next := doc.Clone()
	next.Version = SchemaVersion
	next.Revision = e.doc.Revision + 1
	if next.Timezone == "" {
		next.Timezone = e.doc.Timezone
	}
	if err := e.store.Save(next); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	e.install(next)
	out := next.Clone()
	e.mu.Unlock()

	e.log.Info("schedule.updated",
		slog.Int("revision", out.Revision), slog.Int("schedules", len(out.Schedules)))
	e.Wake()
	return out, nil
}

// SetEnabled flips one schedule's enable switch and persists it. It is the
// path both the HA switch and the API toggle take.
func (e *Engine) SetEnabled(id string, on bool) error {
	e.mu.Lock()
	s, ok := e.doc.Find(id)
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: schedule %q", ErrNotFound, id)
	}
	if s.Enabled == on {
		e.mu.Unlock()
		return nil // already there; no write, no revision bump
	}
	next := e.doc.Clone()
	ns, _ := next.Find(id)
	ns.Enabled = on
	next.Revision = e.doc.Revision + 1
	if err := e.store.Save(next); err != nil {
		e.mu.Unlock()
		return err
	}
	e.install(next)
	e.mu.Unlock()

	e.log.Info("schedule.toggled", slog.String("schedule", id), slog.Bool("enabled", on))
	e.Wake()
	return nil
}

// Delete removes a schedule and persists the result.
func (e *Engine) Delete(id string) error {
	e.mu.Lock()
	next := e.doc.Clone()
	idx := -1
	for i := range next.Schedules {
		if next.Schedules[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return fmt.Errorf("%w: schedule %q", ErrNotFound, id)
	}
	next.Schedules = append(next.Schedules[:idx], next.Schedules[idx+1:]...)
	next.Revision = e.doc.Revision + 1
	if err := e.store.Save(next); err != nil {
		e.mu.Unlock()
		return err
	}
	e.install(next)
	e.mu.Unlock()

	e.log.Info("schedule.deleted", slog.String("schedule", id))
	e.Wake()
	return nil
}

// Run evaluates the schedules and sleeps until the next switch point, waking
// early on Wake. It returns when ctx is done.
func (e *Engine) Run(ctx context.Context) error {
	e.log.Info("schedule.started",
		slog.String("timezone", e.Location().String()),
		slog.Duration("catchup", e.catchup),
		slog.String("store", e.store.Path()),
		slog.Int("schedules", len(e.Document().Schedules)))

	for {
		e.Evaluate(ctx)
		if !e.sleep(ctx) {
			return nil
		}
	}
}

// sleep waits for the next switch point, a wake-up, a clock that was set or the
// time to repeat a failed write. It returns false when ctx is done.
func (e *Engine) sleep(ctx context.Context) bool {
	start, clock := time.Now(), e.now()
	d := e.untilNext()
	for {
		slept := time.Since(start)
		timer := time.NewTimer(min(d-slept, clockLook))
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-e.wake:
			timer.Stop()
			return true
		case <-timer.C:
		}
		slept = time.Since(start)
		// Round takes the elapsed-time reading off, so this compares wall clocks.
		set := e.now().Round(0).Sub(clock.Round(0)) - slept
		if slept >= d || set.Abs() > clockLook || e.retryDue() {
			return true
		}
	}
}

// Evaluate resolves every targeted device and applies what is due. Exported so
// tests (and a manual trigger) can run one cycle without the loop.
func (e *Engine) Evaluate(ctx context.Context) {
	e.mu.RLock()
	doc := e.doc
	loc := e.loc
	passed := maps.Clone(e.passed)
	e.mu.RUnlock()

	if e.states != nil {
		e.states.PublishScheduleSwitches(ctx, doc.Clone())
	}

	now := e.now().In(loc)
	cur := SlotAt(now)
	e.mu.Lock()
	maps.DeleteFunc(e.failed, func(key string, _ time.Time) bool { return !slices.Contains(doc.TargetKeys(), key) })
	e.mu.Unlock()
	for _, key := range doc.TargetKeys() {
		week := Resolve(doc, key)
		e.evaluateTarget(ctx, doc, key, week, cur, now, passed[key])
	}
}

// evaluateTarget applies the due action for one target and publishes its state.
// A switch-off due up to passed is not written, see [Engine.install].
func (e *Engine) evaluateTarget(ctx context.Context, doc *Document, targetKey string, week *Week, cur int, now, passed time.Time) {
	claim := week.At(cur)

	// The target carries the identity the applier needs (device id plus
	// optional embedded id, or an outdoor serial). It is looked up from the
	// winning schedule, since that is the one whose block is being applied.
	target := targetOf(doc, claim, targetKey)

	st := DeviceState{Active: claim}
	if next, _, ok := week.NextChange(cur); ok {
		st.NextChange = SlotStart(next, now, now.Location())
	}
	if e.states != nil {
		e.states.PublishScheduleState(ctx, target, st)
	}

	due := instruction{target: target, claim: claim}
	var since time.Time
	if claim != nil {
		since = SlotStartBefore(week.RunStart(cur), now, now.Location())
		due.action, due.sig = claim.Action, claim.Action.Signature()
	} else {
		// A gap means "no intervention", except for what the block before it
		// asks for at its end.
		due.claim, since = week.switchOff(now)
		if due.claim == nil || target.IsOutdoor() || !since.After(passed) {
			// Forget the last action so the next block start is applied even
			// if it repeats the previous one.
			e.forget(targetKey)
			e.takeFailed(targetKey)
			return
		}
		due.target = targetOf(doc, due.claim, targetKey)
		due.action = Action{Power: PowerOff}
		// Unlike any block's signature, for the same reason.
		due.sig = "end:" + due.action.Signature()
	}
	e.applyDue(ctx, targetKey, due, now.Sub(since))
}

// instruction is what a switch point asks for: a block's action at its start,
// or the switch-off at its end.
type instruction struct {
	target Target
	claim  *Claim // the block it comes from
	action Action
	sig    string // what the idempotence cache remembers
}

// applyDue writes an instruction whose switch point was age ago, unless it is
// already in force.
//
// A single rule covers both the timer firing and a restart: apply when the
// switch point is recent enough. That is a block's start, the end of a block
// that covered it, or the end of a block that switches off. On a timer tick the
// age is ~0; a daemon restarted hours later records the state without writing,
// so a manual change made in the meantime survives.
func (e *Engine) applyDue(ctx context.Context, targetKey string, due instruction, age time.Duration) {
	if failed := e.takeFailed(targetKey); e.lastSignature(targetKey) == due.sig && (!failed || age > e.catchup) {
		return // already in force — nothing to write
	}
	if age > e.catchup {
		e.remember(targetKey, due.sig)
		e.log.Debug("schedule.seeded",
			slog.String("target", targetKey), slog.String("schedule", due.claim.ScheduleID),
			slog.Duration("age", age))
		return
	}

	if e.applier == nil {
		e.remember(targetKey, due.sig)
		return
	}
	if err := e.applier.ApplySchedule(ctx, due.target, due.action); err != nil {
		// A target the daemon has not seen yet is not a failure: the next poll
		// wakes the engine and the catch-up window covers the delay.
		if errors.Is(err, ErrDeviceUnknown) {
			e.log.Debug("schedule.target_not_ready", slog.String("target", targetKey))
			return
		}
		e.log.Warn("schedule.apply_failed",
			slog.String("target", targetKey), slog.String("err", err.Error()))
		return
	}
	e.remember(targetKey, due.sig)
	e.log.Info("schedule.applied",
		slog.String("target", targetKey),
		slog.String("schedule", due.claim.ScheduleID),
		slog.String("block", due.claim.BlockID),
		slog.String("action", due.sig))
}

// targetOf resolves a target key back to the full target of the winning
// schedule, falling back to a key-only target when the schedule is gone (which
// can only happen if the document changed underneath).
func targetOf(doc *Document, claim *Claim, key string) Target {
	if claim != nil {
		if s, ok := doc.Find(claim.ScheduleID); ok {
			if t, ok := s.TargetFor(key); ok {
				return t
			}
		}
	}
	if serial, ok := OutdoorSerialOf(key); ok {
		return Target{OutdoorSerial: serial}
	}
	return Target{DeviceID: key}
}

// untilNext returns how long to sleep: exactly until the earliest next switch
// point across all devices. Only when there is none at all (no schedules, or a
// week that never changes) does it fall back to the heartbeat — capping a known
// switch point would turn the timer back into polling.
func (e *Engine) untilNext() time.Duration {
	e.mu.RLock()
	doc := e.doc
	loc := e.loc
	e.mu.RUnlock()

	now := e.now().In(loc)
	cur := SlotAt(now)
	var best time.Time
	for _, key := range doc.TargetKeys() {
		week := Resolve(doc, key)
		next, _, ok := week.NextChange(cur)
		if !ok {
			continue
		}
		if t := SlotStart(next, now, loc); best.IsZero() || t.Before(best) {
			best = t
		}
	}
	if best.IsZero() {
		return heartbeat
	}
	// Never spin: a switch point at or just before "now" has been handled
	// by the evaluation that preceded this call.
	return max(best.Sub(now), time.Second)
}

func (e *Engine) lastSignature(deviceID string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.last[deviceID]
}

func (e *Engine) remember(deviceID, sig string) {
	e.mu.Lock()
	e.last[deviceID] = sig
	e.mu.Unlock()
}

func (e *Engine) forget(deviceID string) {
	e.mu.Lock()
	delete(e.last, deviceID)
	e.mu.Unlock()
}
