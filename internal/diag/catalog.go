// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

// Package diag is this bridge's part of the diagnostic reports
// (go-bridgeui diagreport): its codes and their guided steps, the
// classifier that reads a report's error into a code, the typed error data
// of a step, the attempts that become connection reports, the environment
// every report carries, and where the reports are kept.
// notes/diagreport-facts.md names the signal behind every code.
package diag

import "github.com/SukramJ/go-bridgeui/diagreport"

// The codes of this bridge. A code once published keeps its meaning.
const (
	// CodeCatalogInvalid: characteristics.yaml could not be read.
	CodeCatalogInvalid diagreport.Code = "catalog-invalid"
	// CodeScheduleInvalid: the schedule engine could not start.
	CodeScheduleInvalid diagreport.Code = "schedule-invalid"
	// CodeOAuthClientMissing: CLIENT_ID or CLIENT_SECRET is not set; the
	// bridge runs idle.
	CodeOAuthClientMissing diagreport.Code = "oauth-client-missing"
	// CodeOAuthReauthRequired: no token, a dead refresh token, or ONECTA
	// refusing the token after a refresh.
	CodeOAuthReauthRequired diagreport.Code = "oauth-reauth-required"
	// CodeCloudRateLimited: ONECTA answered 429; the quota is spent.
	CodeCloudRateLimited diagreport.Code = "cloud-rate-limited"
	// CodeCloudCircuitOpen: the client stopped asking after repeated
	// server errors.
	CodeCloudCircuitOpen diagreport.Code = "cloud-circuit-open"
	// CodeCloudUnreachable: ONECTA did not answer.
	CodeCloudUnreachable diagreport.Code = "cloud-unreachable"
	// CodeCloudServerError: ONECTA answered with a server error (5xx).
	CodeCloudServerError diagreport.Code = "cloud-server-error"
	// CodeCloudBadResponse: ONECTA answered with another status or with
	// data the bridge cannot read.
	CodeCloudBadResponse diagreport.Code = "cloud-bad-response"
	// CodeFaikinUnreachable: a Faikin module's Last Will says it is gone.
	CodeFaikinUnreachable diagreport.Code = "faikin-unreachable"
	// CodeFaikinUnitOffline: a Faikin module reports its serial link to
	// the indoor unit down.
	CodeFaikinUnitOffline diagreport.Code = "faikin-unit-offline"
	// CodeFaikinWriteFailed: a command to a Faikin module could not be
	// sent.
	CodeFaikinWriteFailed diagreport.Code = "faikin-write-failed"
	// CodeWriteQueueFull: more commands arrived than the write queue
	// holds.
	CodeWriteQueueFull diagreport.Code = "write-queue-full"
	// CodeNotSettable: the command names a characteristic the catalog
	// does not mark settable.
	CodeNotSettable diagreport.Code = "characteristic-not-settable"
	// CodeWriteRefused: ONECTA refused the PATCH (4xx).
	CodeWriteRefused diagreport.Code = "write-refused"
)

// The guided step ids of this bridge's codes.
const (
	GuideSetClient      = "set-oauth-client"
	GuideReauthorize    = "reauthorize"
	GuideWaitQuota      = "wait-quota"
	GuideRaiseInterval  = "raise-poll-interval"
	GuideCheckInternet  = "check-internet"
	GuideWaitReconnect  = "wait-reconnect"
	GuideCheckCatalog   = "check-catalog"
	GuideCheckSchedule  = "check-schedule"
	GuideCheckFaikin    = "check-faikin"
	GuideCheckIndoor    = "check-indoor-unit"
	GuideSlowAutomation = "slow-automation"
	GuideCheckUnitState = "check-unit-state"
)

var (
	issue     = diagreport.Guide{ID: diagreport.GuideReportIssue, Text: "Open an issue with this report."}
	clientG   = diagreport.Guide{ID: GuideSetClient, Text: "Set CLIENT_ID and CLIENT_SECRET from your app in the Daikin Developer Portal (add-on: client_id, client_secret)."}
	reauth    = diagreport.Guide{ID: GuideReauthorize, Text: "Authorize the bridge again: web UI → Connect to Daikin, or daikin2mqtt-util auth."}
	quota     = diagreport.Guide{ID: GuideWaitQuota, Text: "Wait until the ONECTA quota resets (the report shows the remaining requests and Retry-After)."}
	interval  = diagreport.Guide{ID: GuideRaiseInterval, Text: "Raise REFRESH_DAY_INTERVAL / REFRESH_NIGHT_INTERVAL, and check automations that press refresh or send commands often."}
	internet  = diagreport.Guide{ID: GuideCheckInternet, Text: "Check the bridge's internet connection and DNS; ONECTA may also be down for a while."}
	reconnect = diagreport.Guide{ID: GuideWaitReconnect, Text: "Wait: the bridge retries on its own."}
	catalogG  = diagreport.Guide{ID: GuideCheckCatalog, Text: "Check characteristics.yaml: restore the shipped file if you changed it."}
	schedule  = diagreport.Guide{ID: GuideCheckSchedule, Text: "Check SCHEDULE_STORE_PATH and SCHEDULE_TIMEZONE; move a broken schedules.json aside."}
	faikin    = diagreport.Guide{ID: GuideCheckFaikin, Text: "Check that the Faikin module is powered, on Wi-Fi and connected to the Faikin MQTT broker (LOCAL_FAIKIN_*)."}
	indoor    = diagreport.Guide{ID: GuideCheckIndoor, Text: "Check the indoor unit's power and the Faikin module's cable to it."}
	slowDown  = diagreport.Guide{ID: GuideSlowAutomation, Text: "Check automations that send many commands at once; the bridge sends them one at a time."}
	unitState = diagreport.Guide{ID: GuideCheckUnitState, Text: "Check the unit's state in the ONECTA app: some settings only change in some modes."}
)

// Catalog returns this bridge's codes; they extend the common catalog.
func Catalog() diagreport.Catalog {
	c := diagreport.Catalog{}
	for _, e := range []diagreport.Entry{
		{Code: CodeCatalogInvalid, Responsibility: diagreport.ResponsibilityUser, Summary: "The characteristics catalog (characteristics.yaml) could not be read.", Steps: []diagreport.Guide{catalogG}},
		{Code: CodeScheduleInvalid, Responsibility: diagreport.ResponsibilityUser, Summary: "The weekly schedules could not be loaded.", Steps: []diagreport.Guide{schedule}},
		{Code: CodeOAuthClientMissing, Responsibility: diagreport.ResponsibilityUser, Summary: "The Daikin app credentials are not set; the bridge waits idle.", Steps: []diagreport.Guide{clientG}},
		{Code: CodeOAuthReauthRequired, Responsibility: diagreport.ResponsibilityUser, Summary: "The bridge has no valid authorization for ONECTA.", Steps: []diagreport.Guide{reauth}},
		{Code: CodeCloudRateLimited, Responsibility: diagreport.ResponsibilityVendor, Summary: "ONECTA's request quota is spent.", Steps: []diagreport.Guide{quota, interval}},
		{Code: CodeCloudCircuitOpen, Responsibility: diagreport.ResponsibilityVendor, Summary: "ONECTA failed repeatedly; the bridge pauses its requests.", Steps: []diagreport.Guide{reconnect, internet}},
		{Code: CodeCloudUnreachable, Responsibility: diagreport.ResponsibilityEnvironment, Summary: "ONECTA could not be reached.", Steps: []diagreport.Guide{internet, reconnect}},
		{Code: CodeCloudServerError, Responsibility: diagreport.ResponsibilityVendor, Summary: "ONECTA answered with a server error.", Steps: []diagreport.Guide{reconnect}},
		{Code: CodeCloudBadResponse, Responsibility: diagreport.ResponsibilityBridge, Summary: "ONECTA answered in a way the bridge cannot use.", Steps: []diagreport.Guide{issue}},
		{Code: CodeFaikinUnreachable, Responsibility: diagreport.ResponsibilityEnvironment, Summary: "The Faikin module is gone from its broker.", Steps: []diagreport.Guide{faikin}},
		{Code: CodeFaikinUnitOffline, Responsibility: diagreport.ResponsibilityDevice, Summary: "The Faikin module cannot reach the indoor unit.", Steps: []diagreport.Guide{indoor, faikin}},
		{Code: CodeFaikinWriteFailed, Responsibility: diagreport.ResponsibilityEnvironment, Summary: "The command could not be sent to the Faikin module.", Steps: []diagreport.Guide{faikin, reconnect}},
		{Code: CodeWriteQueueFull, Responsibility: diagreport.ResponsibilityUser, Summary: "More commands arrived than the bridge can queue; some were dropped.", Steps: []diagreport.Guide{slowDown}},
		{Code: CodeNotSettable, Responsibility: diagreport.ResponsibilityUser, Summary: "The command names a value that cannot be set.", Steps: []diagreport.Guide{issue}},
		{Code: CodeWriteRefused, Responsibility: diagreport.ResponsibilityVendor, Summary: "ONECTA refused the change.", Steps: []diagreport.Guide{unitState, issue}},
	} {
		c[e.Code] = e
	}
	return c
}
