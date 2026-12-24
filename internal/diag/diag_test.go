// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package diag

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"
	"sukramj.dev/go-mqtt"
	"sukramj.dev/go-mqtt/protocol"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
)

func memReports(t *testing.T, secrets ...string) (*diagreport.Store, *slog.Logger) {
	t.Helper()
	red := diagreport.NewRedactor(secrets...)
	red.AddSecretKey(SecretKeys...)
	capture := diagreport.NewCapture(slog.DiscardHandler, diagreport.CaptureOptions{Redactor: red})
	st, err := diagreport.Open(diagreport.Options{
		Bridge: Bridge(), Capture: capture, Catalog: Catalog(),
		Classifiers: []diagreport.Classifier{Classify}, Describe: Describe,
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, slog.New(capture)
}

// waitReports waits until kind has n reports and returns them.
func waitReports(t *testing.T, st *diagreport.Store, kind diagreport.Kind, n int) []*diagreport.Report {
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

func netErr() error {
	return fmt.Errorf("client: get request: %w", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")})
}

func status(method string, code int) error {
	return fmt.Errorf("wrapped: %w", &client.StatusError{Method: method, Status: code})
}

func TestClassify(t *testing.T) {
	startup := func(step string) *diagreport.Report {
		return &diagreport.Report{Kind: diagreport.KindStartup, Steps: []diagreport.Step{
			{Name: StepConfig, Result: diagreport.StepSucceeded},
			{Name: step, Result: diagreport.StepFailed},
		}}
	}
	conn := &diagreport.Report{Kind: diagreport.KindConnection, Subject: Subject}
	cmd := &diagreport.Report{Kind: diagreport.KindCommand, Subject: "dev1"}
	for _, tc := range []struct {
		name string
		r    *diagreport.Report
		err  error
		want diagreport.Code
	}{
		{"config", startup(StepConfig), &config.ValidationError{Issues: []string{"MQTT_SERVER: required"}}, diagreport.CodeConfigInvalid},
		{"catalog", startup(StepCatalog), errors.New("catalog: open characteristics.yaml"), CodeCatalogInvalid},
		{"schedule", startup(StepSchedule), errors.New("schedule: unknown time zone"), CodeScheduleInvalid},
		{"mqtt auth", startup(StepMQTT), &mqtt.ReasonError{Code: protocol.BadUserNameOrPassword}, diagreport.CodeMQTTAuthRefused},
		{"faikin broker", startup(StepFaikin), &net.OpError{Op: "dial", Err: errors.New("refused")}, diagreport.CodeMQTTUnreachable},
		{"reauth", conn, fmt.Errorf("%w: invalid_grant", auth.ErrReauthRequired), CodeOAuthReauthRequired},
		{"no token", conn, errors.Join(auth.ErrReauthRequired, auth.ErrNoToken), CodeOAuthReauthRequired},
		{"401", conn, status("GET", 401), CodeOAuthReauthRequired},
		{"rate", conn, fmt.Errorf("%w: GET gateway-devices", client.ErrRateLimited), CodeCloudRateLimited},
		{"circuit", conn, client.ErrCircuitOpen, CodeCloudCircuitOpen},
		{"5xx", conn, status("GET", 503), CodeCloudServerError},
		{"4xx", conn, status("GET", 404), CodeCloudBadResponse},
		{"parse", conn, BadData(errors.New("model: decode device array")), CodeCloudBadResponse},
		{"net", conn, netErr(), CodeCloudUnreachable},
		{"faikin gone", conn, ErrFaikinGone, CodeFaikinUnreachable},
		{"faikin unit", conn, ErrFaikinUnitOffline, CodeFaikinUnitOffline},
		{"not settable", cmd, &Refusal{Event: "coordinator.write_not_settable"}, CodeNotSettable},
		{"queue", cmd, &Refusal{Event: "coordinator.write_queue_full"}, CodeWriteQueueFull},
		{"unroutable", cmd, &Refusal{Event: "coordinator.write_bad_value"}, diagreport.CodeCommandUnroutable},
		{"patch refused", cmd, status("PATCH", 400), CodeWriteRefused},
		{"patch 5xx", cmd, status("PATCH", 502), CodeCloudServerError},
		{"patch 401", cmd, status("PATCH", 401), CodeOAuthReauthRequired},
		{"patch rate", cmd, client.ErrRateLimited, CodeCloudRateLimited},
		{"faikin write", cmd, FaikinWrite(errors.New("not connected")), CodeFaikinWriteFailed},
	} {
		got, ev, ok := Classify(tc.r, tc.err)
		if !ok || got != tc.want || len(ev) == 0 {
			t.Errorf("%s: got %q %v %v, want %q", tc.name, got, ev, ok, tc.want)
		}
	}
	if _, _, ok := Classify(conn, errors.New("other")); ok {
		t.Error("an unknown error was classified")
	}
	// A start without credentials succeeds, and still says why it idles.
	idle := &diagreport.Report{Kind: diagreport.KindStartup, Findings: []diagreport.Finding{
		{Check: CheckCredentials, Result: diagreport.FindingWarn, Detail: "not set"},
	}}
	if got, _, ok := Classify(idle, nil); !ok || got != CodeOAuthClientMissing {
		t.Errorf("idle start: %q %v", got, ok)
	}
	idle.Findings[0].Result = diagreport.FindingOK
	if _, _, ok := Classify(idle, nil); ok {
		t.Error("a start with credentials was classified")
	}
}

func TestMarkedKeepsText(t *testing.T) {
	inner := errors.New("model: decode device array: unexpected EOF")
	if err := BadData(inner); err.Error() != inner.Error() || !errors.Is(err, ErrBadData) || !errors.Is(err, inner) {
		t.Errorf("BadData: %v", err)
	}
	if s := (&client.StatusError{}).Error(); s != "" {
		t.Errorf("zero StatusError text %q", s)
	}
}

func TestDescribe(t *testing.T) {
	if se := Describe(status("PATCH", 400)); se == nil || se.Class != "StatusError" || se.Status != "400" || se.Code != "PATCH" {
		t.Errorf("status: %+v", se)
	}
	if se := Describe(&Refusal{Event: "coordinator.write_no_mode"}); se == nil || se.Code != "coordinator.write_no_mode" {
		t.Errorf("refusal: %+v", se)
	}
	if se := Describe(fmt.Errorf("x: %w", client.ErrRateLimited)); se == nil || se.Class != "ErrRateLimited" {
		t.Errorf("sentinel: %+v", se)
	}
	if se := Describe(errors.New("plain")); se != nil {
		t.Errorf("plain: %+v", se)
	}
}

func TestCatalogComplete(t *testing.T) {
	for code, e := range Catalog() {
		if e.Code != code || e.Summary == "" || len(e.Steps) == 0 || e.Responsibility == "" {
			t.Errorf("%s: incomplete entry %+v", code, e)
		}
	}
}

func TestDir(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"DAIKIN_DATA_DIR": "data", "XDG_STATE_HOME": "x", "HOME": "h"}, filepath.Join("data", "diagreports")},
		{map[string]string{"XDG_STATE_HOME": "x", "HOME": "h"}, filepath.Join("x", "daikin2mqtt", "diagreports")},
		{map[string]string{"HOME": "h"}, filepath.Join("h", ".local", "state", "daikin2mqtt", "diagreports")},
		{map[string]string{}, ""},
	} {
		if got := Dir(func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("Dir(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
}

func TestEnvironmentKeepsSecrets(t *testing.T) {
	cfg := &config.Config{ClientID: "client-id-1", ClientSecret: "client-secret-1", MQTTPassword: "mqtt-pass", WebPassword: "web-pass", MQTTServer: "broker.lan"}
	for _, a := range Environment(func() *config.Config { return cfg })() {
		for _, s := range []string{"client-secret-1", "mqtt-pass", "web-pass", "broker.lan"} {
			if strings.Contains(a.Value, s) {
				t.Errorf("%s carries %q", a.Key, s)
			}
		}
	}
}

// A poll's failure is a report at the second in a row; a dead token or a
// spent quota at once; a recovery and the retries record nothing.
func TestAttemptsReportRules(t *testing.T) {
	st, _ := memReports(t)
	a := &Attempts{Store: st, FailAfter: 2, Immediate: func(err error) bool { return errors.Is(err, client.ErrRateLimited) }}
	poll := Attempt{Subject: Subject, Step: StepPoll}
	count := func() int { return len(st.List(diagreport.KindConnection)) }

	a.Attempt(poll)(nil) // first: start
	waitReports(t, st, diagreport.KindConnection, 1)
	a.Attempt(poll)(netErr())
	if count() != 1 {
		t.Fatalf("one failure cut a report: %d", count())
	}
	a.Attempt(poll)(netErr())
	waitReports(t, st, diagreport.KindConnection, 2)
	a.Attempt(poll)(netErr())
	a.Attempt(poll)(nil)
	if count() != 2 {
		t.Fatalf("retries or the recovery cut a report: %d", count())
	}
	a.Attempt(poll)(client.ErrRateLimited, diagreport.Attr{Key: "ratelimit_remaining_day", Value: "0/200"})
	rs := waitReports(t, st, diagreport.KindConnection, 3)
	var rate *diagreport.Report
	for _, r := range rs {
		if r.Diagnosis.Code == CodeCloudRateLimited {
			rate = r
		}
	}
	if rate == nil || len(rate.Steps) != 1 || !strings.Contains(fmt.Sprint(rate.Steps[0].Attrs), "0/200") {
		t.Fatalf("no immediate rate-limit report with the counters: %+v", rs)
	}
}

// No rendering of a report carries a secret, and the public one no
// identifier of the device.
func TestReportsKeepSecrets(t *testing.T) {
	const secret, access, refresh, password = "client-secret-abcdef", "eyJhbGciOi.access.token", "refresh-token-xyz123", "mqtt-pass-123"
	const devID, serial, mac = "6f3c1c2e-1111-2222-3333-444455556666", "E000123456", "02:00:5e:00:00:78"
	st, logger := memReports(t, secret, access, refresh, password)
	a := &Attempts{Store: st, FailAfter: 1}
	done := a.Attempt(Attempt{Subject: devID, Model: "dx23", Step: StepFaikinState, Identifiers: []string{devID, serial, mac, "living-room"}})
	logger.Warn("coordinator.local_parse_failed", slog.String("device", devID),
		slog.String("note", "secret "+secret+" access "+access+" refresh "+refresh+" password="+password),
		slog.String("refresh_token", refresh), slog.String("serial", serial), slog.String("mac", mac))
	done(ErrFaikinGone)
	r := waitReports(t, st, diagreport.KindConnection, 1)[0]
	full, err := r.JSON(diagreport.Full)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := r.JSON(diagreport.Public)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{string(full), string(pub), r.Markdown(diagreport.Full), r.Issue()} {
		for _, sec := range []string{secret, access, refresh, password} {
			if strings.Contains(s, sec) {
				t.Fatalf("a rendering carries secret %q", sec)
			}
		}
	}
	if !strings.Contains(string(full), "coordinator.local_parse_failed") {
		t.Fatal("the full report misses the log record")
	}
	for _, id := range []string{devID, serial, mac, "living-room"} {
		if strings.Contains(string(pub), id) || strings.Contains(r.Issue(), id) {
			t.Fatalf("the public report carries identifier %q", id)
		}
	}
}
