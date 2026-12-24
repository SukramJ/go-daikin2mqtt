// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"sukramj.dev/go-hamqtt/discovery"
	"sukramj.dev/go-hamqtt/publisher"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
	"github.com/SukramJ/go-daikin2mqtt/internal/version"
)

// The device-bundle pin.
//
// A NEW artefact, alongside the twelve per-entity goldens and never instead of
// them: what an upgrade from 0.11 rests on is the RELATIONSHIP between the two
// forms, and it is only checkable while both exist. The per-entity goldens are
// now the retraction contract (see buildSurface); these are what goes on the
// wire.
//
// Topic and payload are pinned together, because they fail differently and both
// in silence: a wrong topic publishes a perfectly valid document where Home
// Assistant never looks, and a wrong payload publishes to the right place a
// document Home Assistant discards without a line in its log.
//
// It has its OWN update flag, precisely so that -update-surface-golden is
// unreachable from a bundle test. That flag is never passed by anything here,
// and it could not rewrite goldenDigests even if it were.
var updateBundleGolden = flag.Bool("update-bundle-golden", false,
	"rewrite the device-bundle goldens under testdata/bundle (digests must then be updated by hand)")

// goldenBundleSW is the origin block's sw_version inside the pinned artefact.
//
// A fixed string rather than version.Version, so cutting a release tag does not
// stale twelve goldens and twelve digests. That the REAL origin is wired to the
// build version is asserted separately, by
// TestBundleOriginIsWiredFromTheBuildVersion — which is the split that keeps
// both facts checkable instead of trading one for the other.
const goldenBundleSW = "0.0.0-golden"

// bundleDigests is the SHA-256 of each scenario's canonical bundle encoding,
// held outside testdata so a regenerated golden cannot silently re-bless a
// changed document set. -update-bundle-golden never writes this map.
var bundleDigests = map[string]string{
	"split-bedroom.en":        "b00af2ee7316c5eff579ea8efa2a57b215a67349269005fa6c5e073c77eb9e3b",
	"split-bedroom.de":        "53f95cdc449bc1ede429fe4fe10805fe4ee52a710d2e6b7eeeda9633b142af8b",
	"purifier-study.en":       "25edf7577bc74c55188b8beb5c9ea9be58c0ce4a764fc7bc5a28f56ed438f77f",
	"purifier-study.de":       "d2bfbe3e53d2daa02de4f61554cf57e7603df4e6500f40490d37358b3a2c4e89",
	"heatpump-tank.en":        "361ee84c8e7326c3a48064fb218391a0c9b0a29a8c8211dcc84b61e65c6bcefe",
	"heatpump-tank.de":        "d148980e0f9a7bda0d97a32f8214cb0475b81b6bfac149b0d4253baab27cbc2a",
	"boiler-basement.en":      "ea869099cad6ad4bb9adfe828ea5b240ba46c0edc0d33cd53b8e82d4fa7ff42c",
	"boiler-basement.de":      "c316db88413e82f39567996a1a89db42c35b0506d8605812a8430da037d3bf99",
	"multisplit.en":           "7b7f868ebc569b99cdfd7d2d95d164a0651f38b6a17e1c7811dada0607ea431c",
	"multisplit.de":           "b60c3c32fd9970153bac7308a4569c97f9512f3ac50e1f769b0f39315b57bb15",
	"multisplit.local.en":     "ac05eebc0cb6cac091c92a9487b029224d67e65d4cb0f693776eb808cc4f90c1",
	"multisplit.scheduler.en": "58989f84d2675ebb6eb1742ffc68f4b628fbfa04c78d7b84822cf45f37de5252",
}

// bundleDoc is one scenario's device documents.
type bundleDoc struct {
	Scenario  string       `json:"scenario"`
	Documents []bundleFile `json:"documents"`
}

// bundleFile is one retained device document plus the per-entity config topics
// publishing it retracts.
type bundleFile struct {
	Topic string `json:"topic"`
	// Superseded is the retraction list publisher.Runtime.PublishBundle applies
	// BEFORE this document. It is pinned beside the document because it is the
	// half that cannot be seen in Home Assistant when it is wrong: an
	// under-retraction is refused entities and one WARNING line.
	Superseded []string       `json:"superseded"`
	Document   map[string]any `json:"document"`
}

// buildBundleSurface renders one scenario's device documents through the
// PRODUCTION path — Discovery.RenderBundles / RenderScheduleBundles, the very
// calls Coordinator.buildBundles makes — and never by reading anything back.
func buildBundleSurface(t *testing.T, sc surfaceScenario) bundleDoc {
	t.Helper()
	in := buildHamqttInputs(t, sc)
	prefix := config.DefaultHASSBaseTopic

	bundles, err := in.disc.RenderBundles(prefix, goldenBundleSW, in.points, in.infos, in.climateInfos)
	if err != nil {
		t.Fatalf("RenderBundles: %v", err)
	}
	scheds, err := in.disc.RenderScheduleBundles(prefix, goldenBundleSW, in.schedules, in.configURL)
	if err != nil {
		t.Fatalf("RenderScheduleBundles: %v", err)
	}
	bundles = append(bundles, scheds...)

	doc := bundleDoc{Scenario: sc.name}
	for _, b := range bundles {
		raw, err := json.Marshal(b.Bundle)
		if err != nil {
			t.Fatalf("marshal bundle: %v", err)
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("decode bundle: %v", err)
		}
		doc.Documents = append(doc.Documents, bundleFile{
			Topic:      b.Topic,
			Superseded: publisher.SupersededTopics(prefix, b.Bundle, hass.LegacyConfigTopicForms()...),
			Document:   body,
		})
	}
	sort.Slice(doc.Documents, func(i, j int) bool { return doc.Documents[i].Topic < doc.Documents[j].Topic })
	return doc
}

// TestDeviceBundleGolden pins every device document this bridge publishes.
//
//nolint:tparallel // the subtests append to `printed` and the parent reports it
func TestDeviceBundleGolden(t *testing.T) {
	var printed []string
	for name := range bundleDigests {
		if !slices.ContainsFunc(surfaceScenarios(), func(sc surfaceScenario) bool { return sc.name == name }) {
			t.Errorf("bundleDigests has %q, which is no scenario — a digest that pins nothing", name)
		}
	}
	for _, sc := range surfaceScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			got := buildBundleSurface(t, sc)
			path := filepath.Join("testdata", "bundle", sc.name+".json")

			if *updateBundleGolden {
				writeBundleGolden(t, path, got)
				printed = append(printed, fmt.Sprintf("\t%q: %q,", sc.name, canonicalBundleDigest(t, got)))
				return
			}
			want := readBundleGolden(t, path)
			if diff := diffBundles(want, got); diff != "" {
				t.Errorf("device documents changed for %s:\n%s", sc.name, diff)
			}
			wantDigest, ok := bundleDigests[sc.name]
			if !ok {
				t.Fatalf("no digest pinned for scenario %q — add it to bundleDigests", sc.name)
			}
			if d := canonicalBundleDigest(t, got); d != wantDigest {
				t.Errorf("scenario %q digest %s, pinned %s", sc.name, d, wantDigest)
			}
		})
	}
	if *updateBundleGolden && len(printed) > 0 {
		t.Errorf("bundle goldens rewritten; paste these into bundleDigests:\n%s", strings.Join(printed, "\n"))
	}
}

// TestTheRetractionCoversTheWholePinnedFleet is the assertion the whole
// migration rests on, and the one that keeps the twelve per-entity goldens
// load-bearing now that the live path no longer produces them.
//
// A per-entity config retained for a unique_id and a device document carrying
// the same id cannot coexist. So the set publisher.SupersededTopics derives
// from the documents must be exactly the set of config topics this bridge has
// published since 0.1 — no fewer (one missed topic costs that device its whole
// entity set, with one WARNING line in Home Assistant's log as the only
// evidence) and no more (a topic this bridge never published is somebody
// else's).
//
// The two sides come from genuinely different places: the want side is the
// pinned golden FILE, the got side is the library rendering the model. Nothing
// compares them but this test, which is exactly the shape — a value spelled
// twice with nothing comparing the spellings — in which a composition root can
// drop its legacy topic form unnoticed.
func TestTheRetractionCoversTheWholePinnedFleet(t *testing.T) {
	t.Parallel()
	// atomic, not a plain int: the subtests are parallel, and a package-level
	// or closure counter written from several of them is a data race.
	var total atomic.Int64
	for _, sc := range surfaceScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			want := map[string]bool{}
			for topic := range configsOf(surfaceOf(t, sc.name)) {
				want[topic] = true
			}
			if len(want) == 0 {
				t.Fatal("the per-entity golden pins no config topics")
			}
			got := map[string]bool{}
			for _, d := range buildBundleSurface(t, sc).Documents {
				for _, topic := range d.Superseded {
					if got[topic] {
						t.Errorf("%s is retracted by two documents", topic)
					}
					got[topic] = true
				}
			}
			for topic := range want {
				if !got[topic] {
					t.Errorf("no document retracts %s — Home Assistant will refuse its device's whole document", topic)
				}
			}
			for topic := range got {
				if !want[topic] {
					t.Errorf("%s is retracted but was never published by this bridge", topic)
				}
			}
			total.Add(int64(len(want)))
		})
	}
	t.Cleanup(func() {
		t.Logf("retraction covers %d pinned per-entity config topics", total.Load())
	})
}

// TestTheRuledOutLegacyFormsRetractNothing is the other half of the same proof,
// and it is what makes the one above non-vacuous.
//
// publisher.Config.LegacyEntityTopics REPLACES the library's default. Saying
// nothing yields the five-segment publisher.LegacyTopicWithNodeID, and a
// consumer who says nothing gets a migration that retracts nothing, publishes
// every document into a live conflict, and shows no entities. Measured here
// rather than argued: both ruled-out forms reproduce ZERO of the pinned topics,
// so the verdict cannot be an accident of a form that happens to overlap.
func TestTheRuledOutLegacyFormsRetractNothing(t *testing.T) {
	t.Parallel()
	for _, form := range []struct {
		name string
		fn   publisher.LegacyTopicFunc
	}{
		{"LegacyTopicWithNodeID (the library default)", publisher.LegacyTopicWithNodeID},
		{"LegacyTopicByObjectID", publisher.LegacyTopicByObjectID},
	} {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()
			hits, seen := 0, 0
			for _, sc := range surfaceScenarios() {
				want := configsOf(surfaceOf(t, sc.name))
				in := buildHamqttInputs(t, sc)
				prefix := config.DefaultHASSBaseTopic
				bundles, err := in.disc.RenderBundles(prefix, goldenBundleSW, in.points, in.infos, in.climateInfos)
				if err != nil {
					t.Fatal(err)
				}
				for _, b := range bundles {
					for _, topic := range publisher.SupersededTopics(prefix, b.Bundle, form.fn) {
						seen++
						if want[topic] != nil {
							hits++
						}
					}
				}
			}
			if seen == 0 {
				t.Fatal("the form produced no topics at all; this test would pass vacuously")
			}
			if hits != 0 {
				t.Errorf("%s reproduces %d of the pinned config topics, want 0", form.name, hits)
			}
		})
	}
}

// TestBundleOriginIsWiredFromTheBuildVersion pins the one thing the frozen
// artefact cannot: that the origin block the daemon actually publishes carries
// this build's version rather than the golden's placeholder.
//
// discovery.Validate makes origin.name a BLOCKING issue on a device document
// (and only advisory on a per-entity config), so the block is checked here and
// not on the per-entity form.
func TestBundleOriginIsWiredFromTheBuildVersion(t *testing.T) {
	t.Parallel()
	got := hass.BundleOrigin(version.Version)
	if got.Name != hass.OriginName || got.URL != hass.OriginURL {
		t.Errorf("origin = %+v, want name %q and url %q", got, hass.OriginName, hass.OriginURL)
	}
	if got.SW != version.Version || got.SW == "" {
		t.Errorf("origin.sw_version = %q, want the build version %q", got.SW, version.Version)
	}
	if got.SW == goldenBundleSW {
		t.Error("the daemon publishes the golden's placeholder version")
	}
}

// TestEveryPublishedBundleValidates runs Home Assistant's own discovery schemas
// over every document, through the PRODUCTION render path.
//
// A blocking finding publishes nothing at all, so a fault that costs one entity
// on the per-entity form costs a device all of its entities on a document. This
// is the gate Coordinator.buildBundles applies before anything is retracted;
// here it is asserted over the whole measured fleet.
func TestEveryPublishedBundleValidates(t *testing.T) {
	t.Parallel()
	documents, components := 0, 0
	prefix := config.DefaultHASSBaseTopic
	for _, sc := range surfaceScenarios() {
		in := buildHamqttInputs(t, sc)
		bundles, err := in.disc.RenderBundles(prefix, goldenBundleSW, in.points, in.infos, in.climateInfos)
		if err != nil {
			t.Fatal(err)
		}
		scheds, err := in.disc.RenderScheduleBundles(prefix, goldenBundleSW, in.schedules, in.configURL)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range append(bundles, scheds...) {
			documents++
			components += len(b.Bundle.Components)
			if err := discovery.Validate(b.Bundle); err != nil {
				t.Errorf("%s: %v", b.Topic, err)
			}
		}
	}
	if documents == 0 || components == 0 {
		t.Fatal("nothing validated")
	}
	t.Logf("validated %d device documents carrying %d components", documents, components)
}

// TestBundleDocumentsFitCommonBrokerLimits records the document sizes behind
// Coordinator.bundleFits.
//
// The preflight matters because go-mqtt refuses an oversized packet from its
// own write path — after publisher.Runtime.PublishBundle has already superseded
// every per-entity config the document carries. This records how much headroom
// there actually is, and fails if a document ever grows past a limit a hardened
// broker plausibly sets.
func TestBundleDocumentsFitCommonBrokerLimits(t *testing.T) {
	t.Parallel()
	// MQTT's own smallest interesting ceiling: a broker configured
	// `max_packet_size 65535`. Nothing this bridge renders comes close, and a
	// change that took it there is a change that needs a person to look.
	const hardenedBrokerLimit = 65535
	documents, largest, largestTopic := 0, 0, ""
	for _, sc := range surfaceScenarios() {
		for _, d := range buildBundleSurface(t, sc).Documents {
			raw, err := json.Marshal(d.Document)
			if err != nil {
				t.Fatal(err)
			}
			size := wireSize(t, d.Topic, raw)
			documents++
			if size > largest {
				largest, largestTopic = size, d.Topic
			}
		}
	}
	if documents == 0 {
		t.Fatal("no documents measured")
	}
	if largest >= hardenedBrokerLimit {
		t.Errorf("the largest device document is %d bytes (%s) and no longer fits a broker capped at %d",
			largest, largestTopic, hardenedBrokerLimit)
	}
	t.Logf("%d device documents, largest packet %d bytes (%s)", documents, largest, largestTopic)
}

// --- golden plumbing --------------------------------------------------------

func canonicalBundleDigest(t *testing.T, doc bundleDoc) string {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("canonical encode: %v", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func writeBundleGolden(t *testing.T, path string, doc bundleDoc) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("encode golden: %v", err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		t.Fatalf("write golden: %v", err)
	}
}

func readBundleGolden(t *testing.T, path string) bundleDoc {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read bundle golden (regenerate with -update-bundle-golden): %v", err)
	}
	var doc bundleDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("decode bundle golden: %v", err)
	}
	return doc
}

// diffBundles compares two document sets on canonical re-encoding, per topic,
// naming what moved rather than dumping two 14 KB documents.
func diffBundles(want, got bundleDoc) string {
	var b strings.Builder
	wi := indexBundles(want.Documents)
	gi := indexBundles(got.Documents)
	for _, k := range sortedKeys(wi) {
		if _, ok := gi[k]; !ok {
			fmt.Fprintf(&b, "- missing document: %s\n", k)
		}
	}
	for _, k := range sortedKeys(gi) {
		if _, ok := wi[k]; !ok {
			fmt.Fprintf(&b, "+ unexpected document: %s\n", k)
			continue
		}
		if wi[k] != gi[k] {
			fmt.Fprintf(&b, "~ %s\n    want %s\n    got  %s\n", k, wi[k], gi[k])
		}
	}
	return b.String()
}

// indexBundles keys each document by topic, and each of its components by
// component key, so a diff names the component that moved rather than the
// device.
func indexBundles(docs []bundleFile) map[string]string {
	out := map[string]string{}
	for _, d := range docs {
		sup, err := json.Marshal(d.Superseded)
		if err == nil {
			out[d.Topic+" [superseded]"] = string(sup)
		}
		for key, v := range d.Document {
			if key != "components" {
				b, err := json.Marshal(v)
				if err != nil {
					continue
				}
				out[d.Topic+" ."+key] = string(b)
				continue
			}
			comps, ok := v.(map[string]any)
			if !ok {
				continue
			}
			for ck, cv := range comps {
				b, err := json.Marshal(cv)
				if err != nil {
					continue
				}
				out[d.Topic+" #"+ck] = string(b)
			}
		}
	}
	return out
}
