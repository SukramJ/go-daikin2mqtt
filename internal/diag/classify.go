// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package diag

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"

	"github.com/SukramJ/go-bridgeui/diagreport"
	"sukramj.dev/go-mqtt"
	"sukramj.dev/go-mqtt/protocol"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/auth"
	"github.com/SukramJ/go-daikin2mqtt/internal/daikin/client"
)

// The step names of the reports; Classify reads which one failed.
const (
	StepConfig   = "config"
	StepCatalog  = "catalog"
	StepMQTT     = "mqtt"
	StepFaikin   = "faikin-mqtt"
	StepSchedule = "schedule"
	// StepPoll is a cloud poll's step, StepFaikinState a Faikin state
	// document's.
	StepPoll        = "poll"
	StepFaikinState = "faikin-state"
	// StepSet is the one step of a command report.
	StepSet = "set"
)

// CheckCredentials is the start report's finding for CLIENT_ID and
// CLIENT_SECRET.
const CheckCredentials = "oauth-client" //nolint:gosec // G101: a check name, not a credential.

// CheckSchedules is the start report's finding for a schedules file that cannot
// be used.
const CheckSchedules = "schedules"

// The errors the coordinator and the Faikin path report with.
var (
	// ErrBadData: ONECTA's answer did not parse.
	ErrBadData = errors.New("cloud: unreadable data")
	// ErrFaikinWrite: a command could not be published to a Faikin module.
	ErrFaikinWrite = errors.New("faikin: write failed")
	// ErrFaikinGone: a Faikin module's Last Will ({"up":false}).
	ErrFaikinGone = errors.New("faikin: module offline")
	// ErrFaikinUnitOffline: the module reports its serial link down.
	ErrFaikinUnitOffline = errors.New("faikin: indoor unit offline")
)

// marked is err with a class and its own text.
type marked struct{ class, err error }

func (e marked) Error() string   { return e.err.Error() }
func (e marked) Unwrap() []error { return []error{e.class, e.err} }

// BadData marks err as [ErrBadData], keeping its text.
func BadData(err error) error { return marked{ErrBadData, err} }

// FaikinWrite marks err as [ErrFaikinWrite], keeping its text.
func FaikinWrite(err error) error { return marked{ErrFaikinWrite, err} }

// Refusal is a command the bridge refused itself, named by its log event.
type Refusal struct{ Event string }

func (r *Refusal) Error() string { return "refused: " + r.Event }

// refusalCodes classes the refusal events (coordinator rejectWrite).
var refusalCodes = map[string]diagreport.Code{
	"coordinator.write_not_settable": CodeNotSettable,
	"coordinator.write_queue_full":   CodeWriteQueueFull,
}

// Classify reads this bridge's failures into its codes and the common ones:
// the start by its failed step or its credentials finding, a poll or a
// Faikin state by its error, a command by its refusal or the cloud's error.
func Classify(r *diagreport.Report, err error) (diagreport.Code, []string, bool) {
	if r.Kind == diagreport.KindStartup && err == nil {
		for _, f := range r.Findings {
			if f.Check == CheckCredentials && f.Result != diagreport.FindingOK {
				return CodeOAuthClientMissing, []string{f.Detail}, true
			}
		}
	}
	if err == nil {
		return "", nil, false
	}
	ev := []string{err.Error()}
	switch r.Kind {
	case diagreport.KindStartup:
		switch failedStep(r) {
		case StepConfig:
			return diagreport.CodeConfigInvalid, configEvidence(err), true
		case StepCatalog:
			return CodeCatalogInvalid, ev, true
		case StepSchedule:
			return CodeScheduleInvalid, ev, true
		case StepMQTT:
			return mqttCode(err, "")
		case StepFaikin:
			return mqttCode(err, "Faikin broker: ")
		}
	case diagreport.KindConnection:
		return upstreamCode(err)
	case diagreport.KindCommand:
		if rf, ok := errors.AsType[*Refusal](err); ok {
			if code, known := refusalCodes[rf.Event]; known {
				return code, []string{rf.Event}, true
			}
			return diagreport.CodeCommandUnroutable, []string{rf.Event}, true
		}
		if se, ok := errors.AsType[*client.StatusError](err); ok && se.Method == http.MethodPatch && se.Status < 500 && se.Status != http.StatusUnauthorized {
			return CodeWriteRefused, ev, true
		}
		if errors.Is(err, client.ErrUnknownPoint) {
			return diagreport.CodeCommandUnroutable, ev, true
		}
		return upstreamCode(err)
	case diagreport.KindDiscovery, diagreport.KindDevice, diagreport.KindRecording:
		// The built-in rules'.
	}
	return "", nil, false
}

// upstreamCode classifies an error of ONECTA, the token or a Faikin
// module.
func upstreamCode(err error) (diagreport.Code, []string, bool) {
	ev := []string{err.Error()}
	switch {
	case errors.Is(err, auth.ErrReauthRequired), errors.Is(err, auth.ErrNoToken):
		return CodeOAuthReauthRequired, ev, true
	case errors.Is(err, client.ErrRateLimited):
		return CodeCloudRateLimited, ev, true
	case errors.Is(err, client.ErrCircuitOpen):
		return CodeCloudCircuitOpen, ev, true
	case errors.Is(err, ErrBadData):
		return CodeCloudBadResponse, ev, true
	case errors.Is(err, ErrFaikinGone):
		return CodeFaikinUnreachable, ev, true
	case errors.Is(err, ErrFaikinUnitOffline):
		return CodeFaikinUnitOffline, ev, true
	case errors.Is(err, ErrFaikinWrite):
		return CodeFaikinWriteFailed, ev, true
	}
	if se, ok := errors.AsType[*client.StatusError](err); ok {
		switch {
		case se.Status == http.StatusUnauthorized:
			return CodeOAuthReauthRequired, ev, true
		case se.Status >= 500:
			return CodeCloudServerError, ev, true
		default:
			return CodeCloudBadResponse, ev, true
		}
	}
	if isNet(err) {
		return CodeCloudUnreachable, ev, true
	}
	return "", nil, false
}

// failedStep names the last failed step of r, "" when none failed.
func failedStep(r *diagreport.Report) string {
	for i := len(r.Steps) - 1; i >= 0; i-- {
		if r.Steps[i].Result == diagreport.StepFailed {
			return r.Steps[i].Name
		}
	}
	return ""
}

func configEvidence(err error) []string {
	if ve, ok := errors.AsType[*config.ValidationError](err); ok {
		return append([]string(nil), ve.Issues...)
	}
	return []string{err.Error()}
}

func mqttCode(err error, prefix string) (diagreport.Code, []string, bool) {
	if re, ok := errors.AsType[*mqtt.ReasonError](err); ok {
		ev := []string{prefix + "broker reason code 0x" + strconv.FormatUint(uint64(re.Code), 16) + " " + re.Code.String()}
		if re.Code == protocol.NotAuthorized || re.Code == protocol.BadUserNameOrPassword {
			return diagreport.CodeMQTTAuthRefused, ev, true
		}
		return diagreport.CodeInternal, ev, true
	}
	if isTLS(err) {
		return diagreport.CodeMQTTTLS, []string{prefix + err.Error()}, true
	}
	if isNet(err) {
		return diagreport.CodeMQTTUnreachable, []string{prefix + err.Error()}, true
	}
	return "", nil, false
}

func isTLS(err error) bool {
	if errors.Is(err, mqtt.ErrInvalidCAFile) {
		return true
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return true
	}
	if _, ok := errors.AsType[tls.AlertError](err); ok {
		return true
	}
	_, ok := errors.AsType[tls.RecordHeaderError](err)
	return ok
}

func isNet(err error) bool {
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return true
	}
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return true
	}
	return errors.Is(err, os.ErrDeadlineExceeded)
}

// Describe adds the typed fields of this bridge's errors to a step's
// error: ONECTA's HTTP status, the broker's reason code, the sentinel, the
// network operation.
func Describe(err error) *diagreport.StepError {
	if se, ok := errors.AsType[*client.StatusError](err); ok {
		return &diagreport.StepError{Class: "StatusError", Status: strconv.Itoa(se.Status), Code: se.Method, Message: err.Error()}
	}
	if re, ok := errors.AsType[*mqtt.ReasonError](err); ok {
		return &diagreport.StepError{
			Class: "ReasonError", Status: fmt.Sprintf("0x%02x %s", byte(re.Code), re.Code), Code: re.Packet, Message: err.Error(),
		}
	}
	if rf, ok := errors.AsType[*Refusal](err); ok {
		return &diagreport.StepError{Class: "Refusal", Code: rf.Event, Message: err.Error()}
	}
	for _, s := range []struct {
		err   error
		class string
	}{
		{auth.ErrReauthRequired, "ErrReauthRequired"},
		{auth.ErrNoToken, "ErrNoToken"},
		{client.ErrRateLimited, "ErrRateLimited"},
		{client.ErrCircuitOpen, "ErrCircuitOpen"},
		{client.ErrUnknownPoint, "ErrUnknownPoint"},
		{ErrBadData, "ErrBadData"},
		{ErrFaikinGone, "ErrFaikinGone"},
		{ErrFaikinUnitOffline, "ErrFaikinUnitOffline"},
		{ErrFaikinWrite, "ErrFaikinWrite"},
	} {
		if errors.Is(err, s.err) {
			return &diagreport.StepError{Class: s.class, Message: err.Error()}
		}
	}
	if oe, ok := errors.AsType[*net.OpError](err); ok {
		return &diagreport.StepError{Class: "net.OpError", Code: oe.Op, Message: err.Error()}
	}
	return nil
}
