// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package config

import (
	"fmt"
	"net/netip"
	"strings"

	"gopkg.in/yaml.v3"
)

// StringList is a list of names or addresses. Like [DeviceMap] it reads a
// YAML list as well as an "a,b" string, so the same key works in config.yaml
// and as an environment variable.
type StringList []string

// UnmarshalYAML accepts a sequence node or a scalar "a,b" string.
func (l *StringList) UnmarshalYAML(node *yaml.Node) error {
	var raw []string
	switch node.Kind {
	case yaml.SequenceNode:
		if err := node.Decode(&raw); err != nil {
			return err
		}
	case yaml.ScalarNode:
		raw = strings.FieldsFunc(node.Value, func(r rune) bool { return r == ',' || r == ';' })
	default:
		return fmt.Errorf("line %d: want a list or an \"a,b\" string", node.Line)
	}
	out := StringList{}
	for _, s := range raw {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	*l = out
	return nil
}

// Prefixes reads the entries as addresses and CIDR prefixes; a bare address is
// a prefix of that one address. The error names the first entry that is
// neither.
func (l StringList) Prefixes() ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(l))
	for _, s := range l {
		if a, err := netip.ParseAddr(s); err == nil {
			a = a.Unmap().WithZone("")
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		// The page compares IPv4 peers as IPv4, so a prefix of mapped
		// addresses would match nothing.
		if err != nil || p.Addr().Is4In6() {
			return nil, fmt.Errorf("must be addresses or CIDR prefixes, got %q", s)
		}
		out = append(out, p)
	}
	return out, nil
}

// validateHostNames checks that every entry is a name as it stands in a
// browser's address bar: no scheme, port, path or wildcard. An IP address
// needs no entry, but does no harm.
func validateHostNames(names StringList) error {
	for _, s := range names {
		if _, err := netip.ParseAddr(s); err == nil {
			continue
		}
		if strings.ContainsFunc(s, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_'
		}) {
			return fmt.Errorf("must be host names without scheme, port or path, got %q", s)
		}
	}
	return nil
}
