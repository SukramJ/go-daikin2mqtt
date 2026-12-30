// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package config

import "strings"

// Default values applied when the YAML omits a field. Mandatory fields
// (the cloud credentials and MQTT server) have no default and are caught
// by [Validate] when missing.
const (
	// DefaultRedirectURI / DefaultOAuthCallbackBind keep first-time auth
	// working out of the box on a host where the operator runs a browser
	// locally. Both must be consistent with the redirect URI registered in
	// the Daikin Developer Portal.
	DefaultRedirectURI       = "http://localhost:8080/callback"
	DefaultOAuthCallbackBind = "127.0.0.1:8080"

	// The polling plan fits into the 200 calls a day ONECTA allows. The window
	// from 7 to 22 is 15 hours, at six polls an hour 90 calls; the remaining 9
	// hours at two an hour are 18. That makes 108 polls a day and leaves 92
	// calls for commands, refreshes by hand and retries. The cloud client stops
	// polling at a fifth of the day's calls (client.ErrBudgetReserve). Polling every ten
	// minutes around the clock would take 144.
	DefaultDayStartHour         = 7
	DefaultDayEndHour           = 22
	DefaultRefreshNightInterval = 30 * 60 // seconds
	DefaultRefreshDayInterval   = 10 * 60 // seconds

	DefaultMQTTPort = 1883
	// DefaultMQTTTLSPort is the IANA-registered MQTT-over-TLS port, the
	// MQTT_PORT default while MQTT_TLS is on.
	DefaultMQTTTLSPort  = 8883
	DefaultMQTTLogin    = ""
	DefaultMQTTPassword = ""
	// DefaultMQTTStatsInterval is mqtt-smarthome 2.0's own default for
	// `<name>/maintenance/stats`, in seconds.
	DefaultMQTTStatsInterval = 60

	DefaultHASSEnable    = false
	DefaultHASSBaseTopic = "homeassistant"

	// DefaultWebBind binds the optional UI to localhost only. Operators who
	// want LAN access set WEB_BIND: 0.0.0.0:8080 explicitly.
	DefaultWebBind = "127.0.0.1:8080"

	// DefaultLanguage is the fallback UI / HA display language.
	DefaultLanguage = "en"

	// DefaultLocalFaikinPort / DefaultLocalFaikinPrefix match the revk Faikin
	// firmware defaults: plain MQTT on 1883 and the app name "Faikout". The
	// prefix is deprecated and ignored, see [Config.LocalFaikinPrefix].
	DefaultLocalFaikinPort   = 1883
	DefaultLocalFaikinPrefix = "Faikout"

	// DefaultScanIgnore is the pause between a write and the next poll, in
	// seconds. The daemon remembers the mode and power it wrote, because the
	// address of a setpoint contains the mode. A poll that overtakes the change
	// in the cloud would replace both by the old ones, and nothing corrects that
	// before the next poll, ten minutes or more later. Half a minute is shorter
	// than either polling interval, so a write costs one poll at most.
	DefaultScanIgnore = 30

	// DefaultScheduleCatchup is one scheduling slot: a restart inside the slot
	// that just started still establishes its state, while anything older is
	// left alone because a manual change may have happened since.
	DefaultScheduleCatchup = 1800
)

// Normalize is [applyDefaults] under the name the rest of the repository uses
// for it.
//
// Exported so that the one boundary property another package has to be able to
// check can be checked against the REAL normalisation rather than against a
// second spelling of it: the discovery prefix and the MQTT topic root must come
// out of here in the one form both go-hamqtt and internal/hass read the same
// way. See TestTheTwoPlanesAgreeOnTheDiscoveryPrefix.
func (c *Config) Normalize() { applyDefaults(c) }

// applyDefaults fills in any field whose YAML+env round left it at its
// zero value with the documented default. Connection parameters without a
// default are left at zero and caught by [Validate].
func applyDefaults(c *Config) {
	if c.RedirectURI == "" {
		c.RedirectURI = DefaultRedirectURI
	}
	if c.OAuthCallbackBind == "" {
		c.OAuthCallbackBind = DefaultOAuthCallbackBind
	}
	// DayStartHour/DayEndHour: 0 is a legitimate hour, so only default when
	// both are zero (i.e. the field was omitted entirely).
	if c.DayStartHour == 0 && c.DayEndHour == 0 {
		c.DayStartHour = DefaultDayStartHour
		c.DayEndHour = DefaultDayEndHour
	}
	if c.RefreshNightInterval == 0 {
		c.RefreshNightInterval = DefaultRefreshNightInterval
	}
	if c.RefreshDayInterval == 0 {
		c.RefreshDayInterval = DefaultRefreshDayInterval
	}
	if c.ScanIgnore == 0 {
		c.ScanIgnore = DefaultScanIgnore
	}
	// Only an unset port is defaulted, so an explicit MQTT_PORT wins over
	// the TLS-dependent default.
	if c.MQTTPort == 0 {
		c.MQTTPort = DefaultMQTTPort
		if c.MQTTTLS {
			c.MQTTPort = DefaultMQTTTLSPort
		}
	}
	// Both topic roots are trimmed of surrounding slashes BEFORE the empty
	// check, so "/" normalises to the default rather than to an empty root.
	//
	// Two inputs would otherwise split the discovery tree in two. Empty:
	// publisher.New substitutes discovery.DefaultPrefix ("homeassistant") and
	// internal/hass uses the empty string verbatim, which would put the device
	// documents and this daemon's own discovery filter on different trees.
	// Trailing slash: the library's topicPrefix trims one and internal/layout
	// does not, so HASS_BASE_TOPIC="homeassistant/" would have the runtime
	// publish "homeassistant/device/…" while this package looked under
	// "homeassistant//…". An empty MQTT level is legal and DISTINCT, so the two
	// never meet. Normalising at the boundary means there is only one spelling
	// for both packages to agree on.
	c.MQTTTopic = strings.Trim(c.MQTTTopic, "/")
	c.HASSBaseTopic = strings.Trim(c.HASSBaseTopic, "/")
	if c.MQTTTopic == "" {
		c.MQTTTopic = TopicRoot
	}
	if c.MQTTClientID == "" {
		c.MQTTClientID = DefaultMQTTClientID
	}
	if c.HASSBaseTopic == "" {
		c.HASSBaseTopic = DefaultHASSBaseTopic
	}
	if c.WebBind == "" {
		c.WebBind = DefaultWebBind
	}
	if c.Language == "" {
		c.Language = DefaultLanguage
	}
	if c.LocalFaikinPort == 0 {
		c.LocalFaikinPort = DefaultLocalFaikinPort
		// The Faikin broker falls back to the main broker's host. Without
		// TLS both ports default to 1883 and the main connection is reused.
		// With MQTT_TLS the main port becomes 8883, and a 1883 default here
		// would open a second, plaintext connection to the same broker —
		// carrying the main credentials in the clear, which is exactly what
		// MQTT_TLS was set to prevent. So while the Faikin broker is
		// entirely unconfigured it IS the main broker, port included, and
		// the TLS connection is shared. An explicit LOCAL_FAIKIN_PORT or
		// LOCAL_FAIKIN_SERVER still wins (and stays plain MQTT).
		if c.MQTTTLS && c.LocalFaikinServer == "" {
			c.LocalFaikinPort = c.MQTTPort
		}
	}
	if c.LocalFaikinPrefix == "" {
		c.LocalFaikinPrefix = DefaultLocalFaikinPrefix
	}
	if c.ScheduleCatchup == 0 {
		c.ScheduleCatchup = DefaultScheduleCatchup
	}
}
