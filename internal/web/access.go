// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-daikin2mqtt Authors.

package web

import (
	"net"
	"net/http"
	"strings"
)

// Linking the bridge to a Daikin account replaces the stored credentials, and
// with them whose units the bridge controls. Without a password the page is
// open to every permitted peer, so linking asks for more than the page does:
// the same rule as the pairing page of go-eebus2mqtt.

// ingressProxy is the Supervisor's address on the hassio network, from which
// Home Assistant's Ingress reaches an add-on. The add-on's script/run.sh names
// it as trusted proxy and permitted peer.
const ingressProxy = "172.30.32.2"

// linkingRefused tells who may not link the account what to do.
const linkingRefused = "Linking a Daikin account needs a login: set WEB_USER and WEB_PASSWORD, " +
	"or open the page on the bridge's own computer as localhost or through Home Assistant Ingress."

// mayLink reports whether r may link the Daikin account: with a password set
// every request that gets here has given it; without one only Ingress and this
// computer may. A proxy on this computer connects from loopback too, so
// loopback counts only when the request asks for this computer by a local name
// and no proxy says that it passed it on. A proxy that rewrites the Host header
// and adds nothing is not recognised; README.md asks for the password there.
func (s *Server) mayLink(r *http.Request) bool {
	if s.cfg.WebUser != "" || s.cfg.WebPassword != "" {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip.Equal(net.ParseIP(ingressProxy)) || ip.IsLoopback() && localHost(r.Host) && !forwarded(r)
}

// linking guards a route that links the account.
func (s *Server) linking(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.mayLink(r) {
			s.errorPage(w, http.StatusForbidden, linkingRefused)
			return
		}
		next(w, r)
	}
}

// localHost reports whether a Host header is localhost or a loopback address,
// with or without a port.
func localHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// forwarded reports whether a proxy says that it passed r on.
func forwarded(r *http.Request) bool {
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "Via"} {
		if len(r.Header.Values(name)) > 0 {
			return true
		}
	}
	return false
}
