package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"panemux/internal/api"
)

// loginURLSubcommand prints a one-time URL that signs a browser in. See
// docs/security/auth.md.
const loginURLSubcommand = "login-url"

// browserBase is the http origin a browser on this machine uses to reach a
// server listening on host:port. A wildcard listener is reached at
// 127.0.0.1, the address `panemux --open` and `panemux login-url` both name,
// so the token a browser stores (per origin) is found again.
func browserBase(host string, port int) string {
	h := strings.Trim(host, "[]")
	if h == "" || h == "0.0.0.0" || h == "::" {
		h = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(h, strconv.Itoa(port))
}

// loginFragment is the path and fragment that carry a one-time login code.
// The code sits in the fragment so it never reaches a server or proxy log.
func loginFragment(code string) string {
	return "/#login=" + code
}

// runLoginURL implements `panemux login-url [--config path] [--port n]`: it
// reads the token the same way the server does, asks the running server for
// a one-time login code, and prints the URL and its path and fragment alone
// (for a forwarded port or a reverse proxy, whose outside address panemux
// does not know). It returns the process exit code.
func runLoginURL(args []string, loader configLoader, client *http.Client, stdout, stderr io.Writer) int {
	opts, err := parseOptions(args)
	if err != nil {
		return parseExitCode(err)
	}
	cfg, err := loadConfig(opts, loader)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "panemux login-url: %v\n", err)
		return 1
	}
	base := browserBase(cfg.Server.Host, cfg.Server.Port)
	code, err := requestLoginCode(client, base, cfg.Server.AuthToken)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "panemux login-url: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "%s%s\n", base, loginFragment(code))
	_, _ = fmt.Fprintf(stdout, "Path and fragment, for a forwarded port or a proxy: %s\n", loginFragment(code))
	_, _ = fmt.Fprintf(stdout, "The code works once, within %s.\n", api.LoginCodeTTL)
	return 0
}

func requestLoginCode(client *http.Client, base, token string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/auth/codes", http.NoBody)
	if err != nil {
		return "", fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("reaching panemux at %s: %w", base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("panemux at %s answered %s", base, resp.Status)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body); err != nil || body.Code == "" {
		return "", fmt.Errorf("panemux at %s returned no login code", base)
	}
	return body.Code, nil
}
