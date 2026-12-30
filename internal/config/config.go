// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

// Package config holds the daemon's runtime settings.
//
// Values flow: YAML file → env overrides (DAIKIN_* prefix) → defaults →
// validation. The result is a single typed [Config] the rest of the
// daemon reads from.
//
// YAML keys are unprefixed (e.g. CLIENT_ID, MQTT_SERVER); the matching
// environment override prepends the DAIKIN_ prefix (DAIKIN_CLIENT_ID,
// DAIKIN_MQTT_SERVER). Keeping the YAML keys prefix-free avoids the
// awkward DAIKIN_DAIKIN_* doubling an in-YAML prefix would create.
package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// DeviceMap maps an ONECTA device ID to the Faikin host that controls it. It
// unmarshals from either a YAML mapping or an "id1=host1,id2=host2" string, so
// the same field works in config.yaml and via the DAIKIN_LOCAL_DEVICE_MAP env
// var / the HA add-on (both of which can only pass scalar strings).
type DeviceMap map[string]string

// UnmarshalYAML accepts a mapping node or a scalar "id=host,..." string.
func (m *DeviceMap) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.MappingNode:
		raw := map[string]string{}
		if err := node.Decode(&raw); err != nil {
			return err
		}
		*m = raw
	case yaml.ScalarNode:
		*m = parseDeviceMapString(node.Value)
	default:
		return fmt.Errorf("LOCAL_DEVICE_MAP must be a mapping or an \"id=host,...\" string")
	}
	return nil
}

// parseDeviceMapString parses "id1=host one,id2=host two" into a DeviceMap.
// Entries are comma- or semicolon-separated; keys are trimmed and host names
// keep their internal spaces (e.g. "Klima GA").
func parseDeviceMapString(s string) DeviceMap {
	m := DeviceMap{}
	for _, pair := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
		before, after, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		k := strings.TrimSpace(before)
		v := strings.TrimSpace(after)
		if k != "" && v != "" {
			m[k] = v
		}
	}
	return m
}

// Daemon-wide constants.
const (
	// DefaultMQTTClientID is the MQTT client identifier the bridge connects
	// with when MQTT_CLIENT_ID is unset. It is the value this daemon used
	// unconditionally before the key existed, so an installation that says
	// nothing keeps its session.
	DefaultMQTTClientID = "daikin2mqtt"
	// FaikinClientIDSuffix is appended to the resolved client id for the
	// second connection opened when the Faikin modules use a different
	// broker, so the two sessions never collide with each other.
	FaikinClientIDSuffix = "-faikin"
	// TopicRoot is the default MQTT topic root (overridable via MQTT_TOPIC).
	TopicRoot = "daikin"
	// EnvPrefix is the environment-variable override prefix.
	EnvPrefix = "DAIKIN_"
	// AppDirName is the per-user config/data directory name under XDG.
	AppDirName = "daikin2mqtt"
	// ConfigFile is the default config file name searched by [Locate].
	ConfigFile = "config.yaml"
	// TokenStoreFile is the default token-store file name under the app dir.
	TokenStoreFile = "token-store.json"
	// ScheduleStoreFile is the default schedule-store file name under the app dir.
	ScheduleStoreFile = "schedules.json"
)

// Config is the validated daemon configuration. Fields are flat to match
// the YAML keys 1:1 — grouping into sub-structs would force a custom
// unmarshaller for what is otherwise a trivial yaml.v3 decode.
//
// Interval fields are stored as plain seconds (matching the YAML) and
// surfaced as time.Duration through the helper methods below so callers
// never multiply by time.Second themselves.
type Config struct {
	// --- Daikin / ONECTA cloud (OAuth2) ---
	// ClientID / ClientSecret are the OAuth2 credentials issued by the Daikin
	// Developer Portal. They are required for any cloud access, but the daemon
	// still starts without them (a fresh add-on install has them empty) so the
	// operator can configure them via the UI rather than hitting a crash-loop;
	// see [Config.CredentialsConfigured].
	ClientID     string `yaml:"CLIENT_ID"`
	ClientSecret string `yaml:"CLIENT_SECRET"`
	// RedirectURI must match a redirect URI registered for the client in
	// the Daikin Developer Portal. It points at the daemon's OAuth callback
	// endpoint (served by the web UI when enabled, otherwise by a temporary
	// callback server during first-time authentication).
	RedirectURI string `yaml:"REDIRECT_URI"`
	// OAuthCallbackBind is the listen address "host:port" for the temporary
	// callback server used when the web UI is disabled. Ignored once a
	// valid refresh token is present.
	OAuthCallbackBind string `yaml:"OAUTH_CALLBACK_BIND"`
	// TokenStorePath is the file the rotated refresh token is persisted to.
	// Empty selects the XDG default (see [Config.ResolveTokenStorePath]).
	TokenStorePath string `yaml:"TOKEN_STORE_PATH"`

	// --- Polling / rate limiting (seconds) ---
	// DayStartHour / DayEndHour bound the "day" window [start, end) in local
	// hours (0..24).
	DayStartHour int `yaml:"DAY_START_HOUR"`
	DayEndHour   int `yaml:"DAY_END_HOUR"`
	// RefreshDayInterval is the time between two polls inside that window,
	// RefreshNightInterval outside it. How the defaults fit ONECTA's daily
	// limit is worked out at [DefaultRefreshDayInterval].
	RefreshNightInterval int `yaml:"REFRESH_NIGHT_INTERVAL"`
	RefreshDayInterval   int `yaml:"REFRESH_DAY_INTERVAL"`
	// ScanIgnore is the pause between a write and the next poll, see
	// [DefaultScanIgnore].
	ScanIgnore int `yaml:"SCAN_IGNORE"`

	// --- MQTT ---
	MQTTServer   string `yaml:"MQTT_SERVER"`
	MQTTPort     int    `yaml:"MQTT_PORT"`
	MQTTLogin    string `yaml:"MQTT_LOGIN"`
	MQTTPassword string `yaml:"MQTT_PASSWORD"`
	// MQTTTLS dials the main broker over tls:// instead of tcp://. With TLS
	// on, an unset MQTT_PORT defaults to 8883 instead of 1883; an explicit
	// MQTT_PORT always wins. It applies to the main broker only — the Faikin
	// broker connection stays plain MQTT (see [Config.FaikinSharesMainBroker]
	// for how the two meet).
	MQTTTLS bool `yaml:"MQTT_TLS"`
	// MQTTTLSInsecure skips verification of the main broker's certificate. It
	// leaves the link open to an active man-in-the-middle, so it is an
	// explicit operator opt-in only, never a default, and the daemon warns at
	// startup while it is on.
	MQTTTLSInsecure bool `yaml:"MQTT_TLS_INSECURE"`
	// MQTTTLSCA is the path of a PEM bundle of the CA certificate(s) the main
	// broker's certificate must chain to — for a broker signed by a private
	// CA. It replaces the system trust store for this connection. Empty uses
	// the system roots.
	MQTTTLSCA string `yaml:"MQTT_TLS_CA"`
	// MQTTTopic is the instance name every topic starts with (mqtt-smarthome
	// 2.0's `<name>`): `<name>/status/…`, `<name>/set/…`, `<name>/connected`.
	// It is the ONLY thing that keeps two instances apart on one broker:
	// two instances of this bridge with the same name write the same topics
	// and overwrite each other's `connected` and `info`, and nothing checks
	// it. Default [TopicRoot].
	MQTTTopic string `yaml:"MQTT_TOPIC"`
	// MQTTClientID is the client identifier presented in CONNECT. A broker
	// MUST disconnect an existing session when a second client presents the
	// same identifier (MQTT 3.1.1 §3.1.4 / 5.0 §3.1.4), so two daemons on
	// one broker — two ONECTA accounts, a staging instance, a migration
	// overlap — kick each other in a loop unless they differ here. Empty
	// defaults to [DefaultMQTTClientID], which is what this daemon used
	// before the key existed.
	MQTTClientID string `yaml:"MQTT_CLIENT_ID"`
	// MQTTMaintenance enables the mqtt-smarthome 2.0 maintenance topics:
	// `<name>/maintenance/set/loglevel`, `<name>/maintenance/set/restart` and
	// the periodic `<name>/maintenance/stats`. On by default (nil → true).
	// Anyone who may publish on the broker can then restart the daemon or
	// raise its log level — the broker's ACLs are the only gate; disable it on
	// a broker that cannot be secured. See [Config.MaintenanceEnabled].
	MQTTMaintenance *bool `yaml:"MQTT_MAINTENANCE"`
	// MQTTStatsInterval is how often (seconds) `<name>/maintenance/stats` is
	// published; 0 switches the topic off. Default 60 (nil → 60). See
	// [Config.StatsIntervalSeconds].
	MQTTStatsInterval *int `yaml:"MQTT_STATS_INTERVAL"`

	// --- Home Assistant ---
	HASSEnable    bool   `yaml:"HASS_ENABLE"`
	HASSBaseTopic string `yaml:"HASS_BASE_TOPIC"`

	// --- Diagnostic web UI (optional) ---
	// WebEnable toggles the embedded HTTP server. Off by default so the
	// daemon stays a pure MQTT bridge unless an operator opts in. When on,
	// the same server also hosts the OAuth callback endpoint.
	WebEnable bool `yaml:"WEB_ENABLE"`
	// WebBind is the listen address "host:port". Defaults to
	// 127.0.0.1:8080 — localhost-only — so enabling the UI never exposes it
	// to the network by accident.
	WebBind string `yaml:"WEB_BIND"`
	// WebUser / WebPassword enable HTTP Basic auth when both are set. Leave
	// both empty to serve without authentication (e.g. behind HA ingress or
	// a reverse proxy).
	WebUser     string `yaml:"WEB_USER"`
	WebPassword string `yaml:"WEB_PASSWORD"`
	// WebAllowedHosts are the names the page is opened by, without port. A
	// page without credentials answers requests for an IP address, localhost
	// and these names only.
	WebAllowedHosts StringList `yaml:"WEB_ALLOWED_HOSTS"`
	// WebTrustedProxies are the addresses or CIDR prefixes of proxies that
	// sign their users in, such as Home Assistant's Ingress; a request from
	// one of them may name any host.
	WebTrustedProxies StringList `yaml:"WEB_TRUSTED_PROXIES"`
	// WebAllowedPeers are the addresses or CIDR prefixes that may connect to
	// the page, with and without credentials. Empty lets every address in.
	WebAllowedPeers StringList `yaml:"WEB_ALLOWED_PEERS"`

	// --- Localisation ---
	// Language selects the UI / Home-Assistant display language: "en"
	// (default) or "de". It localises the web dashboard chrome and the
	// friendly names of HA entities; topics and entity_ids stay
	// language-independent.
	Language string `yaml:"LANGUAGE"`

	// --- Local-first control (Faikin / Faikout ESP32 modules) ---
	// LocalMode routes reads and writes through the indoor units' local Faikin
	// MQTT interface (revk/ESP32-Faikout) instead of the ONECTA cloud. It is a
	// global switch; the cloud path still serves what Faikin does not expose.
	// See [Config.LocalEnabled].
	LocalMode bool `yaml:"LOCAL_MODE"`
	// LocalFaikinServer / LocalFaikinPort address the MQTT broker the Faikin
	// modules publish to. An empty server defaults to MQTTServer (same broker).
	LocalFaikinServer string `yaml:"LOCAL_FAIKIN_SERVER"`
	LocalFaikinPort   int    `yaml:"LOCAL_FAIKIN_PORT"`
	// LocalFaikinLogin / LocalFaikinPassword authenticate to that broker. Empty
	// values fall back to MQTTLogin / MQTTPassword — the common case, where the
	// Faikin modules share the daemon's broker credentials.
	LocalFaikinLogin    string `yaml:"LOCAL_FAIKIN_LOGIN"`
	LocalFaikinPassword string `yaml:"LOCAL_FAIKIN_PASSWORD"`
	// LocalFaikinPrefix is deprecated and ignored: the Faikin command topic is
	// always `command/<host>/<suffix>` (the firmware convention), with no app
	// name in the path. Retained only so existing configs don't fail to load.
	LocalFaikinPrefix string `yaml:"LOCAL_FAIKIN_PREFIX"`
	// LocalDeviceMap maps an ONECTA device ID to the Faikin host name that
	// controls it (e.g. "00000000-…": "Klima GA"). Only mapped devices can be
	// driven locally; unmapped devices stay cloud-only even in local mode.
	LocalDeviceMap DeviceMap `yaml:"LOCAL_DEVICE_MAP"`

	// --- Multi-split outdoor-unit constraints ---
	// These govern settings that ONECTA exposes per indoor unit but that are
	// physically shared across all indoor units on one outdoor unit. All three
	// default to ON (nil → true); set false to disable. See the getter methods.
	//
	// MultiSplitModeSync propagates a heat/cool operationMode change to the
	// other indoor units of the same outdoor unit, since a standard multi-split
	// cannot cool and heat simultaneously (conflicting units go to standby).
	MultiSplitModeSync *bool `yaml:"MULTISPLIT_MODE_SYNC"`
	// MultiSplitOutdoorAggregate surfaces outdoor-shared settings (outdoor
	// silent, demand control) as a single entity per outdoor unit and fans
	// writes out to all member indoor units.
	MultiSplitOutdoorAggregate *bool `yaml:"MULTISPLIT_OUTDOOR_AGGREGATE"`
	// EnforceMutualExclusive clears the mutually-exclusive partner of a setting
	// (powerful ⇄ econo) when one is switched on.
	EnforceMutualExclusive *bool `yaml:"ENFORCE_MUTUAL_EXCLUSIVE"`

	// --- Weekly schedules ---
	// ScheduleEnable turns on the weekly programme: the engine, the REST routes
	// and the calendar section of the web UI. Off by default, so an existing
	// installation is unaffected until the operator opts in.
	ScheduleEnable bool `yaml:"SCHEDULE_ENABLE"`
	// ScheduleStorePath is the file the schedules are persisted to. Empty
	// selects the XDG default (see [Config.ResolveScheduleStorePath]).
	ScheduleStorePath string `yaml:"SCHEDULE_STORE_PATH"`
	// ScheduleTimezone is the IANA zone the schedules' wall-clock times are
	// interpreted in (e.g. "Europe/Berlin"). Empty uses the daemon's zone.
	ScheduleTimezone string `yaml:"SCHEDULE_TIMEZONE"`
	// ScheduleCatchup is how long (seconds) after a missed switch point (a
	// block start, a hand-back or a switch-off at a block's end) it is still
	// carried out — the window that lets a restart finish an
	// interrupted switch without overwriting a later manual change.
	ScheduleCatchup int `yaml:"SCHEDULE_CATCHUP"`

	// --- Misc ---
	Debug bool `yaml:"DEBUG"`
}

// MaintenanceEnabled reports whether the maintenance topics are on. Defaults
// to true when unset.
func (c *Config) MaintenanceEnabled() bool {
	return c.MQTTMaintenance == nil || *c.MQTTMaintenance
}

// StatsIntervalSeconds returns the maintenance stats interval in seconds, 0
// meaning off. Defaults to [DefaultMQTTStatsInterval] when unset.
func (c *Config) StatsIntervalSeconds() int {
	if c.MQTTStatsInterval == nil {
		return DefaultMQTTStatsInterval
	}
	return *c.MQTTStatsInterval
}

// ScheduleCatchupDuration returns ScheduleCatchup as a duration.
func (c *Config) ScheduleCatchupDuration() time.Duration {
	return time.Duration(c.ScheduleCatchup) * time.Second
}

// LocalEnabled reports whether local-first control is active and usable: the
// switch is on and at least one device is mapped to a Faikin host.
func (c *Config) LocalEnabled() bool {
	return c.LocalMode && len(c.LocalDeviceMap) > 0
}

// FaikinBrokerAddress returns the "host:port" of the Faikin MQTT broker,
// defaulting the host to MQTTServer when LOCAL_FAIKIN_SERVER is empty.
func (c *Config) FaikinBrokerAddress() string {
	host := c.LocalFaikinServer
	if host == "" {
		host = c.MQTTServer
	}
	return net.JoinHostPort(host, strconv.Itoa(c.LocalFaikinPort))
}

// FaikinLogin returns the effective Faikin broker username, falling back to the
// main MQTT username when LOCAL_FAIKIN_LOGIN is unset.
func (c *Config) FaikinLogin() string {
	if c.LocalFaikinLogin != "" {
		return c.LocalFaikinLogin
	}
	return c.MQTTLogin
}

// FaikinPassword returns the effective Faikin broker password, falling back to
// the main MQTT password when LOCAL_FAIKIN_PASSWORD is unset.
func (c *Config) FaikinPassword() string {
	if c.LocalFaikinPassword != "" {
		return c.LocalFaikinPassword
	}
	return c.MQTTPassword
}

// FaikinHost returns the Faikin host name that controls the given ONECTA device
// ID, or ("", false) when the device is not mapped for local control.
func (c *Config) FaikinHost(deviceID string) (string, bool) {
	h, ok := c.LocalDeviceMap[deviceID]
	return h, ok
}

// ModeSyncEnabled reports whether heat/cool mode changes propagate across an
// outdoor unit's indoor units. Defaults to true when unset.
func (c *Config) ModeSyncEnabled() bool {
	return c.MultiSplitModeSync == nil || *c.MultiSplitModeSync
}

// OutdoorAggregateEnabled reports whether outdoor-shared settings are surfaced
// once per outdoor unit with fan-out writes. Defaults to true when unset.
func (c *Config) OutdoorAggregateEnabled() bool {
	return c.MultiSplitOutdoorAggregate == nil || *c.MultiSplitOutdoorAggregate
}

// MutualExclusiveEnforced reports whether switching one of a mutually-exclusive
// pair (powerful ⇄ econo) on clears the other. Defaults to true when unset.
func (c *Config) MutualExclusiveEnforced() bool {
	return c.EnforceMutualExclusive == nil || *c.EnforceMutualExclusive
}

// FaikinSharesMainBroker reports whether the Faikin broker address equals the
// main MQTT broker, so the existing connection can be reused instead of opening
// a second one (the common case: the modules publish to the same broker).
//
// With MQTT_TLS on and neither LOCAL_FAIKIN_SERVER nor LOCAL_FAIKIN_PORT set,
// the defaults make the Faikin port follow MQTT_PORT (see applyDefaults), so
// this stays true and the Faikin traffic rides the main TLS connection instead
// of a second, plaintext one to the main broker's host.
func (c *Config) FaikinSharesMainBroker() bool {
	return c.FaikinBrokerAddress() == net.JoinHostPort(c.MQTTServer, strconv.Itoa(c.MQTTPort))
}

// MQTTBrokerURL is the URL the main broker client dials: tls:// when MQTT_TLS
// is on, tcp:// otherwise.
func (c *Config) MQTTBrokerURL() string {
	scheme := "tcp"
	if c.MQTTTLS {
		scheme = "tls"
	}
	return scheme + "://" + net.JoinHostPort(c.MQTTServer, strconv.Itoa(c.MQTTPort))
}

// FaikinBrokerURL is the URL a separate Faikin broker connection dials. It is
// always plain tcp://: MQTT_TLS covers the main broker only, and the Faikin
// modules themselves speak plain MQTT.
func (c *Config) FaikinBrokerURL() string {
	return "tcp://" + c.FaikinBrokerAddress()
}

// Warnings returns the config problems that are worth an operator's
// attention but do not stop the daemon: TLS options that have no effect
// because MQTT_TLS is off, certificate verification switched off, and a
// Faikin broker connection that stays plaintext while the main one is TLS.
func (c *Config) Warnings() []string {
	var out []string
	if !c.MQTTTLS {
		if c.MQTTTLSInsecure {
			out = append(out, "MQTT_TLS_INSECURE has no effect while MQTT_TLS is false")
		}
		if c.MQTTTLSCA != "" {
			out = append(out, "MQTT_TLS_CA has no effect while MQTT_TLS is false")
		}
		return out
	}
	if c.MQTTTLSInsecure {
		out = append(out, "MQTT_TLS_INSECURE is on: the broker certificate is NOT verified, the connection is open to a man-in-the-middle")
	}
	if c.LocalEnabled() && !c.FaikinSharesMainBroker() {
		out = append(out, "the Faikin broker connection to "+c.FaikinBrokerAddress()+
			" is plain MQTT (tcp://): MQTT_TLS applies to the main broker only")
	}
	return out
}

// CredentialsConfigured reports whether both OAuth client credentials are set.
// The daemon starts without them so a fresh install does not crash-loop, but
// no cloud access (auth, polling, writes) is possible until both are present.
func (c *Config) CredentialsConfigured() bool {
	return c.ClientID != "" && c.ClientSecret != ""
}

// RefreshDayIntervalDuration returns RefreshDayInterval as a duration.
func (c *Config) RefreshDayIntervalDuration() time.Duration {
	return time.Duration(c.RefreshDayInterval) * time.Second
}

// RefreshNightIntervalDuration returns RefreshNightInterval as a duration.
func (c *Config) RefreshNightIntervalDuration() time.Duration {
	return time.Duration(c.RefreshNightInterval) * time.Second
}

// ScanIgnoreDuration returns ScanIgnore as a duration.
func (c *Config) ScanIgnoreDuration() time.Duration {
	return time.Duration(c.ScanIgnore) * time.Second
}

// PollInterval returns the refresh interval that applies at hour h
// (local 0..23): the day interval inside [DayStartHour, DayEndHour),
// otherwise the night interval. Windows that wrap past midnight
// (start > end) are handled too.
func (c *Config) PollInterval(hour int) time.Duration {
	day := c.DayStartHour <= hour && hour < c.DayEndHour
	if c.DayStartHour > c.DayEndHour { // window wraps midnight
		day = hour >= c.DayStartHour || hour < c.DayEndHour
	}
	if day {
		return c.RefreshDayIntervalDuration()
	}
	return c.RefreshNightIntervalDuration()
}
