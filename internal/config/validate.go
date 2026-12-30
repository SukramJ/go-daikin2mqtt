// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	hatopic "sukramj.dev/go-hamqtt/topic"
)

// ValidationError is returned by [Validate] when the loaded config fails
// one or more range or shape checks. The Issues slice contains
// human-readable problem descriptions in declaration order so the caller
// can log them all in one shot.
type ValidationError struct {
	Issues []string
	// Config is the refused configuration, for the caller that has to keep
	// its secrets and names out of what it says about the error.
	Config *Config
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	if len(e.Issues) == 1 {
		return "config: " + e.Issues[0]
	}
	return fmt.Sprintf("config: %d validation issue(s):\n  - %s",
		len(e.Issues), strings.Join(e.Issues, "\n  - "))
}

// allowedLanguages is the set of UI / HA display languages the daemon
// ships translations for. English is the canonical fallback.
var allowedLanguages = map[string]bool{
	"en": true,
	"de": true,
}

// Validate checks the post-defaults config and returns a
// [*ValidationError] aggregating every problem.
func Validate(c *Config) error {
	var issues []string
	add := func(format string, args ...any) {
		issues = append(issues, fmt.Sprintf(format, args...))
	}

	// --- Daikin cloud (OAuth2) ---
	// CLIENT_ID / CLIENT_SECRET are intentionally NOT required here: a fresh
	// Home Assistant add-on install has them empty, and a fatal config error
	// would crash-loop before the operator can configure them. The daemon
	// instead starts unconfigured (web UI up, auth reported as "not
	// configured"); see [Config.CredentialsConfigured] and the startup warning
	// in cmd/daikin2mqtt. They are still required for actual cloud access.
	if u, err := url.Parse(c.RedirectURI); err != nil || u.Scheme == "" || u.Host == "" {
		add("REDIRECT_URI must be an absolute URL, got %q", c.RedirectURI)
	}
	if err := validateHostPort(c.OAuthCallbackBind); err != nil {
		add("OAUTH_CALLBACK_BIND %v", err)
	}

	// --- Polling / rate limiting ---
	rangeCheck := func(name string, v, lo, hi int) {
		if v < lo || v > hi {
			add("%s must be %d..%d seconds, got %d", name, lo, hi, v)
		}
	}
	rangeCheck("REFRESH_DAY_INTERVAL", c.RefreshDayInterval, 30, 86400)
	rangeCheck("REFRESH_NIGHT_INTERVAL", c.RefreshNightInterval, 30, 86400)
	rangeCheck("SCAN_IGNORE", c.ScanIgnore, 0, 600)
	if c.DayStartHour < 0 || c.DayStartHour > 23 {
		add("DAY_START_HOUR must be 0..23, got %d", c.DayStartHour)
	}
	if c.DayEndHour < 1 || c.DayEndHour > 24 {
		add("DAY_END_HOUR must be 1..24, got %d", c.DayEndHour)
	}

	// --- MQTT ---
	if c.MQTTServer == "" {
		add("MQTT_SERVER is required")
	}
	if c.MQTTPort < 1 || c.MQTTPort > 65535 {
		add("MQTT_PORT must be 1..65535, got %d", c.MQTTPort)
	}
	// A CA with verification off would never be consulted; refuse the pair
	// rather than let the operator believe the CA protects the link.
	if c.MQTTTLSCA != "" && c.MQTTTLSInsecure {
		add("MQTT_TLS_CA and MQTT_TLS_INSECURE are mutually exclusive: with verification off the CA is never consulted")
	}
	if c.MQTTTopic == "" {
		add("MQTT_TOPIC is required")
	} else if _, err := hatopic.NewSmartHomeMultiLevel(c.MQTTTopic); err != nil {
		// A wildcard, NUL or a leading `$` makes every topic of the tree
		// unpublishable; a `/` is accepted (an existing multi-level root keeps
		// working) and logged at start as outside mqtt-smarthome 2.0 §3.
		add("MQTT_TOPIC %v", err)
	}
	if c.MQTTStatsInterval != nil && (*c.MQTTStatsInterval < 0 || *c.MQTTStatsInterval > 86400) {
		add("MQTT_STATS_INTERVAL must be 0..86400 seconds, got %d", *c.MQTTStatsInterval)
	}
	// A client id is what the broker keys the session on. Whitespace inside
	// it is legal on the wire but is almost always a paste accident, and the
	// resulting takeover loop names nothing in any log, so it is refused here
	// rather than at 3am.
	if strings.TrimSpace(c.MQTTClientID) == "" {
		add("MQTT_CLIENT_ID must not be blank")
	} else if strings.ContainsFunc(c.MQTTClientID, unicode.IsSpace) {
		add("MQTT_CLIENT_ID must not contain whitespace, got %q", c.MQTTClientID)
	}

	// --- Diagnostic web UI ---
	// Only meaningful when the server is enabled; an unused bind address
	// shouldn't block startup of a pure-MQTT deployment.
	if c.WebEnable {
		if err := validateHostPort(c.WebBind); err != nil {
			add("WEB_BIND %v", err)
		}
		// Basic auth is all-or-nothing: a username without a password (or
		// vice versa) is almost certainly a config mistake.
		if (c.WebUser == "") != (c.WebPassword == "") {
			add("WEB_USER and WEB_PASSWORD must both be set or both be empty")
		}
		if err := validateHostNames(c.WebAllowedHosts); err != nil {
			add("WEB_ALLOWED_HOSTS %v", err)
		}
		if _, err := c.WebTrustedProxies.Prefixes(); err != nil {
			add("WEB_TRUSTED_PROXIES %v", err)
		}
		if _, err := c.WebAllowedPeers.Prefixes(); err != nil {
			add("WEB_ALLOWED_PEERS %v", err)
		}
	}

	// --- Localisation ---
	if !allowedLanguages[c.Language] {
		add("LANGUAGE must be one of [de en], got %q", c.Language)
	}

	// --- Local-first control ---
	// Only enforced when LOCAL_MODE is on; an unused local config shouldn't
	// block a pure-cloud deployment.
	if c.LocalMode {
		if c.LocalFaikinPort < 1 || c.LocalFaikinPort > 65535 {
			add("LOCAL_FAIKIN_PORT must be 1..65535, got %d", c.LocalFaikinPort)
		}
		if c.LocalFaikinServer == "" && c.MQTTServer == "" {
			add("LOCAL_MODE is on but neither LOCAL_FAIKIN_SERVER nor MQTT_SERVER is set")
		}
		if len(c.LocalDeviceMap) == 0 {
			add("LOCAL_MODE is on but LOCAL_DEVICE_MAP is empty (no device → Faikin host mapping)")
		}
	}

	// --- Weekly schedules ---
	// Only enforced when the scheduler is on, so an unused setting cannot block
	// startup of an installation that does not use it.
	if c.ScheduleEnable {
		rangeCheck("SCHEDULE_CATCHUP", c.ScheduleCatchup, 0, 86400)
		if c.ScheduleTimezone != "" {
			if _, err := time.LoadLocation(c.ScheduleTimezone); err != nil {
				add("SCHEDULE_TIMEZONE %q is not a known IANA zone: %v", c.ScheduleTimezone, err)
			}
		}
	}

	if len(issues) > 0 {
		return &ValidationError{Issues: issues, Config: c}
	}
	return nil
}

// validateHostPort checks that s is a "host:port" with a port in 1..65535.
// An empty host (":8080") is accepted and means "all interfaces".
func validateHostPort(s string) error {
	_, port, err := net.SplitHostPort(s)
	if err != nil {
		return fmt.Errorf("must be host:port, got %q: %w", s, err)
	}
	p, perr := strconv.Atoi(port)
	if perr != nil || p < 1 || p > 65535 {
		return fmt.Errorf("port must be 1..65535, got %q", port)
	}
	return nil
}
