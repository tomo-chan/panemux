package hostlink

import (
	"crypto/sha256"
	"fmt"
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
	normalized := normalizeCollectFixtureOutput(string(out), fixture.home)
	got := fmt.Sprintf("%x", sha256.Sum256([]byte(normalized)))
	const want = "5c5ac6ab34d28e22d666ae856d28b6d0d5b46c83b2a1897b211ebd6c53634a13"
	if got != want {
		t.Fatalf("normalized live collect output SHA256 = %s, want %s\n%s", got, want, normalized)
	}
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
