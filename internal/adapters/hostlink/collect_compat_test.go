package hostlink

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"panemux/internal/agent"
)

func TestCollectScriptExternalCommandsDoNotScaleWithProcessesOrRollouts(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	base := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5})
	manyProcesses := newCollectBenchFixture(t, collectBenchCase{processes: 200, rollouts: 5})
	manyRollouts := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 20})
	manyAgents := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5, agents: 8})

	baseCounts := base.countExternalCommands(t, plans.live.script)
	processCounts := manyProcesses.countExternalCommands(t, plans.live.script)
	rolloutCounts := manyRollouts.countExternalCommands(t, plans.live.script)
	agentCounts := manyAgents.countExternalCommands(t, plans.live.script)

	assertSameCommandCounts := func(label string, got map[string]int) {
		t.Helper()
		for name, want := range baseCounts {
			if got[name] != want {
				t.Errorf("%s launches %s %d times, baseline %d", label, name, got[name], want)
			}
		}
		for name, count := range got {
			if _, ok := baseCounts[name]; !ok && count != 0 {
				t.Errorf("%s launches %s %d times, baseline 0", label, name, count)
			}
		}
	}
	assertSameCommandCounts("200 processes", processCounts)
	assertSameCommandCounts("20 rollouts", rolloutCounts)
	assertSameCommandCounts("8 agents", agentCounts)
}

func TestCollectBenchAgentFixtureDoesNotOverwriteBaseline(t *testing.T) {
	base := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5})
	manyAgents := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5, agents: 8})
	countCodexRows := func(f *collectBenchFixture) int {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(filepath.Dir(f.fakeBin), "process-data", "ps-etime"))
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if strings.Contains(line, "/codex") {
				count++
			}
		}
		return count
	}
	if got := countCodexRows(base); got != 2 {
		t.Fatalf("baseline fixture codex rows = %d, want 2", got)
	}
	if got := countCodexRows(manyAgents); got != 8 {
		t.Fatalf("many-agents fixture codex rows = %d, want 8", got)
	}
}

func TestCollectBenchToolOSShapeIsConfigurable(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	tool := buildCollectBenchTool(t, root)
	cmd := exec.Command(tool) //nolint:gosec // test-built fixture binary
	cmd.Args[0] = "uname"
	cmd.Env = append(os.Environ(), "PANEMUX_COLLECT_BENCH_UNAME=Linux")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run fake uname: %v: %s", err, out)
	}
	if string(out) != "Linux\n" {
		t.Fatalf("fake uname with PANEMUX_COLLECT_BENCH_UNAME=Linux = %q, want Linux", out)
	}
}

func TestCollectScriptDoesNotParseVisualMultiFileHeadersAsPaths(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 2})
	for _, name := range []string{"tail", "head"} {
		toolPath, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is unavailable", name)
		}
		wrapper := `#!/bin/sh
` + shellQuoteBench(toolPath) + ` "$@" | while IFS= read -r line; do
	case $line in
	'==> '*)
		inner=${line#==> }
		inner=${inner% <==}
		case $inner in
		/dev/null) printf '%s\n' "$line" ;;
		*) printf "==> '%s' <==\n" "$inner" ;;
		esac
		;;
	*) printf '%s\n' "$line" ;;
	esac
done
`
		wrapperPath := filepath.Join(fixture.fakeBin, name)
		//nolint:gosec // G306: executable test fixture
		if err := os.WriteFile(wrapperPath, []byte(wrapper), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Join(collectSectionLines(string(out), "codex/open"), "\n")
	for _, want := range []string{
		"task_started", `"type":"response_item"`, `"cwd":"/workspace/user/project"`, `"originator":"codex-tui"`,
	} {
		if !strings.Contains(rows, want) {
			t.Fatalf("codex/open rows do not contain %s after quoted multi-file headers:\n%s", want, rows)
		}
	}
}

func TestCollectScriptDegradesOnlyTheUnreadableMiddleRollout(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 3, agents: 1})
	middle := fixture.rolloutPaths[1]
	if err := os.Chmod(middle, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(middle, 0o600); err != nil {
			t.Errorf("restore unreadable fixture permissions: %v", err)
		}
	})

	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	assertOnlyMiddleRolloutMetadataDegraded(t, string(out), fixture.rolloutPaths)
}

func assertOnlyMiddleRolloutMetadataDegraded(t *testing.T, out string, paths []string) {
	t.Helper()
	if len(paths) != 3 {
		t.Fatalf("rollout paths = %d, want 3", len(paths))
	}
	rows := collectSectionLines(out, "codex/open")
	rowFor := func(path string) string {
		t.Helper()
		var matches []string
		for _, row := range rows {
			if strings.HasSuffix(row, "\t"+path) {
				matches = append(matches, row)
			}
		}
		if len(matches) != 1 {
			t.Fatalf("codex/open rows for %s = %d, want 1: %#v", path, len(matches), rows)
		}
		return matches[0]
	}
	metadata := []string{
		"task_started",
		`"type":"response_item"`,
		`"cwd":"/workspace/user/project"`,
		`"originator":"codex-tui"`,
	}
	for i, path := range []string{paths[0], paths[2]} {
		row := rowFor(path)
		for _, want := range metadata {
			if !strings.Contains(row, want) {
				t.Errorf("readable rollout %d row does not contain %s: %s", i, want, row)
			}
		}
		turn := `"turn_id":"t` + strconv.Itoa(i*2) + `"`
		if !strings.Contains(row, turn) {
			t.Errorf("readable rollout %d row does not contain %s: %s", i, turn, row)
		}
	}
	middle := rowFor(paths[1])
	for _, unwanted := range append(metadata, `"turn_id"`) {
		if strings.Contains(middle, unwanted) {
			t.Errorf("unreadable middle rollout unexpectedly contains %s: %s", unwanted, middle)
		}
	}
	for _, token := range metadata {
		count := 0
		for _, row := range rows {
			if strings.Contains(row, token) {
				count++
			}
		}
		if count != 2 {
			t.Errorf("codex/open rows contain %s %d times, want 2: %#v", token, count, rows)
		}
	}
}

func TestCollectScriptReportsWithheldScanMetadata(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first bool
	}{
		{name: "forged sentinel is the first line", first: true},
		{name: "forged sentinel follows the first line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plans := mustComposeCollect(agent.Registrations())
			fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 3, agents: 1})
			forged := fixture.rolloutPaths[0]
			body, err := os.ReadFile(forged) //nolint:gosec // synthetic rollout fixture this test wrote
			if err != nil {
				t.Fatal(err)
			}
			text := string(body)
			if tc.first {
				text = "==> /dev/null <==\n" + text
			} else {
				lineEnd := strings.IndexByte(text, '\n')
				if lineEnd < 0 {
					t.Fatal("synthetic rollout has no first line")
				}
				text = text[:lineEnd+1] + "==> /dev/null <==\n" + text[lineEnd+1:]
			}
			//nolint:gosec // synthetic rollout fixture this test wrote
			if writeErr := os.WriteFile(forged, []byte(text), 0o600); writeErr != nil {
				t.Fatal(writeErr)
			}

			out, _, err := fixture.runOutput(plans.live.script, false)
			if err != nil {
				t.Fatal(err)
			}
			rows := collectSectionLines(string(out), "codex/open")
			marker := "X\tscan-metadata-withheld\t3"
			count := 0
			for _, row := range rows {
				if row == marker {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("scan metadata diagnostic rows = %d, want 1: %#v", count, rows)
			}
			raw, err := parseCollectOutput(out, plans.live)
			if err != nil {
				t.Fatal(err)
			}
			diagnostic, ok := raw.Agents["codex"].(interface{ ScanMetadataWithheld() (int, bool) })
			if !ok {
				t.Fatal("codex collection does not report scan metadata diagnostics")
			}
			got, withheld := diagnostic.ScanMetadataWithheld()
			if !withheld || got != 3 {
				t.Fatalf("ScanMetadataWithheld = %d, %t, want 3, true", got, withheld)
			}
		})
	}
}

func TestCollectScriptDoesNotReportScanMetadataWithheldWhenHealthy(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 3, agents: 1})
	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range collectSectionLines(string(out), "codex/open") {
		if strings.HasPrefix(row, "X\tscan-metadata-withheld\t") {
			t.Fatalf("healthy scan reported withheld metadata: %#v", row)
		}
	}
	raw, err := parseCollectOutput(out, plans.live)
	if err != nil {
		t.Fatal(err)
	}
	diagnostic, ok := raw.Agents["codex"].(interface{ ScanMetadataWithheld() (int, bool) })
	if !ok {
		t.Fatal("codex collection does not report scan metadata diagnostics")
	}
	got, withheld := diagnostic.ScanMetadataWithheld()
	if withheld || got != 0 {
		t.Fatalf("ScanMetadataWithheld = %d, %t, want 0, false", got, withheld)
	}
}

func TestCollectScriptOutputShapeIsStable(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5})
	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "::end\n") {
		t.Fatal("collect output did not complete")
	}
	if !strings.Contains(string(out), fixture.home+"/.codex/sessions") {
		t.Fatal("open rollout path with a quote and non-ASCII bytes is missing")
	}
	if _, err := execLookPathSQLite(); err == nil && !strings.Contains(string(out), "inProgress 1790510390") {
		t.Fatal("batched sqlite status is missing from collect output")
	}
	normalized := normalizeCollectFixtureOutput(string(out), fixture.home)
	got := fmt.Sprintf("%x", sha256.Sum256([]byte(normalized)))
	const want = "5c5ac6ab34d28e22d666ae856d28b6d0d5b46c83b2a1897b211ebd6c53634a13"
	if got != want {
		t.Fatalf("normalized live collect output SHA256 = %s, want %s\n%s", got, want, normalized)
	}
}

func TestCollectScriptReadsSingleOpenRollout(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 1})
	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	rows := collectSectionLines(string(out), "codex/open")
	detailed := 0
	for _, row := range rows {
		if len(strings.Split(row, "\t")) >= 9 {
			detailed++
		}
	}
	if detailed != 1 {
		t.Fatalf("detailed codex/open rows = %d, want 1: %#v", detailed, rows)
	}
}

func TestCollectScriptSkipsOnlyTheMissingRollout(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 2})
	missing := filepath.Join(fixture.home, ".codex", "sessions", "missing-rollout.jsonl")
	data := filepath.Join(filepath.Dir(fixture.fakeBin), "process-data", "lsof-open")
	rows := "p1001\nn" + fixture.rolloutPaths[0] + "\np1002\nn" + missing + "\n"
	if err := os.WriteFile(data, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	var detailed []string
	for _, row := range collectSectionLines(string(out), "codex/open") {
		if len(strings.Split(row, "\t")) >= 9 {
			detailed = append(detailed, row)
		}
	}
	if len(detailed) != 1 || !strings.Contains(detailed[0], fixture.rolloutPaths[0]) {
		t.Fatalf("detailed rows = %#v, want only the existing rollout", detailed)
	}
	if strings.Contains(detailed[0], missing) {
		t.Fatalf("missing rollout was emitted: %#v", detailed[0])
	}
}

func TestCollectScriptOutputShapeIsStableInDash(t *testing.T) {
	if _, err := exec.LookPath("dash"); err != nil {
		t.Skip("dash is unavailable")
	}
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5})
	fixture.shell = "dash"
	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	normalized := normalizeCollectFixtureOutput(string(out), fixture.home)
	got := fmt.Sprintf("%x", sha256.Sum256([]byte(normalized)))
	if got != "5c5ac6ab34d28e22d666ae856d28b6d0d5b46c83b2a1897b211ebd6c53634a13" {
		t.Fatalf("normalized dash collect output SHA256 = %s", got)
	}
}

func TestCollectScriptMacOSEnvBatchingKeepsEdgeSemantics(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5})
	data := filepath.Join(filepath.Dir(fixture.fakeBin), "process-data")
	writeRows := func(name string, rows map[int]string) {
		t.Helper()
		var lines []string
		for pid, row := range rows {
			lines = append(lines, strconv.Itoa(pid)+" "+row)
		}
		if err := os.WriteFile(filepath.Join(data, name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRows("ps-per-command", map[int]string{
		1001: "/workspace/user/bin/codex --flag",
		1002: "/workspace/user/bin/codex",
	})
	writeRows("ps-per-full", map[int]string{
		1001: "/workspace/user/bin/codex --flag PANEMUX_PANE_ID=pane-1 HOME=/workspace/user/home",
		1002: "/workspace/user/bin/codex PANEMUX_PANE_ID=pane-2 OTHER=x PANEMUX_PANE_ID=pane-3",
	})

	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	env := collectSectionLines(string(out), "env")
	if len(env) != 1 || env[0] != "1001 pane-1" {
		t.Fatalf("env rows = %#v, want only %q", env, "1001 pane-1")
	}
}

func TestCollectScriptMacOSEnvBatchingKeepsProcessOrder(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	fixture := newCollectBenchFixture(t, collectBenchCase{processes: 10, rollouts: 5})
	data := filepath.Join(filepath.Dir(fixture.fakeBin), "process-data")
	write := func(name string, lines []string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, name), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("ps-per-command", []string{
		"1001 /workspace/user/bin/codex --one",
		"1002 /workspace/user/bin/codex --two",
	})
	write("ps-per-full", []string{
		"1001 /workspace/user/bin/codex --one PANEMUX_PANE_ID=pane-1",
		"1002 /workspace/user/bin/codex --two PANEMUX_PANE_ID=pane-2",
	})

	out, _, err := fixture.runOutput(plans.live.script, false)
	if err != nil {
		t.Fatal(err)
	}
	env := collectSectionLines(string(out), "env")
	want := []string{"1001 pane-1", "1002 pane-2"}
	if strings.Join(env, "\n") != strings.Join(want, "\n") {
		t.Fatalf("env rows = %#v, want %#v", env, want)
	}
}

func collectSectionLines(out, section string) []string {
	lines := strings.Split(out, "\n")
	var rows []string
	inside := false
	for _, line := range lines {
		if strings.HasPrefix(line, "::") {
			inside = line == "::section "+section
			continue
		}
		if inside && line != "" {
			rows = append(rows, line)
		}
	}
	return rows
}

func normalizeCollectFixtureOutput(out, home string) string {
	out = strings.ReplaceAll(out, home, "<HOME>")
	lines := strings.Split(out, "\n")
	inCodexOpen := false
	for i, line := range lines {
		if strings.HasPrefix(line, "::now ") {
			lines[i] = "::now <now>"
			continue
		}
		if strings.HasPrefix(line, "::") {
			inCodexOpen = line == "::section codex/open"
			continue
		}
		if !inCodexOpen {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) >= 9 {
			fields[3] = "<sqlite-status>"
			lines[i] = strings.Join(fields, "\t")
		}
	}
	return strings.Join(lines, "\n")
}

func execLookPathSQLite() (string, error) {
	return exec.LookPath("sqlite3")
}
