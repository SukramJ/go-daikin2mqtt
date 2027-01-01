// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package installcheck_test

import (
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SukramJ/go-daikin2mqtt/internal/config"
)

// bashio stands in for the add-on base image: the options are the variables
// OPT_<name>, no MQTT service is offered, and instead of starting the daemon
// the script prints the environment it would start it with.
const bashio = `
bashio::config() { local v="OPT_$1"; printf '%s' "${!v}"; }
bashio::config.has_value() { local v="OPT_$1"; [ -n "${!v}" ]; }
bashio::config.true() { local v="OPT_$1"; [ "${!v}" = "true" ]; }
bashio::services.available() { true; }
bashio::services() { case "$2" in host) printf broker ;; port) printf 1883 ;; esac; }
bashio::log.info() { :; }
bashio::log.warning() { :; }
exec() { env; }
. ../run.sh
`

// environ is the environment run.sh hands to the daemon.
type environ []string

func (e environ) Environ() []string { return e }

func (e environ) LookupEnv(key string) (string, bool) {
	for _, kv := range e {
		if k, v, _ := strings.Cut(kv, "="); k == key {
			return v, true
		}
	}
	return "", false
}

// started runs run.sh with the manifest's default options and the given ones,
// and returns the environment of the daemon.
func started(t *testing.T, options map[string]string) environ {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the add-on is for Linux")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	if _, err := os.Stat("../run.sh"); err != nil { // see sourced
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../addon/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Options map[string]yaml.Node `yaml:"options"`
		Schema  map[string]any       `yaml:"schema"`
	}
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c", bashio)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for name := range manifest.Options {
		node := manifest.Options[name]
		cmd.Env = append(cmd.Env, "OPT_"+name+"="+node.Value)
	}
	for name, value := range options {
		if _, ok := manifest.Schema[name]; !ok {
			t.Fatalf("the manifest has no option %s", name)
		}
		cmd.Env = append(cmd.Env, "OPT_"+name+"="+value)
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// TestAddOnServesIngressOnlyWithoutAPassword reads what run.sh sets as the
// daemon does.
func TestAddOnServesIngressOnlyWithoutAPassword(t *testing.T) {
	ingress := config.StringList{"172.30.32.2/32"}

	cfg, err := config.Load(strings.NewReader(""), started(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.WebTrustedProxies, ingress) || !slices.Equal(cfg.WebAllowedPeers, ingress) || cfg.WebUser != "" || cfg.WebPassword != "" {
		t.Errorf("without a password: proxies %q, peers %q, user %q", cfg.WebTrustedProxies, cfg.WebAllowedPeers, cfg.WebUser)
	}

	cfg, err = config.Load(strings.NewReader(""), started(t, map[string]string{"web_user": "me", "web_password": "0815"}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.WebTrustedProxies, ingress) || len(cfg.WebAllowedPeers) != 0 || cfg.WebUser != "me" || cfg.WebPassword != "0815" {
		t.Errorf("with a password: proxies %q, peers %q, user %q, password %q", cfg.WebTrustedProxies, cfg.WebAllowedPeers, cfg.WebUser, cfg.WebPassword)
	}

	for option, value := range map[string]string{"web_user": "me", "web_password": "0815"} {
		if _, err := config.Load(strings.NewReader(""), started(t, map[string]string{option: value})); err == nil || !strings.Contains(err.Error(), "WEB_USER and WEB_PASSWORD") {
			t.Errorf("%s alone: %v, want the daemon to refuse it", option, err)
		}
	}
}

// TestNoExportHidesAnError: in `export X="$(…)"` the shell drops the exit code of
// the command, so the add-on would start with an empty value when the Supervisor
// does not answer.
func TestNoExportHidesAnError(t *testing.T) {
	script, err := os.ReadFile("../run.sh")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(script)) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "export ") && strings.Contains(line, "$(") {
			t.Errorf("assign first, export after: %s", line)
		}
	}
}
