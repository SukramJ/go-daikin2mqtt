// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package config

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

const webYAML = minimalYAML + "\nWEB_ENABLE: true\n"

func TestWebAccessListsAreEmptyByDefault(t *testing.T) {
	cfg, err := Load(strings.NewReader(webYAML), mapEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.WebAllowedHosts)+len(cfg.WebTrustedProxies)+len(cfg.WebAllowedPeers) != 0 {
		t.Errorf("hosts %q, proxies %q, peers %q; want none", cfg.WebAllowedHosts, cfg.WebTrustedProxies, cfg.WebAllowedPeers)
	}
}

func TestWebAccessListsFromFileAndEnvironment(t *testing.T) {
	want := []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	for name, tc := range map[string]struct {
		yaml string
		env  mapEnv
	}{
		"list": {yaml: "WEB_ALLOWED_HOSTS: [nas.local, bridge]\n" +
			"WEB_TRUSTED_PROXIES: [172.30.32.2, 10.0.0.0/8, \"::1\"]\nWEB_ALLOWED_PEERS:\n  - 172.30.32.2/32\n  - 10.0.0.0/8\n  - ::1\n"},
		"string": {yaml: "WEB_ALLOWED_HOSTS: nas.local, bridge\n" +
			"WEB_TRUSTED_PROXIES: 172.30.32.2,10.0.0.0/8,::1\nWEB_ALLOWED_PEERS: 172.30.32.2;10.0.0.0/8;::1;\n"},
		"environment": {env: mapEnv{
			"DAIKIN_WEB_ALLOWED_HOSTS":   "nas.local,bridge",
			"DAIKIN_WEB_TRUSTED_PROXIES": "172.30.32.2/32,10.0.0.0/8,::1",
			"DAIKIN_WEB_ALLOWED_PEERS":   "172.30.32.2, 10.0.0.0/8, ::1",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(strings.NewReader(webYAML+tc.yaml), tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.WebAllowedHosts, StringList{"nas.local", "bridge"}) {
				t.Errorf("hosts %q", cfg.WebAllowedHosts)
			}
			for key, l := range map[string]StringList{"proxies": cfg.WebTrustedProxies, "peers": cfg.WebAllowedPeers} {
				if got, err := l.Prefixes(); err != nil || !slices.Equal(got, want) {
					t.Errorf("%s = %v, %v; want %v", key, got, err, want)
				}
			}
		})
	}
}

func TestWebAccessListsRefuseWhatDoesNotParse(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"WEB_ALLOWED_HOSTS", "http://nas.local"},
		{"WEB_ALLOWED_HOSTS", "nas.local:8080"},
		{"WEB_ALLOWED_HOSTS", "*.local"},
		{"WEB_TRUSTED_PROXIES", "proxy.lan"},
		{"WEB_TRUSTED_PROXIES", "10.0.0.0/33"},
		{"WEB_ALLOWED_PEERS", "172.30.32"},
		{"WEB_ALLOWED_PEERS", "::ffff:10.0.0.0/104"},
	} {
		_, err := Load(strings.NewReader(webYAML), mapEnv{"DAIKIN_" + tc.key: "127.0.0.1," + tc.value})
		if err == nil || !strings.Contains(err.Error(), tc.key) || !strings.Contains(err.Error(), `"`+tc.value+`"`) {
			t.Errorf("%s=%s: error %v, want one naming key and value", tc.key, tc.value, err)
		}
	}
}

// A password of digits, or one that reads like a number, is the text the user
// typed: "0815" is not 815.
func TestTextFromTheEnvironmentStaysAsTyped(t *testing.T) {
	cfg, err := Load(strings.NewReader(webYAML), mapEnv{
		"DAIKIN_WEB_USER": "TRUE", "DAIKIN_WEB_PASSWORD": "0815", "DAIKIN_MQTT_PASSWORD": "1e5", "DAIKIN_MQTT_PORT": "1884",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebUser != "TRUE" || cfg.WebPassword != "0815" || cfg.MQTTPassword != "1e5" || cfg.MQTTPort != 1884 {
		t.Errorf("user %q, password %q, MQTT password %q, port %d", cfg.WebUser, cfg.WebPassword, cfg.MQTTPassword, cfg.MQTTPort)
	}
}

// The configuration a refused start leaves behind names what its report has to
// leave out.
func TestValidationErrorCarriesTheConfiguration(t *testing.T) {
	_, err := Load(strings.NewReader(minimalYAML+"\nLANGUAGE: fr\n"), mapEnv{})
	ve, ok := err.(*ValidationError) //nolint:errorlint // Load returns it as it is
	if !ok || ve.Config == nil || ve.Config.MQTTServer != "broker.local" {
		t.Fatalf("error %#v", err)
	}
}
