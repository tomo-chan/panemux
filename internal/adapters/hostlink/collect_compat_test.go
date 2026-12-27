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

	baseCounts := base.countExternalCommands(t, plans.live.script)
	processCounts := manyProcesses.countExternalCommands(t, plans.live.script)
	rolloutCounts := manyRollouts.countExternalCommands(t, plans.live.script)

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
