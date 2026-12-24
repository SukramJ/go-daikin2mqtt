// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package coordinator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	bridgeui "github.com/SukramJ/go-bridgeui"
	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
	"github.com/SukramJ/go-daikin2mqtt/internal/diag"
	"github.com/SukramJ/go-daikin2mqtt/internal/faikin"
)

// withReports is a coordinator over cloud whose reports land in memory and
// whose log feeds them.
func withReports(t *testing.T, cloud *stubCloud) (*Coordinator, *diagreport.Store) {
	t.Helper()
	red := diagreport.NewRedactor()
	capture := diagreport.NewCapture(slog.DiscardHandler, diagreport.CaptureOptions{Redactor: red})
	st, err := diagreport.Open(diagreport.Options{
		Bridge: diag.Bridge(), Capture: capture, Catalog: diag.Catalog(),
		Classifiers: []diagreport.Classifier{diag.Classify}, Describe: diag.Describe,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := New(Deps{
		Cfg: testConfig(), Client: cloud, MQTT: newStubMQTT(), Catalog: loadTestCatalog(t),
		Logger: slog.New(capture), Clock: fixedClock(), Reports: st,
	})
	return c, st
}

func reportsOf(t *testing.T, st *diagreport.Store, kind diagreport.Kind, n int) []*diagreport.Report {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if l := st.List(kind); len(l) >= n {
			out := make([]*diagreport.Report, 0, len(l))
			for i := range l {
				r, err := st.Get(l[i].ID)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, r)
			}
			return out
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("fewer than %d %s reports: %d", n, kind, len(st.List(kind)))
	return nil
}

func shortFollow(t *testing.T) {
	t.Helper()
	old := commandFollow
	commandFollow = 10 * time.Millisecond
	t.Cleanup(func() { commandFollow = old })
}

func TestCommandReportCodes(t *testing.T) {
	shortFollow(t)
	const dev, emb = "dev1", "climateControl"
	for _, tc := range []struct {
		name     string
		patchErr error
		topic    string
		payload  string
		want     diagreport.Code
	}{
		{"not settable", nil, "room_temperature", "21", diag.CodeNotSettable},
		{"bad value", nil, "operation_mode", "boiling", diagreport.CodeCommandUnroutable},
		{"patch refused", &client.StatusError{Method: "PATCH", Status: 400, Body: `{"message":"READ_ONLY_CHARACTERISTIC"}`}, "power", "false", diag.CodeWriteRefused},
		{"patch rate", fmt.Errorf("%w: PATCH", client.ErrRateLimited), "power", "false", diag.CodeCloudRateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cloud := &stubCloud{devices: devicesJSON(dev, emb), patchErr: tc.patchErr}
			c, st := withReports(t, cloud)
			c.pollOnce(context.Background())
			c.handleWrite(context.Background(), writeReq{deviceID: dev, embeddedID: emb, topic: tc.topic, payload: tc.payload})
			r := reportsOf(t, st, diagreport.KindCommand, 1)[0]
			if r.Diagnosis.Code != tc.want {
				t.Fatalf("code %q, want %q", r.Diagnosis.Code, tc.want)
			}
			if r.Subject != dev || r.Model != "test-model" {
				t.Errorf("subject %q model %q", r.Subject, r.Model)
			}
			if !slices.ContainsFunc(r.Log, func(l diagreport.LogRecord) bool {
				return l.Level == "WARN" && strings.HasPrefix(l.Message, "coordinator.")
			}) {
				t.Errorf("the report misses the refusal's log line: %+v", r.Log)
			}
		})
	}
}

// The readback shows the characteristic as the last poll had it; a second
// refusal while the first report is open adds none.
func TestCommandReportReadbackAndOnePerDevice(t *testing.T) {
	shortFollow(t)
	const dev, emb = "dev1", "climateControl"
	cloud := &stubCloud{devices: devicesJSON(dev, emb), patchErr: &client.StatusError{Method: "PATCH", Status: 422}}
	c, st := withReports(t, cloud)
	c.pollOnce(context.Background())
	req := writeReq{deviceID: dev, embeddedID: emb, topic: "power", payload: "false"}
	c.handleWrite(context.Background(), req)
	c.handleWrite(context.Background(), req)
	r := reportsOf(t, st, diagreport.KindCommand, 1)[0]
	time.Sleep(50 * time.Millisecond)
	if n := len(st.List(diagreport.KindCommand)); n != 1 {
		t.Fatalf("%d command reports, want 1", n)
	}
	if len(r.Sections) != 1 || !strings.Contains(fmt.Sprint(r.Sections[0].Attrs), `"on"`) {
		t.Fatalf("readback: %+v", r.Sections)
	}
}

func netFailure() error {
	return fmt.Errorf("client: get: %w", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("unreachable")})
}

// The first poll is a start report; one failure is none, the second is.
func TestPollAttempts(t *testing.T) {
	const dev, emb = "dev1", "climateControl"
	cloud := &stubCloud{devices: devicesJSON(dev, emb)}
	c, st := withReports(t, cloud)
	c.pollOnce(context.Background())
	reportsOf(t, st, diagreport.KindConnection, 1)
	cloud.getErr = netFailure()
	c.pollOnce(context.Background())
	if n := len(st.List(diagreport.KindConnection)); n != 1 {
		t.Fatalf("one failure cut a report: %d", n)
	}
	c.pollOnce(context.Background())
	rs := reportsOf(t, st, diagreport.KindConnection, 2)
	if !slices.ContainsFunc(rs, func(r *diagreport.Report) bool { return r.Diagnosis.Code == diag.CodeCloudUnreachable }) {
		t.Fatalf("no cloud-unreachable report: %+v", rs)
	}
	cloud.getErr = fmt.Errorf("%w: skip", client.ErrScanIgnore)
	c.pollOnce(context.Background())
	if n := len(st.List(diagreport.KindConnection)); n != 2 {
		t.Fatalf("a SCAN_IGNORE skip cut a report: %d", n)
	}
}

func TestFaikinStateAttempts(t *testing.T) {
	const dev = "dev1"
	c, st := withReports(t, &stubCloud{})
	down := false
	c.faikinState(dev, &faikin.State{Up: &down})
	r := reportsOf(t, st, diagreport.KindConnection, 1)[0]
	if r.Diagnosis.Code != diag.CodeFaikinUnreachable || r.Subject != dev {
		t.Fatalf("Last Will: %q %q", r.Diagnosis.Code, r.Subject)
	}
	c.faikinState(dev, &faikin.State{}) // heartbeat: no attempt
	c.faikinState(dev, &faikin.State{HasAC: true, Online: false})
	if n := len(st.List(diagreport.KindConnection)); n != 1 {
		t.Fatalf("a heartbeat or a failure run cut a report: %d", n)
	}
	c.faikinState(dev, &faikin.State{HasAC: true, Online: true})
	if n := len(st.List(diagreport.KindConnection)); n != 1 {
		t.Fatalf("the recovery cut a report: %d", n)
	}
}

func TestDeviceProfileCoverage(t *testing.T) {
	const dev, emb = "dev1", "climateControl"
	c, _ := withReports(t, &stubCloud{devices: devicesJSON(dev, emb)})
	o := c.Onboarding()
	if _, _, err := o.DeviceProfile(context.Background(), dev); err == nil {
		t.Fatal("a profile before the first poll")
	}
	c.pollOnce(context.Background())
	model, p, err := o.DeviceProfile(context.Background(), dev)
	if err != nil {
		t.Fatal(err)
	}
	if model != "test-model" || !p.Known {
		t.Fatalf("model %q known %v", model, p.Known)
	}
	cov := map[string]diagreport.Coverage{}
	for _, cp := range p.Capabilities {
		cov[cp.Key] = cp.Coverage
	}
	for key, want := range map[string]diagreport.Coverage{
		"climateControl.onOffMode":     diagreport.CoverageCurated,
		"climateControl.operationMode": diagreport.CoverageCurated,
		"climateControl.sensoryData":   diagreport.CoverageCurated,
	} {
		if cov[key] != want {
			t.Errorf("%s: %q, want %q (%v)", key, cov[key], want, cov)
		}
	}
	for _, cp := range p.Capabilities {
		if cp.Key == "climateControl.onOffMode" && cp.Access != "readwrite" {
			t.Errorf("onOffMode access %q", cp.Access)
		}
	}
}

func TestDeviceProfileUnknown(t *testing.T) {
	const dev, emb = "dev1", "climateControl"
	doc := strings.Replace(string(devicesJSON(dev, emb)), `"onOffMode"`, `"isHolidayModeActive": {"value": false}, "onOffMode"`, 1)
	c, _ := withReports(t, &stubCloud{devices: []byte(doc)})
	c.pollOnce(context.Background())
	_, p, err := c.Onboarding().DeviceProfile(context.Background(), dev)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(p.Capabilities, func(cp diagreport.Capability) bool { return cp.Key == "climateControl.isHolidayModeActive" })
	if i < 0 || p.Capabilities[i].Coverage != diagreport.CoverageUnknown {
		t.Fatalf("no unknown capability: %+v", p.Capabilities)
	}
}

func TestWatchFeedsChanges(t *testing.T) {
	const dev, emb = "dev1", "climateControl"
	cloud := &stubCloud{devices: devicesJSON(dev, emb)}
	c, st := withReports(t, cloud)
	c.pollOnce(context.Background())
	o := c.Onboarding()
	id, err := st.StartRecording(t.Context(), diagreport.Begin{Subject: dev}, time.Minute,
		func(ctx context.Context, rec *diagreport.Recorder) ([]diagreport.Attr, time.Duration, func(), error) {
			return o.Watch(ctx, dev, rec)
		})
	if err != nil {
		t.Fatal(err)
	}
	cloud.devices = []byte(strings.Replace(string(devicesJSON(dev, emb)), `"onOffMode": {"value": "on"`, `"onOffMode": {"value": "off"`, 1))
	c.pollOnce(context.Background())
	c.pollOnce(context.Background()) // unchanged: no change
	rep, err := st.StopRecording(id, "user")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Recording == nil || len(rep.Recording.Baseline) == 0 {
		t.Fatalf("no baseline: %+v", rep.Recording)
	}
	if got := rep.Recording.Changes; len(got) != 1 || !strings.HasSuffix(got[0].Key, "climateControl.onOffMode") || got[0].From != `"on"` || got[0].To != `"off"` {
		t.Fatalf("changes %+v", got)
	}
	if want := c.deps.Cfg.PollInterval(12).Milliseconds(); rep.Recording.IntervalMS != want {
		t.Fatalf("interval %d, want %d", rep.Recording.IntervalMS, want)
	}
	if _, _, _, err := o.Watch(t.Context(), "NOPE", nil); !errors.Is(err, bridgeui.ErrUnknownDevice) {
		t.Fatalf("unknown device: %v", err)
	}
}
