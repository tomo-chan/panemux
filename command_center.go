package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"

	"panemux/internal/commandcenter"
	"panemux/internal/config"
)

// setupCommandCenter builds the command center's Runner when
// command_center.enabled is true, wired with real session/history paths and
// the current executable re-invoked as its own narrow MCP server (see
// docs/backend/agent-board/command-center.md). It returns nil when
// disabled, or when no auth token is configured — the command center's MCP
// server authenticates every REST call it makes with that token, so running
// without one would mean every query fails at the first tool call. server.New
// treats a nil Runner as "don't register /ws/board-command at all," matching
// agent board's own "additive, never load-bearing" bootstrap philosophy.
func setupCommandCenter(cfg *config.Config) *commandcenter.Runner {
	if !cfg.CommandCenter.Enabled {
		return nil
	}
	if cfg.Server.AuthToken == "" {
		log.Printf("Warning: command center: enabled but no server.auth_token is configured, skipping")
		return nil
	}

	sessionPath, err := commandcenter.DefaultSessionFilePath()
	if err != nil {
		log.Printf("Warning: command center: resolving session file path: %v", err)
		return nil
	}
	historyPath, err := commandcenter.DefaultHistoryFilePath()
	if err != nil {
		log.Printf("Warning: command center: resolving history file path: %v", err)
		return nil
	}

	// Optional: an operator may drop a CLAUDE.md and/or settings.json here to
	// refine the command center. Neither is required — panemux ships its own
	// instructions compiled into the binary, since it is installed as a
	// standalone binary with no repository on disk to read them from. A
	// resolution failure only costs the override, not the feature.
	contextDir, err := commandcenter.DefaultContextDir()
	if err != nil {
		log.Printf("Warning: command center: resolving context directory, operator overrides disabled: %v", err)
		contextDir = ""
	}

	baseURL := localBaseURL(cfg)
	token := cfg.Server.AuthToken

	return commandcenter.NewRunner(commandcenter.RunnerConfig{
		SessionPath:  sessionPath,
		HistoryPath:  historyPath,
		ContextDir:   contextDir,
		AllowedTools: commandcenter.AllowedTools(),
		BuildMCPConfig: func() (string, func(), error) {
			execPath, err := os.Executable()
			if err != nil {
				return "", nil, fmt.Errorf("resolving panemux executable path: %w", err)
			}
			return commandcenter.BuildMCPConfig(execPath, baseURL, token)
		},
	})
}

// localBaseURL returns the URL a client on this machine uses to reach
// panemux: the command center's own claude -p subprocess, and the login URL
// that `panemux --open` opens and `panemux login-url` prints. 127.0.0.1 (or its
// IPv6 equivalent) is substituted only for a wildcard bind (empty,
// "0.0.0.0", or "::") — a specific non-wildcard, non-loopback bind (e.g.
// "192.168.1.50") is NOT reachable via 127.0.0.1, since binding to a
// specific interface restricts the listening socket to that one address;
// the configured host must be used as-is in that case.
// loopbackIPv4 is the literal IPv4 loopback host string substituted for a
// wildcard server.host bind.
const loopbackIPv4 = "127.0.0.1"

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
