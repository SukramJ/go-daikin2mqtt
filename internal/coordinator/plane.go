// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"sukramj.dev/go-hamqtt/discovery"
	"sukramj.dev/go-hamqtt/publisher"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
	"github.com/SukramJ/go-daikin2mqtt/internal/layout"
)

// ADR 0070 phase 8 step 5: the go-hamqtt publisher runtime this daemon's state,
// availability and command planes go out through.
//
// Everything the composition root has to get right about the library is stated
// here, once, so that main and the tests configure the same daemon. The three
// QoS constants below are the reason this file exists at all.

// StateQoS, StatePulseQoS, CommandQoS and DiscoveryQoS are the delivery
// guarantees of this bridge, stated in the library's vocabulary.
//
// They are constants rather than inline literals because of the trap F9 of the
// phase 8 measurement records: publisher.QoS's zero value is QoSUnset and most
// runtime fields in that package resolve it to **QoS 1**. An omitted QoS field
// is therefore not "keep what we had", it is a silent change of the whole
// surface. QoSAtMostOnce is 0x80, deliberately outside the wire's 0-2 range,
// precisely so that "unset" and "deliberately at most once" cannot be written
// the same way.
const (
	// StateQoS is publisher.StateConfig.QoS — every status item, at QoS 0 as
	// mqtt-smarthome 2.0 §4 asks.
	StateQoS = publisher.QoSAtMostOnce
	// StatePulseQoS is publisher.StateConfig.PulseQoS — StatePublisher.Pulse's
	// own level, which does NOT inherit StateConfig.QoS.
	//
	// It is stated separately from StateQoS because it is the ONE field in the
	// publisher package whose unset default is QoS 0 rather than QoS 1, and
	// stating it is therefore load-bearing in the opposite direction from every
	// other field here: leaving it out is correct today only by the coincidence
	// that this bridge's chosen level and the library's pulse default are the
	// same number. go-hamqtt v0.34.0 warns about exactly this shape at
	// construction (publisher.state.pulse_qos_unstated) — this daemon does not
	// publish pulses today, so the warning would be advisory rather than a
	// live defect, and the field is stated regardless because "not reached" is
	// not the same claim as "chosen".
	StatePulseQoS = publisher.QoSAtMostOnce
	// CommandQoS is publisher.CommandConfig.QoS — the `<name>/set/+/+/+` and
	// `<name>/maintenance/set/#` subscriptions. QoS 1 since 0.14.0 (openccu-loom
	// ADR 0083): a lost write on a flaky link is the failure operators report,
	// and a subscription QoS is an upper bound — a consumer publishing at QoS 0
	// still gets QoS 0, and with it control over the duplicate risk of an
	// action item such as `refresh`.
	CommandQoS = publisher.QoSAtLeastOnce
	// DiscoveryQoS is publisher.Config.QoS — the retained device documents, the
	// `<name>/connected` level, the Last Will it is paired with, and the
	// sweep's snapshot window. Unchanged from what all fifteen of this daemon's
	// transport calls passed before the library planes existed.
	DiscoveryQoS = publisher.QoSAtMostOnce
)

// RuntimeFactory builds a fresh publisher.Runtime over an already-wired
// transport.
//
// A factory rather than an instance, and that is the whole point (go-mtec2mqtt
// PR #54, F1). A publisher.Runtime remembers three things — which per-entity
// config topics it has superseded, what it has declared, and what it has
// announced — and all three are statements about A BROKER, while the memo is
// per-process. At QoS 0 a "successful" publish is a statement about one
// connection. After a reconnect the old memo says the retractions have already
// been applied, so a republish skips them and publishes the document anyway:
// Home Assistant then sees a bundle while the per-entity configs are still
// retained and refuses it with one WARNING line and no entities.
//
// Rebuilding the whole runtime on every (re)connect fixes the class rather than
// the three fields, so a field the library adds later is covered the day it is
// added. Step 5 publishes no bundle and supersedes nothing — this is the
// plumbing built so that step 6 cannot make that mistake.
type RuntimeFactory func() *publisher.Runtime

// RuntimeConfig is the one publisher.Config literal this daemon has.
//
// One function because a second copy is how a composition root and its tests
// end up configuring different daemons — go-mtec2mqtt found exactly that with a
// mutation: dropping LegacyEntityTopics from its main package was caught by
// nothing, because every fixture carried its own copy.
func RuntimeConfig(cfg *config.Config, logger *slog.Logger) publisher.Config {
	return publisher.Config{
		Prefix: cfg.HASSBaseTopic,
		// Layout, not StatusTopic: with a Layout set the runtime derives the
		// status topic from Layout.Bridge() and PANICS on a StatusTopic that
		// disagrees with it. The bridge availability entry of every discovery
		// payload, the connected level and the Last Will therefore cannot
		// drift apart — they are one function, internal/layout's Connected.
		// It is a SmartHomeLayout, so the will is "0" and SetConnected works.
		Layout:             hass.Layout(cfg.MQTTTopic),
		QoS:                DiscoveryQoS,
		LegacyEntityTopics: hass.LegacyConfigTopicForms(),
		// Containment: a component Home Assistant would refuse is withheld and
		// the rest of the device published, instead of the whole document
		// being lost. bundleValidates logs the same set before the publish.
		Contain: &discovery.ContainOptions{},
		Logger:  logger,
	}
}

// NewStatePlane builds the state publisher: every retained status item as an
// mqtt-smarthome 2.0 status object, `{"val","ts","lc"}`, at QoS 0, guarded
// against this daemon's own command subscription.
//
// clock is the observation time of every status object (nil is time.Now); the
// coordinator passes its own so a test pins `ts` and `lc`. The library's dedup
// gate compares `val` only, so an unchanged reading costs one comparison rather
// than one retained write per poll (spec §3.2), and `lc` moves only with `val`.
func NewStatePlane(tr publisher.Transport, root layout.Root, clock func() time.Time, logger *slog.Logger) *publisher.StatePublisher {
	return publisher.NewStatePublisher(tr, publisher.StateConfig{
		// Both levels are stated. PulseQoS does not inherit QoS and is the one
		// field in the package that defaults to QoS 0 rather than QoS 1, so a
		// struct setting only the first states one level and inherits the
		// other — see StatePulseQoS.
		QoS:      StateQoS,
		PulseQoS: StatePulseQoS,
		Encoding: discovery.StatusObjectEncoding,
		Clock:    clock,
		// The library's own echo guard: a state publish that would land inside
		// this process's own command subscription is refused with
		// ErrStateCommandCollision instead of being delivered back to the
		// daemon as a command it issued to itself. One formula, three readers
		// (the subscription, the router route and this guard).
		CommandFilters: []string{root.CommandFilter()},
		Logger:         logger,
	})
}

// NewCommandRouter builds the router for this bridge's two command routes:
// "<name>/set/+/+/+" and, when maintenance is on, "<name>/maintenance/set/#".
//
// Workers is 1 because the set handler's only job is to normalise the payload
// and hand the request to the daemon's own `writes` channel, which the single
// drain goroutine serialises behind the cloud's single-in-flight lock anyway; a
// pool would buy concurrency the cloud API cannot use.
//
// DeliverRetained is false, which is the behaviour the hand-written handler had
// with an explicit check and what mqtt-smarthome 2.0 §3.3 asks: a retained set
// is a stale command the broker replays on every (re)subscribe, and applying
// it re-writes hardware state on each reconnect.
func NewCommandRouter(tr publisher.Transport, logger *slog.Logger) *publisher.CommandRouter {
	return publisher.NewCommandRouter(tr, publisher.CommandConfig{
		QoS:             CommandQoS,
		Workers:         1,
		DeliverRetained: false,
		Logger:          logger,
	})
}

// OwnsConfigTopic is the sweep's ownership predicate: the TOPIC half of
// "is this retained discovery config mine".
//
// It scopes on what publisher.ConfigTopic offers, which is all the broker
// offers before the payload is read:
//
//   - the four-segment per-entity form only — not a bundle, and not the
//     five-segment node-id form this bridge has never published (F5, measured
//     264 of 264 at step 4);
//   - a platform this daemon actually emits, of Home Assistant's 32;
//   - an object id — which in this form IS the unique_id — inside the compile-
//     time `daikin_` namespace.
//
// It is deliberately NOT the whole answer. Every string it can see is
// byte-identical between two go-daikin2mqtt instances that see one ONECTA
// device (F14), so a predicate over the topic alone cannot tell this instance's
// retained configs from a sibling's. hass.Discovery.IsOwnConfig is the second,
// decisive predicate and it reads the payload; the sweep applies it in Inspect.
//
// The Bundle and empty-field guards are redundant given publisher.ParseConfigTopic's
// current contract and are kept as an upgrade tripwire: a future release that
// let a bundle topic carry a Platform would otherwise make this sweep retract a
// sibling's entire device document.
func OwnsConfigTopic(t publisher.ConfigTopic) bool {
	if t.Bundle || t.Platform == "" || t.NodeID != "" || t.ObjectID == "" {
		return false
	}
	if !publishedPlatforms[t.Platform] {
		return false
	}
	return strings.HasPrefix(t.ObjectID, hass.UniqueIDPrefix)
}

// publishedPlatforms are the seven Home Assistant platforms this bridge emits.
// A `climate` config in the daikin_ namespace is ours; a `vacuum` one is not.
var publishedPlatforms = map[string]bool{
	"binary_sensor": true,
	"button":        true,
	"climate":       true,
	"number":        true,
	"select":        true,
	"sensor":        true,
	"switch":        true,
}

// checkLegacyForms refuses, at boot, a publisher.Runtime that was not built
// with [RuntimeConfig].
//
// publisher.Config.LegacyEntityTopics REPLACES the library's default rather
// than extending it, and the default — the five-segment
// publisher.LegacyTopicWithNodeID — reproduces 0 of this bridge's 264 retained
// config topics (measured at step 4, against 264 of 264 for
// publisher.LegacyTopicByUniqueID). A runtime that omits the field therefore
// publishes every device document while every per-entity config it conflicts
// with is still retained, and Home Assistant refuses the document with one
// WARNING line and no entities. Nothing on the wire, and nothing in this
// daemon's log, says why.
//
// This is go-mtec2mqtt's worst mutation finding, copied deliberately: dropping
// the field at the composition root was caught by NOTHING there, because the
// daemon and every fixture each spelled the config out and the fixtures still
// had it. The want side is DERIVED from RuntimeConfig rather than written out
// again, so there is no second literal to drift.
func checkLegacyForms(rt *publisher.Runtime) {
	if rt == nil {
		return
	}
	if got, want := rt.LegacyForms(), wantLegacyForms(); !slices.Equal(got, want) {
		panic("coordinator: the discovery runtime states legacy config topic forms " +
			fmt.Sprint(got) + ", want " + fmt.Sprint(want) +
			"; build it with RuntimeConfig, or every device document is published while " +
			"the per-entity configs it conflicts with are still retained and Home Assistant " +
			"refuses it in silence")
	}
}

// wantLegacyForms is what [RuntimeConfig] states, read back off a throwaway
// runtime so the expectation cannot be a second spelling of the answer.
func wantLegacyForms() []string {
	// Any valid name: the legacy forms are a property of the discovery
	// prefix's topic shape, not of the instance name.
	probe := publisher.New(nopTransport{}, RuntimeConfig(&config.Config{MQTTTopic: config.TopicRoot}, slog.New(slog.DiscardHandler)))
	defer probe.Close()
	return probe.LegacyForms()
}

// nopTransport is a publisher.Transport that reaches no broker, for the
// construction-time probe above.
type nopTransport struct{}

func (nopTransport) Publish(context.Context, string, []byte, byte, bool) error { return nil }

func (nopTransport) Subscribe(context.Context, string, byte, publisher.Handler) error { return nil }

func (nopTransport) Unsubscribe(context.Context, string) error { return nil }
