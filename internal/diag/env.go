// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package diag

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
	"github.com/SukramJ/go-daikin2mqtt/internal/version"
)

// Repository is where issues about this bridge go.
const Repository = "SukramJ/go-daikin2mqtt"

// appName names the bridge in reports and in the state directory.
const appName = "daikin2mqtt"

// Dir is the directory the reports are kept in: <[DataDir]>/diagreports. Empty
// when there is no data directory: the reports then stay in memory.
func Dir(getenv func(string) string) string {
	if d := DataDir(getenv); d != "" {
		return filepath.Join(d, "diagreports")
	}
	return ""
}

// DataDir is the directory for what the bridge writes for itself:
// DAIKIN_DATA_DIR (the add-on and the image set /data), else the XDG state
// directory. Empty when none can be found.
func DataDir(getenv func(string) string) string {
	if d := getenv(config.EnvPrefix + "DATA_DIR"); d != "" {
		return d
	}
	if d := getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, appName)
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".local", "state", appName)
	}
	return ""
}

// Install names how the bridge runs: the Home Assistant add-on (the
// Supervisor sets SUPERVISOR_TOKEN), a container, or a plain binary.
func Install(getenv func(string) string, exists func(string) bool) string {
	switch {
	case getenv("SUPERVISOR_TOKEN") != "":
		return "addon"
	case exists("/.dockerenv") || exists("/run/.containerenv"):
		return "container"
	default:
		return "binary"
	}
}

// Bridge names this build for the reports.
func Bridge() diagreport.Bridge {
	return diagreport.Bridge{
		Name:       appName,
		Version:    version.Version,
		Commit:     version.Commit,
		Install:    Install(os.Getenv, fileExists),
		Repository: Repository,
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Environment is the configuration as a report shows it: its shape and
// the switches that change behaviour, never a secret, a token or a host.
// cfg is read when a report begins; nil (no configuration yet) yields
// nothing but the uptime.
func Environment(cfg func() *config.Config) func() []diagreport.Attr {
	start := time.Now()
	return func() []diagreport.Attr {
		out := make([]diagreport.Attr, 0, 16)
		out = append(out, diagreport.Attr{Key: "uptime", Value: time.Since(start).Round(time.Second).String()})
		c := cfg()
		if c == nil {
			return out
		}
		return append(out,
			diagreport.Attr{Key: "credentials", Value: strconv.FormatBool(c.CredentialsConfigured())},
			diagreport.Attr{Key: "refresh_day", Value: c.RefreshDayIntervalDuration().String()},
			diagreport.Attr{Key: "refresh_night", Value: c.RefreshNightIntervalDuration().String()},
			diagreport.Attr{Key: "scan_ignore", Value: c.ScanIgnoreDuration().String()},
			diagreport.Attr{Key: "local_mode", Value: strconv.FormatBool(c.LocalEnabled())},
			diagreport.Attr{Key: "local_units", Value: strconv.Itoa(len(c.LocalDeviceMap))},
			diagreport.Attr{Key: "faikin_shared_broker", Value: strconv.FormatBool(c.LocalEnabled() && c.FaikinSharesMainBroker())},
			diagreport.Attr{Key: "schedule_enable", Value: strconv.FormatBool(c.ScheduleEnable)},
			diagreport.Attr{Key: "mqtt_tls", Value: strconv.FormatBool(c.MQTTTLS)},
			diagreport.Attr{Key: "mqtt_login", Value: strconv.FormatBool(c.MQTTLogin != "")},
			diagreport.Attr{Key: "hass_enable", Value: strconv.FormatBool(c.HASSEnable)},
			diagreport.Attr{Key: "web_auth", Value: strconv.FormatBool(c.WebUser != "" || c.WebPassword != "")},
			diagreport.Attr{Key: "language", Value: c.Language},
			diagreport.Attr{Key: "debug", Value: strconv.FormatBool(c.Debug)},
		)
	}
}

// Secrets are the secret values of the running configuration the
// redactor must know: the OAuth client secret and the passwords. The
// tokens are added as the token source hands them out.
func Secrets(cfg *config.Config) []string {
	return []string{cfg.ClientSecret, cfg.MQTTPassword, cfg.WebPassword, cfg.FaikinPassword()}
}

// SecretKeys are the attribute keys that carry a secret, beside the
// redactor's own list.
var SecretKeys = []string{"token", "access_token", "refresh_token", "client_secret", "secret", "password", "code_verifier"}
