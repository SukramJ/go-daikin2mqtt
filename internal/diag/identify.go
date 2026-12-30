// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package diag

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SukramJ/go-bridgeui/diagreport"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
)

// IdentifyMachine names in rec what identifies the computer the bridge runs
// on, which is known before any configuration is.
func IdentifyMachine(rec *diagreport.Recorder) {
	host, _ := os.Hostname()
	rec.Identify("host", particular(host)...)
	// Paths in the log, --config among them, may name the user.
	if home, err := os.UserHomeDir(); err == nil && home != "/root" && home != "/" {
		rec.Identify("file", home)
		rec.Identify("name", particular(filepath.Base(home))...)
	}
}

// IdentifyConfig names the identifiers of the machine and of the configuration
// in rec, so the public variant hashes them wherever they appear. cfg may be
// a configuration [config.Validate] refused.
func IdentifyConfig(rec *diagreport.Recorder, cfg *config.Config) {
	IdentifyMachine(rec)
	if cfg == nil {
		return
	}
	rec.Identify("host", particular(cfg.MQTTServer, cfg.LocalFaikinServer)...)
	rec.Identify("host", particular(cfg.WebAllowedHosts...)...)
	// What a refused configuration has here may be a name.
	rec.Identify("host", particular(cfg.WebTrustedProxies...)...)
	rec.Identify("host", particular(cfg.WebAllowedPeers...)...)
	if u, err := url.Parse(cfg.RedirectURI); err == nil {
		rec.Identify("host", particular(u.Hostname())...)
	}
	rec.Identify("name", particular(cfg.MQTTLogin, cfg.LocalFaikinLogin, cfg.WebUser, cfg.MQTTClientID)...)
	rec.Identify("name", cfg.ClientID)
	rec.Identify("file", cfg.MQTTTLSCA)
	for _, p := range []string{cfg.TokenStorePath, cfg.ScheduleStorePath} {
		// "/data" is the add-on's, the same everywhere.
		if filepath.Dir(p) != "/data" {
			rec.Identify("file", p)
		}
	}
	rec.Identify("topic", particular(cfg.MQTTTopic)...)
	for id, host := range cfg.LocalDeviceMap {
		rec.Identify("device", id, host)
	}
}

// common are names many installations have. They identify nobody, and hashing
// them would make the log's own words unreadable.
var common = []string{
	"localhost", "core-mosquitto", "mosquitto", "mqtt", "homeassistant",
	"daikin", "daikin2mqtt", "go-daikin2mqtt", "admin", "nonroot",
}

// particular leaves out the names in common.
func particular(names ...string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return slices.Contains(common, strings.ToLower(n))
	})
}
