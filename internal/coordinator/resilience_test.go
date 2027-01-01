// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"sukramj.dev/go-mqtt"

	"github.com/SukramJ/go-daikin2mqtt/internal/catalog"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
	"github.com/SukramJ/go-daikin2mqtt/internal/devstore"
	"github.com/SukramJ/go-daikin2mqtt/internal/hass"
	"github.com/SukramJ/go-daikin2mqtt/internal/schedule"
)

// What the bridge does after a broker, the cloud, a module or a device was away.

const rdev = "dev1"

// outageBroker is a retained broker that can refuse subscriptions and keeps the
// handlers of the ones it took.
type outageBroker struct {
	*retainedBroker
	smu sync.Mutex
	// refuseSubs refuses that many subscriptions.
	refuseSubs int
	subs       map[string]mqtt.MessageHandler
}

func newOutageBroker() *outageBroker {
	return &outageBroker{retainedBroker: newRetainedBroker(), subs: map[string]mqtt.MessageHandler{}}
}

func (b *outageBroker) Subscribe(ctx context.Context, filter string, q mqtt.QoS, h mqtt.MessageHandler, o ...mqtt.SubscribeOption) (mqtt.SubscribeResult, error) {
	b.smu.Lock()
	if b.refuseSubs > 0 {
		b.refuseSubs--
		b.smu.Unlock()
		return mqtt.SubscribeResult{}, errors.New("no acknowledgement")
	}
	b.subs[filter] = h
	b.smu.Unlock()
	return b.retainedBroker.Subscribe(ctx, filter, q, h, o...)
}

func (b *outageBroker) send(filter, topic, payload string) bool {
	b.smu.Lock()
	h := b.subs[filter]
	b.smu.Unlock()
	if h == nil {
		return false
	}
	h(&mqtt.Message{Topic: topic, Payload: []byte(payload)})
	return true
}

func (b *outageBroker) val(t *testing.T, topic string) any {
	t.Helper()
	s, _ := b.retained(topic)
	if s == "" {
		return nil
	}
	return statusVal(t, s)
}

func (b *outageBroker) publishesOf(topic string) int {
	n := 0
	for _, o := range b.publishOrder() {
		if o == topic {
			n++
		}
	}
	return n
}

// scriptedCloud answers each GET with what answer returns.
type scriptedCloud struct {
	stubCloud
	answer func(n int) (json.RawMessage, error)
}

func (s *scriptedCloud) GetDevices(ctx context.Context) (json.RawMessage, error) {
	_, _ = s.stubCloud.GetDevices(ctx)
	return s.answer(s.getCount())
}

func resilientDeps(t *testing.T, cloud CloudClient, b mqtt.Client) Deps {
	t.Helper()
	cfg := testConfig()
	cfg.HASSBaseTopic = "homeassistant"
	cfg.RefreshNightInterval = cfg.RefreshDayInterval
	return Deps{
		Cfg: cfg, Client: cloud, MQTT: b, Catalog: loadTestCatalog(t),
		HASS:   hass.New("homeassistant", "daikin", "en", b),
		Logger: slog.New(slog.DiscardHandler),
	}
}

// running runs the coordinator inside a synctest bubble until the test ends.
func running(t *testing.T, c *Coordinator) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
		c.ha().Close()
	})
}

func documentOf(t *testing.T, b *outageBroker) (topic, doc string) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for topic, doc := range b.messages {
		if strings.HasPrefix(topic, "homeassistant/device/") && strings.Contains(doc, `leaving_water_offset`) {
			return topic, doc
		}
	}
	for topic, doc := range b.messages {
		if strings.HasPrefix(topic, "homeassistant/device/") {
			return topic, doc
		}
	}
	return "", ""
}

// component is the component of the document whose unique_id contains leaf; nil
// when there is none or it is marked removed.
func component(t *testing.T, doc, leaf string) map[string]any {
	t.Helper()
	var d struct {
		Components map[string]map[string]any `json:"components"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatalf("document %q: %v", doc, err)
	}
	for _, c := range d.Components {
		if uid, _ := c["unique_id"].(string); strings.Contains(uid, leaf) {
			return c
		}
	}
	return nil
}

// A broker that comes back without its retained store gets the documents again
// at once, not with the next answer of the cloud.
func TestDocumentsComeBackWithTheBroker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newOutageBroker()
		cloud := &stubCloud{devices: devicesJSON(rdev, "climateControl")}
		c := New(resilientDeps(t, cloud, b))
		running(t, c)
		time.Sleep(10 * time.Second)
		topic, doc := documentOf(t, b)
		if doc == "" {
			t.Fatal("no document after the first poll")
		}
		b.mu.Lock()
		clear(b.messages)
		b.mu.Unlock()
		c.PublishOnline(context.Background())
		time.Sleep(10 * time.Second)
		if got, _ := b.retained(topic); got != doc {
			t.Errorf("document after the broker's restart: %q", got)
		}
		if n := cloud.getCount(); n != 1 {
			t.Errorf("%d cloud requests, want the one", n)
		}
	})
}

// The subscription of the commands fails once; with the next connection, or
// without one a little later, commands arrive.
func TestCommandsAreSubscribedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newOutageBroker()
		b.refuseSubs = 1
		cloud := &stubCloud{devices: devicesJSON(rdev, "climateControl")}
		c := New(resilientDeps(t, cloud, b))
		running(t, c)
		time.Sleep(time.Minute)
		if !b.send("daikin/set/+/+/+", "daikin/set/dev1/climateControl/power", "off") {
			t.Fatal("nobody listens for commands a minute after a refused subscription")
		}
		time.Sleep(time.Second)
		if cloud.patchCount() != 1 {
			t.Errorf("%d writes, want the command's", cloud.patchCount())
		}
	})
}

// The router starts later than the bridge: the first poll fails, and the next
// one does not wait for the whole interval.
func TestAFailedPollIsRepeatedSoon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newOutageBroker()
		cloud := &scriptedCloud{answer: func(n int) (json.RawMessage, error) {
			if n < 3 {
				return nil, errors.New("no route to host")
			}
			return devicesJSON(rdev, "climateControl"), nil
		}}
		c := New(resilientDeps(t, cloud, b))
		running(t, c)
		time.Sleep(time.Minute)
		if got, _ := b.retained("daikin/connected"); got != "2" {
			t.Errorf("connected = %q a minute after the start, want 2", got)
		}
		n := cloud.getCount()
		time.Sleep(5 * time.Minute)
		if got := cloud.getCount(); got != n {
			t.Errorf("%d further polls within five minutes of a good one", got-n)
		}
	})
}

// A fault that lasts for a day costs a poll per interval, not more and more of
// them. Bite: let the pause grow without a limit; it overflows.
func TestALongFaultIsPolledAtTheInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cloud := &scriptedCloud{answer: func(n int) (json.RawMessage, error) {
			if n > 1000 {
				time.Sleep(24 * time.Hour) // a loop without a pause would never end here
			}
			return nil, errors.New("no route to host")
		}}
		running(t, New(resilientDeps(t, cloud, newOutageBroker())))
		time.Sleep(24 * time.Hour)
		if n := cloud.getCount(); n < 100 || n > 200 {
			t.Errorf("%d polls in a day, want about one every ten minutes", n)
		}
	})
}

// A short fault of the cloud, polled again quickly, does not take the entities
// down earlier than before.
func TestQuickRepeatsDoNotCountAsFailedPolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newOutageBroker()
		cloud := &scriptedCloud{answer: func(n int) (json.RawMessage, error) {
			if n > 1 {
				return nil, errors.New("bad gateway")
			}
			return devicesJSON(rdev, "climateControl"), nil
		}}
		c := New(resilientDeps(t, cloud, b))
		running(t, c)
		time.Sleep(15 * time.Minute) // the second poll, after 10 min, and its repeats
		if got, _ := b.retained("daikin/connected"); got != "2" {
			t.Errorf("connected = %q five minutes into a fault, want 2", got)
		}
		time.Sleep(25 * time.Minute)
		if got, _ := b.retained("daikin/connected"); got != "1" {
			t.Errorf("connected = %q half an hour into a fault, want 1", got)
		}
	})
}

// A device taken out of the account does not stay available with its last
// values. One answer without it is not enough, because an answer can be short.
func TestADeviceThatIsGoneGoesOffline(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	cloud := &stubCloud{devices: outdoorDevicesJSON("OD1", "a", "b")}
	c := New(resilientDeps(t, cloud, b))
	ctx := context.Background()
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/b/online"); got != true {
		t.Fatalf("online = %v while the device is listed", got)
	}
	cloud.devices = outdoorDevicesJSON("OD1", "a")
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/b/online"); got != true {
		t.Errorf("online = %v after one answer without the device", got)
	}
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/b/online"); got != false {
		t.Errorf("online = %v after two answers without the device, want false", got)
	}
	if got := c.groupMembers("a"); len(got) != 1 {
		t.Errorf("the outdoor unit still has the members %v", got)
	}
	cloud.devices = outdoorDevicesJSON("OD1", "a", "b")
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/b/online"); got != true {
		t.Errorf("online = %v when the device is back", got)
	}
}

// A device that has neither an operation mode nor an outdoor unit is known all
// the same. Bite: compare with the zero value.
func TestAPlainDeviceThatIsGoneGoesOffline(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	rest := strings.TrimSuffix(strings.TrimSpace(string(outdoorDevicesJSON("OD1", "a"))), "]")
	cloud := &stubCloud{devices: json.RawMessage(rest + `,{"id":"plain","managementPoints":[
		{"embeddedId":"cc","managementPointType":"climateControl","onOffMode":{"value":"on","settable":true}}]}]`)}
	c := New(resilientDeps(t, cloud, b))
	ctx := context.Background()
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/plain/online"); got != true {
		t.Fatalf("online = %v while the device is listed", got)
	}
	cloud.devices = outdoorDevicesJSON("OD1", "a")
	c.pollOnce(ctx)
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/plain/online"); got != false {
		t.Errorf("online = %v after two answers without the device, want false", got)
	}
}

// The module's last will is not on its broker and the module is dead: the
// `online` of an earlier run does not stay true.
func TestASilentModuleGoesOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, fk := newOutageBroker(), newOutageBroker()
		b.retain("daikin/status/dev1/online", `{"val":true,"ts":1,"lc":1}`)
		d := resilientDeps(t, &stubCloud{devices: devicesJSON(rdev, "climateControl")}, b)
		d.Cfg.LocalMode, d.Cfg.LocalFaikinPrefix = true, "Faikout"
		d.Cfg.LocalDeviceMap = map[string]string{rdev: "AC"}
		d.FaikinMQTT = fk
		fk.refuseSubs = 1 // and the subscription of its state fails once
		c := New(d)
		running(t, c)
		time.Sleep(time.Minute)
		if got := b.val(t, "daikin/status/dev1/online"); got != true {
			t.Errorf("online = %v within the time a module may take", got)
		}
		time.Sleep(3 * time.Minute)
		if got := b.val(t, "daikin/status/dev1/online"); got != false {
			t.Errorf("online = %v, and the module never spoke", got)
		}
		if !fk.send("state/AC", "state/AC", realFaikinState) {
			t.Fatal("the module's state is not subscribed")
		}
		time.Sleep(time.Second)
		if got := b.val(t, "daikin/status/dev1/online"); got != true {
			t.Errorf("online = %v after the module spoke", got)
		}
	})
}

// The boost ends while the cloud does not answer: econo is switched on again
// with the next poll that can.
func TestEconoIsRestoredAfterAFault(t *testing.T) {
	t.Parallel()
	cloud := &stubCloud{}
	c := newCoordinator(t, cloud, newStubMQTT())
	c.climateEmbedded = map[string]string{"a": "cc"}
	ctx := context.Background()
	c.reconcileEconoSuspend(ctx, "a", true, true)
	cloud.patchErr = errors.New("service unavailable")
	c.reconcileEconoSuspend(ctx, "a", false, false)
	cloud.patchErr = nil
	n := cloud.patchCount()
	c.reconcileEconoSuspend(ctx, "a", false, false)
	if cloud.patchCount() != n+1 || cloud.lastPatch(t).value != "on" {
		t.Fatalf("patches = %+v, want econo on again", cloud.allPatches())
	}
	c.reconcileEconoSuspend(ctx, "a", false, true)
	if cloud.patchCount() != n+1 {
		t.Errorf("econo written again although it arrived")
	}
}

// What nobody can write is not tried for ever.
func TestEconoIsNotRestoredForADeviceThatIsGone(t *testing.T) {
	t.Parallel()
	cloud := &stubCloud{}
	c := newCoordinator(t, cloud, newStubMQTT())
	c.climateEmbedded = map[string]string{"a": "cc"}
	ctx := context.Background()
	c.reconcileEconoSuspend(ctx, "a", true, true)
	cloud.patchErr = client.ErrUnknownPoint
	c.reconcileEconoSuspend(ctx, "a", false, false)
	n := cloud.patchCount()
	c.reconcileEconoSuspend(ctx, "a", false, false)
	if cloud.patchCount() != n {
		t.Error("tried again")
	}
}

// The level is sent again when the broker has not taken it.
func TestTheLevelIsSentAgain(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	c := New(resilientDeps(t, &stubCloud{devices: devicesJSON(rdev, "climateControl")}, b))
	ctx := context.Background()
	c.PublishOnline(ctx)
	b.refuse("daikin/connected")
	c.pollOnce(ctx)
	b.refuse("")
	c.pollOnce(ctx)
	if got, _ := b.retained("daikin/connected"); got != "2" {
		t.Errorf("connected = %q, want 2", got)
	}
}

// An item without a value is cleared once per connection, not at every poll.
func TestAnEmptyItemIsClearedOnce(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	c := New(resilientDeps(t, &stubCloud{}, b))
	ctx := context.Background()
	const topic = "daikin/status/dev1/climateControl/schedule_next_change"
	for range 3 {
		c.publishState(ctx, topic, nil)
	}
	if n := b.publishesOf(topic); n != 1 {
		t.Errorf("cleared %d times, want once", n)
	}
	c.PublishOnline(ctx)
	c.publishState(ctx, topic, nil)
	if n := b.publishesOf(topic); n != 2 {
		t.Errorf("cleared %d times with a second connection, want twice", n)
	}
	c.publishState(ctx, topic, "x")
	c.publishState(ctx, topic, nil)
	if got, _ := b.retained(topic); got != "" {
		t.Errorf("a value published since then stays: %q", got)
	}
}

// The search for the topics of older releases is repeated when it could not
// look.
func TestTheLegacySweepIsRepeated(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	const old = "daikin/dev1/climateControl/power/state"
	b.retain(old, "on")
	c := New(resilientDeps(t, &stubCloud{devices: devicesJSON(rdev, "climateControl")}, b))
	c.collectWindow = time.Millisecond
	ctx := context.Background()
	c.deps.HASS = nil
	c.pollOnce(ctx)
	b.refuseSubs = 10
	c.maybeSweepLegacy(ctx)
	b.refuseSubs = 0
	c.maybeSweepLegacy(ctx)
	if got, _ := b.retained(old); got != "" {
		t.Errorf("the old topic still holds %q", got)
	}
	n := len(b.log())
	c.maybeSweepLegacy(ctx)
	if len(b.log()) != n {
		t.Error("a sweep that was complete is repeated")
	}
}

// An entity whose value this mode does not have, or that one answer leaves out,
// stays in the document: Home Assistant would delete it.
func TestAnEntityWithoutAValueStays(t *testing.T) {
	t.Parallel()
	whole, err := os.ReadFile("../process/testdata/heatpump-tank.json")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.LoadFile("../../characteristics.yaml")
	if err != nil {
		t.Fatal(err)
	}
	const setpoint = "leaving_water_offset"
	for name, later := range map[string]json.RawMessage{
		"another mode":           bytes.Replace(whole, []byte(`"value": "heating"`), []byte(`"value": "fanOnly"`), 1),
		"a characteristic short": bytes.Replace(whole, []byte(`"temperatureControl"`), []byte(`"somethingElse"`), 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if bytes.Equal(whole, later) {
				t.Fatal("the fixture did not change")
			}
			b := newOutageBroker()
			cloud := &stubCloud{devices: whole}
			d := resilientDeps(t, cloud, b)
			d.Catalog = cat
			c := New(d)
			c.collectWindow = time.Millisecond
			ctx := context.Background()
			c.pollOnce(ctx)
			topic, doc := documentOf(t, b)
			if component(t, doc, setpoint) == nil {
				t.Fatalf("no setpoint in %s", doc)
			}
			cloud.devices = later
			c.pollOnce(ctx)
			waitForSweep(t, c)
			if doc, _ = b.retained(topic); component(t, doc, setpoint) == nil {
				t.Errorf("the setpoint was removed: %s", doc)
			}
			// Also after a restart in that state.
			c = New(d)
			c.collectWindow = time.Millisecond
			c.pollOnce(ctx)
			waitForSweep(t, c)
			if doc, _ = b.retained(topic); name == "another mode" && component(t, doc, setpoint) == nil {
				t.Errorf("the setpoint was removed after a restart: %s", doc)
			}
		})
	}
}

// A command that waited behind a cloud that hangs is not carried out minutes
// later.
func TestAnOldCommandIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newOutageBroker()
		cloud := &slowCloud{stubCloud: stubCloud{devices: devicesJSON(rdev, "climateControl")}}
		c := New(resilientDeps(t, cloud, b))
		running(t, c)
		time.Sleep(5 * time.Second)
		const topic = "daikin/set/dev1/climateControl/power"
		b.send("daikin/set/+/+/+", topic, "off")
		synctest.Wait()
		b.send("daikin/set/+/+/+", topic, "on")
		time.Sleep(10 * time.Minute)
		if n := cloud.patchCount(); n != 1 {
			t.Errorf("%d writes, want only the first command's", n)
		}
	})
}

// slowCloud takes three minutes for a write.
type slowCloud struct{ stubCloud }

func (s *slowCloud) Patch(ctx context.Context, d, e, ch string, v any, p string) error {
	time.Sleep(3 * time.Minute)
	return s.stubCloud.Patch(ctx, d, e, ch, v, p)
}

// A unit renamed in the app gets its new name without a new connection.
func TestARenamedUnitGetsItsName(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	cloud := &stubCloud{devices: bytes.Replace(devicesJSON(rdev, "climateControl"),
		[]byte(`"onOffMode"`), []byte(`"name": {"value": "Study"}, "onOffMode"`), 1)}
	c := New(resilientDeps(t, cloud, b))
	c.collectWindow = time.Millisecond
	ctx := context.Background()
	c.pollOnce(ctx)
	topic, doc := documentOf(t, b)
	if !strings.Contains(doc, "Study") {
		t.Fatalf("no name in %s", doc)
	}
	cloud.devices = bytes.Replace(cloud.devices, []byte("Study"), []byte("Nursery"), 1)
	c.pollOnce(ctx)
	waitForSweep(t, c)
	if doc, _ = b.retained(topic); !strings.Contains(doc, "Nursery") {
		t.Errorf("the document keeps the old name: %s", doc)
	}
}

// A counter that starts again after a repair is shown from where it is; a zero
// or one low value is not believed.
func TestAnEnergyCounterThatStartsAgain(t *testing.T) {
	t.Parallel()
	b := newStubMQTT()
	c := localReadCoordinator(t, newStubMQTT(), b)
	c.climateEmbedded["dev1"] = "climateControl"
	for _, s := range []struct {
		wh   string
		want float64
	}{{"5000", 5}, {"0", 5}, {"10", 5}, {"5010", 5.01}, {"10", 5.01}, {"20", 5.01}, {"30", 0.03}, {"40", 0.04}} {
		c.publishLocalState(context.Background(), "dev1",
			faikinDoc(t, strings.Replace(realFaikinState, `"energy":772600`, `"energy":`+s.wh, 1)))
		if got, _ := b.val(t, "daikin/status/dev1/climateControl/energy_total"); got != s.want {
			t.Errorf("after %s Wh: %v kWh, want %v", s.wh, got, s.want)
		}
	}
}

// The day's requests are spent when the bridge starts: the cloud answers, so the
// last values stay on screen as they do without a restart.
func TestAStartWithASpentQuotaKeepsTheValues(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	cloud := &stubCloud{getErr: client.ErrRateLimited}
	c := New(resilientDeps(t, cloud, b))
	ctx := context.Background()
	c.PublishOnline(ctx)
	c.pollOnce(ctx)
	if got, _ := b.retained("daikin/connected"); got != "2" {
		t.Errorf("connected = %q, want 2", got)
	}
}

// The list of devices over a restart: a device that left the account while the
// bridge was stopped goes offline, and one another instance published does not.
func TestADeviceThatLeftWhileStoppedGoesOffline(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	store := devstore.New(filepath.Join(t.TempDir(), devstore.FileName))
	cloud := &stubCloud{devices: outdoorDevicesJSON("OD1", "a", "b")}
	d := resilientDeps(t, cloud, b)
	d.Devices = store
	ctx := context.Background()
	New(d).pollOnce(ctx)
	b.retain("daikin/status/other/online", `{"val":true,"ts":1,"lc":1}`)

	cloud.devices = outdoorDevicesJSON("OD1", "a")
	c := New(d)
	b.refuse("daikin/status/b/")
	c.pollOnce(ctx)
	c.pollOnce(ctx)
	b.refuse("") // the first attempt was lost
	c.pollOnce(ctx)
	if got := b.val(t, "daikin/status/b/online"); got != false {
		t.Errorf("online = %v, want false", got)
	}
	if got := b.val(t, "daikin/status/other/online"); got != true {
		t.Errorf("online of a device this bridge never had = %v", got)
	}
	if known, err := store.Load(); err != nil || len(known) != 1 || known["a"].Outdoor != "OD1" {
		t.Errorf("stored devices = %+v, %v", known, err)
	}
}

// Local mode after a restart while the cloud is away: the module's values are
// shown and its unit takes commands. A device the cloud serves waits.
func TestLocalModeStartsWithoutTheCloud(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, fk := newOutageBroker(), newOutageBroker()
		fk.retain("state/AC", realFaikinState)
		store := devstore.New(filepath.Join(t.TempDir(), devstore.FileName))
		if err := store.Save(map[string]devstore.Device{rdev: {Climate: "cc", Outdoor: "OD1"}, "dev2": {Climate: "cc"}}); err != nil {
			t.Fatal(err)
		}
		d := resilientDeps(t, &stubCloud{getErr: errors.New("no route to host")}, b)
		d.Cfg.LocalMode, d.Cfg.LocalFaikinPrefix = true, "Faikout"
		d.Cfg.LocalDeviceMap = map[string]string{rdev: "AC"}
		d.FaikinMQTT, d.Devices = fk, store
		c := New(d)
		running(t, c)
		time.Sleep(20 * time.Second)
		if got, _ := b.retained("daikin/connected"); got != "2" {
			t.Errorf("connected = %q, want 2", got)
		}
		if got := b.val(t, "daikin/status/dev1/cc/room_temperature"); got != 21.0 {
			t.Errorf("room temperature = %v, want the module's", got)
		}
		b.send("daikin/set/+/+/+", "daikin/set/dev1/cc/power", "off")
		time.Sleep(time.Second)
		if got, _ := fk.retained("command/AC/power"); got != "" || fk.publishesOf("command/AC/power") != 1 {
			t.Errorf("the module got %d commands", fk.publishesOf("command/AC/power"))
		}
		if err := c.ApplySchedule(t.Context(), schedule.Target{DeviceID: "dev2"}, schedule.Action{Power: schedule.PowerOff}); !errors.Is(err, schedule.ErrDeviceUnknown) {
			t.Errorf("a schedule for a cloud device before its first poll: %v", err)
		}
	})
}

// The schedule engine hears about a write of its own that did not arrive, and
// about a command that replaces it.
func TestTheEngineHearsAboutItsWrites(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"the cloud is away":    {errors.New("timeout"), 1},
		"a server error":       {&client.StatusError{Status: 503}, 1},
		"the cloud refuses it": {&client.StatusError{Status: 400}, 0},
		"no such device":       {client.ErrUnknownPoint, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cloud := &stubCloud{devices: devicesJSON(rdev, "climateControl")}
			c := newCoordinator(t, cloud, newStubMQTT())
			eng := &stubScheduler{}
			c.AttachScheduler(eng)
			ctx := context.Background()
			c.pollOnce(ctx)
			cloud.patchErr = tc.err
			if err := c.ApplySchedule(ctx, schedule.Target{DeviceID: rdev}, schedule.Action{Power: schedule.PowerOff}); err != nil {
				t.Fatal(err)
			}
			req := <-c.writes
			c.noteManual(req)
			c.handleWrite(ctx, req)
			if len(eng.failed) != tc.want || len(eng.manual) != 0 {
				t.Errorf("failed %v, manual %v; want %d failures", eng.failed, eng.manual, tc.want)
			}
			if err := c.Submit(rdev, "climateControl", "power", "on"); err != nil {
				t.Fatal(err)
			}
			req = <-c.writes
			n := len(eng.failed)
			c.noteManual(req)
			c.handleWrite(ctx, req)
			if len(eng.failed) != n || len(eng.manual) != 1 || eng.manual[0] != rdev {
				t.Errorf("after a command: failed %v, manual %v", eng.failed, eng.manual)
			}
		})
	}
}

// A run without schedules, because their file cannot be read, leaves their
// document on the broker: the entities and what the user made of them stay.
func TestTheSchedulesDocumentStaysWithoutAnEngine(t *testing.T) {
	t.Parallel()
	b := newOutageBroker()
	ctx := context.Background()
	d := resilientDeps(t, &stubCloud{devices: devicesJSON(rdev, "climateControl")}, b)
	first := New(d)
	doc := schedule.NewDocument()
	doc.Schedules = []schedule.Schedule{{ID: "werktag", Name: "Werktag"}}
	first.AttachScheduler(&stubScheduler{doc: doc})
	first.PublishOnline(ctx)
	first.pollOnce(ctx)
	const topic = "homeassistant/device/daikin_scheduler/config"
	before, ok := b.retained(topic)
	if !ok || before == "" {
		t.Fatal("no document for the schedules")
	}
	second := New(d)
	second.PublishOnline(ctx)
	second.pollOnce(ctx)
	if after, _ := b.retained(topic); after != before {
		t.Errorf("the document is now %q", after)
	}
}
