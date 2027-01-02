package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"

	"panemux/internal/ports"
)

// diagSubcommand prints the server's diagnostics without message, terminal,
// path, or file content.
const diagSubcommand = "diag"

type diagOptions struct {
	json bool
}

func parseDiagOptions(args []string) (cliOptions, diagOptions, error) {
	var serverOpts cliOptions
	var opts diagOptions
	fs := flag.NewFlagSet("panemux diag", flag.ContinueOnError)
	fs.StringVar(&serverOpts.configPath, "config", "", "Path to YAML config file")
	fs.IntVar(&serverOpts.port, "port", 0, "Override server port")
	fs.BoolVar(&opts.json, "json", false, "Print the raw JSON response")
	if err := fs.Parse(args); err != nil {
		return cliOptions{}, diagOptions{}, fmt.Errorf("parsing command line options: %w", err)
	}
	return serverOpts, opts, nil
}

// runDiag implements `panemux diag [--config path] [--port n] [--json]`. It
// resolves the local server exactly as login-url does and returns the process
// exit code.
func runDiag(args []string, loader configLoader, client *http.Client, stdout, stderr io.Writer) int {
	serverOpts, opts, err := parseDiagOptions(args)
	if err != nil {
		return parseExitCode(err)
	}
	cfg, err := loadConfig(serverOpts, loader)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "panemux diag: %v\n", err)
		return 1
	}
	body, err := fetchDiagnostics(client, localBaseURL(cfg), cfg.Server.AuthToken)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "panemux diag: %v\n", err)
		return 1
	}
	if opts.json {
		_, _ = stdout.Write(body)
		if !bytes.HasSuffix(body, []byte("\n")) {
			_, _ = fmt.Fprintln(stdout)
		}
		return 0
	}
	if err := printDiagnostics(stdout, body); err != nil {
		_, _ = fmt.Fprintf(stderr, "panemux diag: %v\n", err)
		return 1
	}
	return 0
}

func fetchDiagnostics(client *http.Client, base, token string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/diagnostics", http.NoBody)
	if err != nil { //coverage:exempt base comes from localBaseURL, always a valid http URL
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reaching panemux at %s: %w", base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("panemux at %s answered %s", base, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("reading diagnostics from %s: %w", base, err)
	}
	return body, nil
}

var diagnosticTrafficKinds = []ports.DiagnosticTrafficKind{
	ports.DiagnosticTerminalInput,
	ports.DiagnosticTerminalOutput,
	ports.DiagnosticObservation,
	ports.DiagnosticMessage,
	ports.DiagnosticPreview,
}

func printDiagnostics(w io.Writer, body []byte) error {
	var snapshot ports.DiagnosticsSnapshot
	if err := json.Unmarshal(body, &snapshot); err != nil {
		return fmt.Errorf("panemux returned invalid diagnostics JSON: %w", err)
	}
	_, _ = fmt.Fprintf(w, "started_at: %s\n", snapshot.StartedAt.Format(time.RFC3339))
	_, _ = fmt.Fprintf(w, "task_conflicts: launch=%d resume=%d attach=%d cli_missing=%d\n",
		snapshot.TaskConflicts.Launch, snapshot.TaskConflicts.Resume,
		snapshot.TaskConflicts.Attach, snapshot.TaskConflicts.CLIMissing)
	if len(snapshot.Hosts) == 0 {
		_, _ = fmt.Fprintln(w, "hosts: none")
	}
	for _, host := range snapshot.Hosts {
		_, _ = fmt.Fprintf(w, "host %s\n", host.Name)
		for _, kind := range diagnosticTrafficKinds {
			traffic, ok := host.Traffic[kind]
			if !ok {
				continue
			}
			_, _ = fmt.Fprintf(w,
				"  traffic %s: bytes=%d writes=%d blocked_count=%d blocked_sum_ms=%d "+
					"blocked_max_ms=%d blocked_last_ms=%d stalled_ms_total=%d\n",
				kind, traffic.Bytes, traffic.Writes, traffic.Blocked.Count, traffic.Blocked.SumMS,
				traffic.Blocked.MaxMS, traffic.Blocked.LastMS, traffic.StalledMSTotal)
		}
		_, _ = fmt.Fprintf(w, "  collection: count=%d sum_ms=%d max_ms=%d last_ms=%d\n",
			host.Collection.Count, host.Collection.SumMS, host.Collection.MaxMS, host.Collection.LastMS)
		_, _ = fmt.Fprintf(w, "  propagation: count=%d sum_ms=%d max_ms=%d last_ms=%d\n",
			host.Propagation.Count, host.Propagation.SumMS, host.Propagation.MaxMS, host.Propagation.LastMS)
	}
	if len(snapshot.Relay.Destinations) == 0 {
		_, _ = fmt.Fprintln(w, "relay: none")
	}
	for _, destination := range snapshot.Relay.Destinations {
		_, _ = fmt.Fprintf(w, "relay %s: pending=%d oldest_pending_age_ms=%d\n",
			destination.Host, destination.Pending, destination.OldestPendingAgeMS)
	}
	return nil
}
