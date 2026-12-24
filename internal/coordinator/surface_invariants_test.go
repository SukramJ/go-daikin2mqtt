// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/layout"
)

// Invariants of the published surface, asserted against the BUILDERS rather
// than against the goldens (ADR 0070, phase 8 step 0).
//
// Everything in this file rebuilds the surface from the real publish path and
// checks a property of it. Nothing here reads testdata, so every assertion
// still fails immediately after `-update-surface-golden` has been run — which
// is exactly what a golden file cannot do for itself.
//
// The expected values are Go literals, so the diff of a change to them is a
// declaration in the review, not a regenerated blob.

// surfaceOf rebuilds one scenario by name.
func surfaceOf(t *testing.T, name string) []recordedMsg {
	t.Helper()
	for _, sc := range surfaceScenarios() {
		if sc.name == name {
			return buildSurface(t, sc)
		}
	}
	t.Fatalf("no scenario %q", name)
	return nil
}

// configsOf returns the discovery configs of a recorded surface, keyed by
// config topic.
func configsOf(msgs []recordedMsg) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, m := range msgs {
		if strings.HasPrefix(m.Topic, "homeassistant/") && m.JSON != nil {
			out[m.Topic] = m.JSON
		}
	}
	return out
}

// topicsOf returns every topic the surface was published to.
func topicsOf(msgs []recordedMsg) map[string]bool {
	out := map[string]bool{}
	for _, m := range msgs {
		out[m.Topic] = true
	}
	return out
}

// str reads a string field, "" when absent.
func str(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// surfaceCache and bundleCache memoize one scenario's surface and device
// documents for the invariants added with the mqtt-smarthome layout, which
// read the same renderings several times over. Both are deterministic, and the
// readers below only read them.
var (
	surfaceCacheMu sync.Mutex
	surfaceCache   = map[string][]recordedMsg{}
	bundleCache    = map[string]bundleDoc{}
)

// cachedSurface is buildSurface, built once per scenario.
func cachedSurface(t *testing.T, sc surfaceScenario) []recordedMsg {
	t.Helper()
	surfaceCacheMu.Lock()
	msgs, ok := surfaceCache[sc.name]
	surfaceCacheMu.Unlock()
	if ok {
		return msgs
	}
	msgs = buildSurface(t, sc)
	surfaceCacheMu.Lock()
	surfaceCache[sc.name] = msgs
	surfaceCacheMu.Unlock()
	return msgs
}

// cachedBundleSurface is buildBundleSurface, built once per scenario.
func cachedBundleSurface(t *testing.T, sc surfaceScenario) bundleDoc {
	t.Helper()
	surfaceCacheMu.Lock()
	doc, ok := bundleCache[sc.name]
	surfaceCacheMu.Unlock()
	if ok {
		return doc
	}
	doc = buildBundleSurface(t, sc)
	surfaceCacheMu.Lock()
	bundleCache[sc.name] = doc
	surfaceCacheMu.Unlock()
	return doc
}

// componentsOf returns the components of the device documents a scenario
// publishes — what Home Assistant actually reads since ADR 0070 step 6 —
// keyed "<document topic>#<component key>".
func componentsOf(t *testing.T, sc surfaceScenario) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, d := range cachedBundleSurface(t, sc).Documents {
		comps, _ := d.Document["components"].(map[string]any)
		for key, raw := range comps {
			if comp, ok := raw.(map[string]any); ok {
				out[d.Topic+"#"+key] = comp
			}
		}
	}
	return out
}

// availabilityTopics returns the topics of a component's availability list.
func availabilityTopics(comp map[string]any) []string {
	list, _ := comp["availability"].([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if entry, ok := e.(map[string]any); ok {
			out = append(out, str(entry, "topic"))
		}
	}
	return out
}

// stateTopicKeys are every key in a discovery config that names a topic this
// daemon is expected to publish to.
var stateTopicKeys = []string{
	"state_topic", "json_attributes_topic", "availability_topic",
	"mode_state_topic", "temperature_state_topic", "current_temperature_topic",
	"fan_mode_state_topic", "swing_mode_state_topic",
	"swing_horizontal_mode_state_topic", "preset_mode_state_topic",
}

// commandTopicKeys are every key naming a topic the daemon must be subscribed to.
var commandTopicKeys = []string{
	"command_topic", "mode_command_topic", "temperature_command_topic",
	"fan_mode_command_topic", "swing_mode_command_topic",
	"swing_horizontal_mode_command_topic", "preset_mode_command_topic",
}

// knownAdvertisedButUnpublished is the exhaustive list of topics a discovery
// config advertises that the publish path never writes to, keyed by scenario.
//
// It is EMPTY, and it stays as an empty declaration rather than being deleted,
// because "there are no dead advertised topics" is the claim worth stating.
//
// It used to hold two, both F6: in local mode the Faikin read path owns
// fan_mode, and it only published when the module's `fan` word was a key of
// faikinFanToCloud — whose keys were the HUMIDIFICATION vocabulary (`low`,
// `medium`, …) rather than the fanSpeed one. The pinned local state uses
// `"3"`, which mapped to nothing, so the climate entity's fan dropdown sat at
// `unknown`. Fixed; both topics are now published, which is what emptied this.
//
// Anything appearing here again is a builder divergence and fails the test.
var knownAdvertisedButUnpublished = map[string][]string{}

// TestStateTopicBuildersAgree is the builder-against-builder pin.
//
// The measurement counted nine `<root>/<device>/<embedded>/<topic>/state`
// builders; recounting before converging them found TWELVE, in four packages —
// the three it missed are hass/climate.go's auxBase (the composite climate's
// five synthetic slots), hass/schedule.go's ScheduleStateTopic, and
// coordinator/schedule.go:288 (the per-schedule enable switch). The last two
// are a pair that compose the same topic in two packages from two different
// "scheduler" constants, one of them beside a bare "enabled" literal.
//
// They are now all internal/layout, so this test compares what the published
// device documents advertise — every role topic and every availability entry —
// against what the publish path writes rather than comparing twelve
// expressions. A drift still leaves entities pointing at a topic nobody writes:
// permanently unknown or unavailable, nothing in the log, nothing in Home
// Assistant's registry to notice — so the pin stays, and it is what catches a
// change to the layout that only one side of the tree is updated for.
func TestStateTopicBuildersAgree(t *testing.T) {
	t.Parallel()
	for _, sc := range surfaceScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			msgs := cachedSurface(t, sc)
			published := topicsOf(msgs)
			allowed := map[string]bool{}
			for _, a := range knownAdvertisedButUnpublished[sc.name] {
				allowed[a] = true
			}

			advertised := 0
			for cfgTopic, cfg := range componentsOf(t, sc) {
				topics := map[string]string{}
				for _, key := range stateTopicKeys {
					if st := str(cfg, key); st != "" {
						topics[key] = st
					}
				}
				for i, at := range availabilityTopics(cfg) {
					topics[fmt.Sprintf("availability[%d]", i)] = at
				}
				for key, st := range topics {
					advertised++
					if published[st] || allowed[st] {
						continue
					}
					t.Errorf("%s advertises %s=%q, which the publish path never writes to — "+
						"the discovery builder and the coordinator's inline topic formatting have diverged",
						cfgTopic, key, st)
				}
			}
			if advertised == 0 {
				t.Fatal("no state topics advertised")
			}
			// Every allow-listed topic must still be advertised, or the
			// exception has outlived its finding and should be deleted.
			for a := range allowed {
				if !published[a] {
					continue
				}
				t.Errorf("%s is published after all — drop it from knownAdvertisedButUnpublished", a)
			}
			t.Logf("%s: %d advertised state topics, %d allowed dead", sc.name, advertised, len(allowed))
		})
	}
}

// TestCommandTopicsAreSubscribed pins the inbound half: every command topic a
// published document advertises must be matched by the one filter the
// coordinator subscribes to, `<name>/set/+/+/+`.
//
// The filter is read from the layout the coordinator actually subscribes with,
// not written out as a literal here, so narrowing the filter fails this test
// instead of quietly leaving every advertised command unroutable. A command
// Home Assistant publishes to a topic nothing is subscribed to is reported as
// sent, and the entity snaps back to its old value a poll later.
func TestCommandTopicsAreSubscribed(t *testing.T) {
	t.Parallel()
	filter := layout.New(config.TopicRoot).CommandFilter()
	if filter != "daikin/set/+/+/+" {
		t.Fatalf("command filter = %q, want %q — the mqtt-smarthome set items", filter, "daikin/set/+/+/+")
	}
	total := 0
	for _, sc := range surfaceScenarios() {
		for cfgTopic, cfg := range componentsOf(t, sc) {
			for _, key := range commandTopicKeys {
				ct := str(cfg, key)
				if ct == "" {
					continue
				}
				total++
				if !matchFilter(filter, ct) {
					t.Errorf("%s advertises %s=%q, which %q does not match", cfgTopic, key, ct, filter)
				}
			}
		}
	}
	if total == 0 {
		t.Fatal("no command topics advertised")
	}
	t.Logf("%d advertised command topics, all under %s", total, filter)
}

// matchFilter implements MQTT topic-filter matching for + and #.
func matchFilter(filter, topic string) bool {
	f, tp := strings.Split(filter, "/"), strings.Split(topic, "/")
	for i, seg := range f {
		if seg == "#" {
			return true
		}
		if i >= len(tp) {
			return false
		}
		if seg != "+" && seg != tp[i] {
			return false
		}
	}
	return len(f) == len(tp)
}

// TestConfigTopicForm pins the four-segment, node-id-less discovery topic form.
//
// Step 6 of the phase depends on this: go-hamqtt's SupersededTopics defaults to
// the five-segment LegacyTopicWithNodeID form, which would retract none of
// these. This bridge needs publisher.LegacyTopicByUniqueID.
func TestConfigTopicForm(t *testing.T) {
	t.Parallel()
	platforms := map[string]bool{
		"sensor": true, "binary_sensor": true, "switch": true,
		"select": true, "number": true, "button": true, "climate": true,
	}
	total := 0
	for _, sc := range surfaceScenarios() {
		for topic, cfg := range configsOf(buildSurface(t, sc)) {
			total++
			parts := strings.Split(topic, "/")
			if len(parts) != 4 {
				t.Errorf("%s: %d segments, want 4 (<prefix>/<platform>/<unique_id>/config)", topic, len(parts))
				continue
			}
			if parts[0] != "homeassistant" || parts[3] != "config" {
				t.Errorf("%s: unexpected prefix/suffix", topic)
			}
			if !platforms[parts[1]] {
				t.Errorf("%s: unknown platform %q", topic, parts[1])
			}
			if uid := str(cfg, "unique_id"); parts[2] != uid {
				t.Errorf("%s: third segment %q is not the unique_id %q", topic, parts[2], uid)
			}
		}
	}
	if total != 266 {
		t.Errorf("config topics across all scenarios = %d, want 266", total)
	}
}

// TestNoDuplicateEntityRegistryKeys pins that this bridge publishes no
// duplicate identity. Home Assistant keys the entity registry on
// (domain, platform, unique_id); inside one MQTT integration that reduces to
// (platform, unique_id), which is also what go-hamqtt v0.32.0 validates.
//
// Measured: zero duplicates in every scenario, on either key — unlike mtec's
// nine. The phase therefore inherits no duplicate-unique_id question at all.
func TestNoDuplicateEntityRegistryKeys(t *testing.T) {
	t.Parallel()
	for _, sc := range surfaceScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			byPair := map[string]string{}
			byUID := map[string]string{}
			byEntityID := map[string]string{}
			for topic, cfg := range configsOf(buildSurface(t, sc)) {
				platform := strings.Split(topic, "/")[1]
				uid := str(cfg, "unique_id")
				if uid == "" {
					t.Errorf("%s: no unique_id", topic)
					continue
				}
				if prev, dup := byPair[platform+"|"+uid]; dup {
					t.Errorf("%s: (platform=%s, unique_id=%s) already published by %s", topic, platform, uid, prev)
				}
				byPair[platform+"|"+uid] = topic
				if prev, dup := byUID[uid]; dup {
					t.Errorf("%s: unique_id %q also on %s (legal across platforms, but new here)", topic, uid, prev)
				}
				byUID[uid] = topic
				eid := str(cfg, "default_entity_id")
				if prev, dup := byEntityID[eid]; dup {
					t.Errorf("%s: default_entity_id %q also on %s", topic, eid, prev)
				}
				byEntityID[eid] = topic
			}
		})
	}
}

// TestAvailabilityIsConnectedAndDeviceOnline pins openccu-loom ADR 0083's
// availability model on every component of every published document:
// `<name>/connected` at ≥ 2 first, then the online item of the ONECTA device
// whose topics the component reads, with `availability_mode: all` — and for
// the daemon's own scheduler switches, `<name>/connected` alone. No entry
// carries more than the four keys spec §8 allows, and no component carries the
// single-topic `availability_topic` spelling beside the list.
func TestAvailabilityIsConnectedAndDeviceOnline(t *testing.T) {
	t.Parallel()
	const connected = "daikin/connected"
	for _, sc := range surfaceScenarios() {
		msgs := cachedSurface(t, sc)
		if !topicsOf(msgs)[connected] {
			t.Errorf("%s: %q is never published", sc.name, connected)
		}
		for key, comp := range componentsOf(t, sc) {
			if str(comp, "unique_id") == "" {
				continue // a tombstone carries a platform only
			}
			topics := availabilityTopics(comp)
			if len(topics) == 0 || topics[0] != connected {
				t.Errorf("%s: availability %v, want %q first", key, topics, connected)
				continue
			}
			list, _ := comp["availability"].([]any)
			for i, e := range list {
				if entry, _ := e.(map[string]any); len(entry) != 4 {
					t.Errorf("%s: availability[%d] has keys %v, want exactly topic/value_template/payload_(not_)available", key, i, entry)
				}
			}
			scheduler := strings.Contains(key, "/daikin_scheduler/")
			switch {
			case scheduler && len(topics) != 1:
				t.Errorf("%s: scheduler switch availability %v, want connected alone", key, topics)
			case !scheduler && (len(topics) != 2 || !strings.HasPrefix(topics[1], "daikin/status/") ||
				!strings.HasSuffix(topics[1], "/online")):
				t.Errorf("%s: availability %v, want connected plus a device online item", key, topics)
			case !scheduler && str(comp, "availability_mode") != "all":
				t.Errorf("%s: availability_mode %q, want all", key, str(comp, "availability_mode"))
			}
			for _, absent := range []string{"availability_topic", "availability_template", "payload_available"} {
				if _, ok := comp[absent]; ok {
					t.Errorf("%s: unexpected %q key", key, absent)
				}
			}
		}
	}
}

// TestPublishQoSAndRetain pins the delivery guarantee of every single publish.
//
// go-hamqtt's publisher.QoS zero value means UNSET and resolves to QoS 1. This
// bridge passes mqtt.QoS0 at all fifteen call sites, so the migration must
// spell it publisher.QoSAtMostOnce (0x80) or silently upgrade the whole surface.
func TestPublishQoSAndRetain(t *testing.T) {
	t.Parallel()
	total := 0
	for _, sc := range surfaceScenarios() {
		for _, m := range buildSurface(t, sc) {
			total++
			if m.QoS != 0 {
				t.Errorf("%s: QoS %d, want 0", m.Topic, m.QoS)
			}
			if !m.Retain {
				t.Errorf("%s: retain=false; every topic this daemon owns is retained", m.Topic)
			}
		}
	}
	t.Logf("%d publishes, all QoS 0 retained", total)
}

// TestDeviceBlocksArePinned holds the device-registry keys as Go literals.
// Home Assistant keys the device registry on `identifiers` and has no migration
// path, so these are the strings the phase may not change.
func TestDeviceBlocksArePinned(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"air-to-air-dx4.en": `["daikin_809d41d9-4d42-45fa-af6a-84b512143672"]`,
		"multisplit.en": `["daikin_11112222-3333-4444-5555-666677778888"],` +
			`["daikin_809d41d9-4d42-45fa-af6a-84b512143672"],` +
			`["daikin_gateway_GW0000000001"],["daikin_gateway_GW0000000002"],` +
			`["daikin_outdoor_ODU0000000001"]`,
		"multisplit.scheduler.en": `["daikin_11112222-3333-4444-5555-666677778888"],` +
			`["daikin_809d41d9-4d42-45fa-af6a-84b512143672"],` +
			`["daikin_gateway_GW0000000001"],["daikin_gateway_GW0000000002"],` +
			`["daikin_outdoor_ODU0000000001"],["daikin_scheduler"]`,
		"altherma-air-to-water-wlan.en": `["daikin_63731cd9-3240-476c-9d2b-7c41dc94d82c"],` +
			`["daikin_gateway_ABCDEF0123456789"]`,
	}
	for scenario, wantIDs := range want {
		var seen []string
		for _, cfg := range configsOf(surfaceOf(t, scenario)) {
			dev, ok := cfg["device"].(map[string]any)
			if !ok {
				t.Fatalf("%s: a config has no device block", scenario)
			}
			b, err := json.Marshal(dev["identifiers"])
			if err != nil {
				t.Fatal(err)
			}
			seen = append(seen, string(b))
		}
		sort.Strings(seen)
		seen = slicesCompact(seen)
		if got := strings.Join(seen, ","); got != wantIDs {
			t.Errorf("%s device identifiers:\n  got  %s\n  want %s", scenario, got, wantIDs)
		}
	}
}

func slicesCompact(in []string) []string {
	out := in[:0]
	for i, s := range in {
		if i == 0 || in[i-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// TestIdentityIsLanguageIndependent pins the entity-id invariant the repo's own
// CLAUDE.md calls out: unique_id and default_entity_id are English and must not
// move with LANGUAGE. Only the display `name` and a select's `options` may.
//
// Compared en against de directly, so no golden participates.
func TestIdentityIsLanguageIndependent(t *testing.T) {
	t.Parallel()
	localizedSeeds := 0
	for _, pair := range [][2]string{
		{"air-to-air-dx4.en", "air-to-air-dx4.de"},
		{"altherma-air-to-water-wlan.en", "altherma-air-to-water-wlan.de"},
		{"d2cnd-gas-boiler.en", "d2cnd-gas-boiler.de"},
		{"airpurifier.en", "airpurifier.de"},
		{"multisplit.en", "multisplit.de"},
	} {
		en, de := configsOf(surfaceOf(t, pair[0])), configsOf(surfaceOf(t, pair[1]))
		if len(en) != len(de) {
			t.Errorf("%s/%s: %d vs %d configs", pair[0], pair[1], len(en), len(de))
		}
		for topic, e := range en {
			d, ok := de[topic]
			if !ok {
				t.Errorf("%s: published in %s but not in %s", topic, pair[0], pair[1])
				continue
			}
			for _, key := range []string{"unique_id", "state_topic", "command_topic"} {
				if str(e, key) != str(d, key) {
					t.Errorf("%s: %s moves with LANGUAGE: %q vs %q", topic, key, str(e, key), str(d, key))
				}
			}
			// F2, now FIXED. default_entity_id used to be seeded from the
			// DEVICE BLOCK's name, and the shared gateway / outdoor
			// sub-devices are named with a localized label ("Outdoor unit" /
			// "Außengerät"), so their entity-id seed moved with LANGUAGE — in
			// direct contradiction of the invariant CLAUDE.md states in bold.
			// entityIdentity now returns an English-label seed separately from
			// the display name, so NO config's entity id may move any more.
			if str(e, "default_entity_id") != str(d, "default_entity_id") {
				t.Errorf("%s: default_entity_id moves with LANGUAGE: %q vs %q (F2 has regressed)",
					topic, str(e, "default_entity_id"), str(d, "default_entity_id"))
				localizedSeeds++
			}
			eb, _ := json.Marshal(e["device"].(map[string]any)["identifiers"])
			db, _ := json.Marshal(d["device"].(map[string]any)["identifiers"])
			if !bytes.Equal(eb, db) {
				t.Errorf("%s: device.identifiers moves with LANGUAGE: %s vs %s", topic, eb, db)
			}
		}
	}
	if localizedSeeds != 0 {
		t.Errorf("configs whose default_entity_id moves with LANGUAGE = %d, want 0 (F2)", localizedSeeds)
	}

	// The two configs F2 was measured on, asserted as literals in BOTH
	// languages. The count above would still pass if the fix made both
	// languages wrong in the same way; these say what the right answer is.
	for _, lang := range []string{"multisplit.en", "multisplit.de"} {
		cfgs := configsOf(surfaceOf(t, lang))
		for topic, want := range map[string]string{
			"homeassistant/sensor/daikin_outdoor_ODU0000000001_outdoor_temperature/config": "sensor.daikin_outdoor_unit_outdoor_temperature",
			"homeassistant/button/daikin_outdoor_ODU0000000001_refresh/config":             "button.daikin_outdoor_unit_refresh",
		} {
			cfg, ok := cfgs[topic]
			if !ok {
				t.Errorf("%s: %s not published", lang, topic)
				continue
			}
			if got := str(cfg, "default_entity_id"); got != want {
				t.Errorf("%s: %s default_entity_id = %q, want %q (F2)", lang, topic, got, want)
			}
		}
	}
}

// --- slug agreement --------------------------------------------------------

// librarySlug is a verbatim transcription of go-hamqtt v0.32.0's topic.Slug
// (topic/topic.go), kept here so the divergence can be counted without taking
// the dependency one phase early. It is unreachable from any production path
// and is deleted when the bridge actually adopts the library.
var libraryTransliterations = strings.NewReplacer(
	"ä", "ae", "ö", "oe", "ü", "ue",
	"Ä", "ae", "Ö", "oe", "Ü", "ue",
	"ß", "ss",
	"å", "a", "æ", "ae", "ø", "oe",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"á", "a", "à", "a", "â", "a",
	"í", "i", "ì", "i", "î", "i",
	"ó", "o", "ò", "o", "ô", "o",
	"ú", "u", "ù", "u", "û", "u",
	"ñ", "n", "ç", "c",
)

func librarySlug(s string) string {
	s = libraryTransliterations.Replace(strings.ToLower(s))
	var b strings.Builder
	b.Grow(len(s))
	lastSep := true
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
			lastSep = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r - 'A' + 'a')
			lastSep = false
		default:
			if !lastSep {
				b.WriteByte('_')
				lastSep = true
			}
		}
	}
	out := strings.TrimRight(b.String(), "_")
	if out == "" {
		return "x"
	}
	return out
}

// bridgeSlug is a transcription of internal/hass.slugify, which is unexported.
// Kept beside librarySlug so the two are read together.
var bridgeTransliterations = strings.NewReplacer("ä", "a", "ö", "o", "ü", "u", "ß", "ss")

func bridgeSlug(s string) string {
	s = bridgeTransliterations.Replace(strings.ToLower(s))
	var b strings.Builder
	pendingSep := false
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if pendingSep && b.Len() > 0 {
				b.WriteByte('_')
			}
			pendingSep = false
			b.WriteRune(r)
		} else {
			pendingSep = true
		}
	}
	return b.String()
}

// TestSlugAgreementOverTheRealCatalogue counts, rather than assumes, how far
// this bridge's slugify and go-hamqtt's topic.Slug disagree.
//
// Two populations: the 55 catalog topics (pure ASCII snake_case) and the device
// names, which are operator- and cloud-supplied and are where every divergence
// lives. The expected divergence rows are Go literals — a change to either
// function moves them and fails here.
func TestSlugAgreementOverTheRealCatalogue(t *testing.T) {
	t.Parallel()

	// (a) the catalog topics.
	cat := loadRealCatalog(t)
	diverged := 0
	for _, e := range cat.Entries() {
		if bridgeSlug(e.Topic) != librarySlug(e.Topic) {
			diverged++
			t.Logf("catalog topic diverges: %q -> %q vs %q", e.Topic, bridgeSlug(e.Topic), librarySlug(e.Topic))
		}
	}
	if diverged != 0 {
		t.Errorf("catalog topics diverging = %d, want 0", diverged)
	}
	if n := len(cat.Entries()); n != 56 {
		t.Errorf("catalog entries = %d, want 56", n)
	}

	// (b) device-name probes. The device name is the operator's own room label
	// and reaches unique_id (for gateway/outdoor entities it does not, but it
	// reaches default_entity_id for every entity) — so a divergence here
	// re-keys entity ids across the whole device.
	probes := []struct{ name, bridge, library string }{
		{"Wohnzimmer", "wohnzimmer", "wohnzimmer"},
		{"Küche", "kuche", "kueche"},
		{"Büro", "buro", "buero"},
		{"Außengerät", "aussengerat", "aussengeraet"},
		{"Gäste-WC", "gaste_wc", "gaeste-wc"},
		{"Café", "caf", "cafe"},
		{"EG-Wohnzimmer", "eg_wohnzimmer", "eg-wohnzimmer"},
		{"ÜÄÖ", "uao", "ueaeoe"},
		{"", "", "x"},
	}
	divergent := 0
	for _, p := range probes {
		if got := bridgeSlug(p.name); got != p.bridge {
			t.Errorf("bridgeSlug(%q) = %q, want %q", p.name, got, p.bridge)
		}
		if got := librarySlug(p.name); got != p.library {
			t.Errorf("librarySlug(%q) = %q, want %q", p.name, got, p.library)
		}
		if p.bridge != p.library {
			divergent++
		}
	}
	if divergent != 8 {
		t.Errorf("diverging device-name probes = %d, want 8 of %d", divergent, len(probes))
	}
}

// TestTwoDefaultInstancesCollideOnEveryString is the two-instance measurement.
//
// Every identity string this bridge publishes is derived from the ONECTA device
// id (or a component serial) and the catalog topic. Neither MQTT_TOPIC nor
// HASS_BASE_TOPIC nor any instance identifier appears in unique_id,
// device.identifiers or the config topic — so two daemons on one broker that
// see any device in common publish byte-identical configs to byte-identical
// topics, last writer wins. And because config.MQTTClientID is a compile-time
// constant with no override, they cannot even stay connected at the same time.
func TestTwoDefaultInstancesCollideOnEveryString(t *testing.T) {
	t.Parallel()
	a := configsOf(surfaceOf(t, "multisplit.en"))
	// A second instance differs only in the operator's chosen language; nothing
	// about its identity plane can differ, because nothing instance-specific
	// enters it.
	b := configsOf(surfaceOf(t, "multisplit.de"))
	shared := 0
	for topic, ca := range a {
		cb, ok := b[topic]
		if !ok {
			continue
		}
		shared++
		if str(ca, "unique_id") != str(cb, "unique_id") {
			t.Errorf("%s: unique_id differs between instances", topic)
		}
	}
	if shared != len(a) {
		t.Errorf("shared config topics = %d, want all %d", shared, len(a))
	}
	t.Logf("two default instances share all %d config topics and all %d unique_ids", shared, shared)
}

// TestSurfaceCensus holds the measured entity counts as Go literals, so a
// silent change in what the bridge publishes is visible without reading a
// 2 500-line golden.
//
// 0.14.1 lowered two message counts: the poll no longer clears the retained
// state of the discovery-only points another plane owns (22 clears of the
// Faikin-served telemetry in multisplit.local.en, 3 of the scheduler's
// sensors in multisplit.scheduler.en).
func TestSurfaceCensus(t *testing.T) {
	t.Parallel()
	want := map[string]struct {
		entities, messages int
		platforms          string
	}{
		"airpurifier.en":                {8, 28, "binary_sensor=2 select=1 sensor=4 switch=1"},
		"airpurifier.de":                {8, 28, "binary_sensor=2 select=1 sensor=4 switch=1"},
		"air-to-air-dx4.en":             {16, 60, "binary_sensor=2 button=1 climate=1 sensor=11 switch=1"},
		"air-to-air-dx4.de":             {16, 60, "binary_sensor=2 button=1 climate=1 sensor=11 switch=1"},
		"altherma-air-to-water-wlan.en": {20, 70, "binary_sensor=2 button=1 climate=1 number=2 sensor=11 switch=3"},
		"altherma-air-to-water-wlan.de": {20, 70, "binary_sensor=2 button=1 climate=1 number=2 sensor=11 switch=3"},
		"d2cnd-gas-boiler.en":           {13, 48, "binary_sensor=5 button=1 climate=1 sensor=5 switch=1"},
		"d2cnd-gas-boiler.de":           {13, 48, "binary_sensor=5 button=1 climate=1 sensor=5 switch=1"},
		"multisplit.en":                 {30, 116, "binary_sensor=4 button=1 climate=2 sensor=21 switch=2"},
		"multisplit.de":                 {30, 116, "binary_sensor=4 button=1 climate=2 sensor=21 switch=2"},
		"multisplit.local.en":           {54, 206, "binary_sensor=4 button=3 climate=2 number=1 sensor=38 switch=6"},
		"multisplit.scheduler.en":       {38, 142, "binary_sensor=4 button=1 climate=2 sensor=27 switch=4"},
	}
	for _, sc := range surfaceScenarios() {
		msgs := buildSurface(t, sc)
		cfgs := configsOf(msgs)
		w, ok := want[sc.name]
		if !ok {
			t.Errorf("no census pinned for scenario %q", sc.name)
			continue
		}
		if len(cfgs) != w.entities {
			t.Errorf("%s: entities = %d, want %d", sc.name, len(cfgs), w.entities)
		}
		if len(msgs) != w.messages {
			t.Errorf("%s: distinct messages = %d, want %d", sc.name, len(msgs), w.messages)
		}
		byPlatform := map[string]int{}
		for topic := range cfgs {
			byPlatform[strings.Split(topic, "/")[1]]++
		}
		keys := make([]string, 0, len(byPlatform))
		for k := range byPlatform {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(' ')
			}
			fmt.Fprintf(&b, "%s=%d", k, byPlatform[k])
		}
		if b.String() != w.platforms {
			t.Errorf("%s: platform census %q, want %q", sc.name, b.String(), w.platforms)
		}
	}
}
