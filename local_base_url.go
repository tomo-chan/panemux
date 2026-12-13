package main

import (
	"net"
	"strconv"
	"strings"

	"panemux/internal/config"
)

// loopbackIPv4 is the literal IPv4 loopback host string substituted for a
// wildcard server.host bind.
const loopbackIPv4 = "127.0.0.1"

// localBaseURL returns the URL a client on this machine uses to reach
// panemux: the login URL that `panemux --open` opens and `panemux login-url`
// prints. 127.0.0.1 (or its IPv6 equivalent) is substituted only for a
// wildcard bind (empty, "0.0.0.0", or "::") — a specific non-wildcard,
// non-loopback bind (e.g. "192.168.1.50") is NOT reachable via 127.0.0.1,
// since binding to a specific interface restricts the listening socket to
// that one address; the configured host must be used as-is in that case.
func localBaseURL(cfg *config.Config) string {
	host := cfg.Server.Host
	// net.Listen requires the wildcard IPv6 bind bracketed ("[::]") — a bare
	// "::" is not itself a form it accepts — so a config value may arrive
	// either way. Strip any pre-existing brackets before the wildcard/host
	// checks below so both "::" and "[::]" are recognized identically, and
	// so net.JoinHostPort (which adds its own brackets for any address
	// containing a colon) never receives an already-bracketed host and
	// double-brackets it.
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	switch host {
	case "", "0.0.0.0":
		host = loopbackIPv4
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(cfg.Server.Port))
}
