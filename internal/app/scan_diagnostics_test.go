package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func scanDiagnosticCollectionOutput(withheld bool) []byte {
	lines := []string{collectHeader, "::now 1000", "::section codex/open"}
	if withheld {
		lines = append(lines, "X\tscan-metadata-withheld\t3")
	}
	present := map[string]bool{"codex/open": true}
	out := append([]string(nil), lines...)
	for _, name := range collectPlan.live.sections {
		if !present[name] {
			out = append(out, "::section "+name)
		}
	}
	return joinLines(append(out, "::end")...)
}

func TestScanMetadataWithheldLogsOnlyWhenTheStateChanges(t *testing.T) {
	out := scanDiagnosticCollectionOutput(false)
	var logs []string
	svc := newTestService(testOptions{
		RunLocal: func(context.Context, string) ([]byte, error) { return out, nil },
		Logf: func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		},
	})
	t.Cleanup(svc.Close)

	matching := func(token string) []string {
		t.Helper()
		var matched []string
		for _, line := range logs {
			if strings.Contains(line, token) {
				matched = append(matched, line)
			}
		}
		return matched
	}
	collect := func() {
		t.Helper()
		svc.CollectAttention(context.Background())
	}

	collect()
	if got := matching("scan metadata"); len(got) != 0 {
		t.Fatalf("healthy collection logged scan metadata diagnostics: %#v", got)
	}

	out = scanDiagnosticCollectionOutput(true)
	collect()
	occurrences := matching("codex: scan metadata withheld for 3 rollout scan inputs")
	if len(occurrences) != 1 {
		t.Fatalf("withheld scan metadata logs = %#v, want one occurrence", occurrences)
	}
	collect()
	occurrences = matching("codex: scan metadata withheld for 3 rollout scan inputs")
	if len(occurrences) != 1 {
		t.Fatalf("unchanged withheld scan metadata logged repeatedly: %#v", occurrences)
	}

	out = scanDiagnosticCollectionOutput(false)
	collect()
	recovered := matching("codex: scan metadata available again")
	if len(recovered) != 1 {
		t.Fatalf("scan metadata recovery logs = %#v, want one", recovered)
	}
}
