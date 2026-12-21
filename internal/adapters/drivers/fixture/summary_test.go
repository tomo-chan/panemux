//go:build panemux_fixture_agent

package fixture

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

// writeFixtureStub writes an executable stub for the fixture CLI that
// prints answer, so no test runs a CLI it does not control.
func writeFixtureStub(t *testing.T, answer string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "panemux-fixture-agent")
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s' '" + answer + "'\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700)) //nolint:gosec // a test stub
	return bin
}

func TestFixtureAgent_SummarySessionIDAndLogScript(t *testing.T) {
	assert.True(t, Driver{}.ValidSummarySessionID(fixtureBusy))
	for _, bad := range []string{"", "a'b", "a b", "../x", "a/b", "a;b", "$(x)", "a\nb", "-x"} {
		assert.False(t, Driver{}.ValidSummarySessionID(bad), "%q", bad)
	}
	script, err := Driver{}.LogScript(fixtureBusy, ports.LogVersion{})
	require.NoError(t, err)
	assert.Equal(t, `cat -- "$HOME/.panemux-fixture-agent/logs/`+fixtureBusy+`.log" 2>/dev/null; exit 0`+"\n", script)
	_, err = Driver{}.LogScript("../x", ports.LogVersion{})
	require.ErrorIs(t, err, ports.ErrInvalidSummary)
}

func TestFixtureAgent_SummaryExcerpt(t *testing.T) {
	excerpt, ok, err := Driver{}.Excerpt([]byte(`{"text":"one"}`+"\n"+`{"text":"two"}`+"\n"), fixtureBusy)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "one\ntwo", excerpt)

	_, ok, err = Driver{}.Excerpt([]byte(`{"text":"one"}`+"\n"+`{"other":1}`), fixtureBusy)
	assert.Error(t, err, "a line without text makes the log unreadable")
	assert.False(t, ok)

	excerpt, ok, err = Driver{}.Excerpt(nil, fixtureBusy)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, excerpt)
}

func TestFixtureAgent_SummaryVersions(t *testing.T) {
	assert.Empty(t, Driver{}.SourceVersion())
	assert.Equal(t, "fixture-summary-1", Driver{}.RunnerVersion())
	assert.Empty(t, Driver{}.UnexpectedModelWarning("any-model"))
}

func TestFixtureAgent_SummaryRunner(t *testing.T) {
	ctx := context.Background()
	answer := `{"summary":" Fixing the test ","remaining":["run it", " ", "push it"]}`
	got, err := newSummarizer(writeFixtureStub(t, answer))(ctx, "excerpt")
	require.NoError(t, err)
	assert.Equal(t, ports.Summary{Text: "Fixing the test", Remaining: []string{"run it", "push it"}}, got)

	for answer, want := range map[string]string{
		"not json":                    "the fixture agent's answer was not JSON",
		`{"summary":"  "}`:            "the fixture agent's answer had no summary",
		`{"remaining":["only this"]}`: "the fixture agent's answer had no summary",
	} {
		_, gotErr := newSummarizer(writeFixtureStub(t, answer))(ctx, "excerpt")
		assert.EqualError(t, gotErr, want, answer)
	}

	_, err = newSummarizer(filepath.Join(t.TempDir(), "panemux-fixture-agent"))(ctx, "excerpt")
	assert.Error(t, err)
	_, err = newSummarizer("panemux-fixture-agent-not-on-path")(ctx, "excerpt")
	assert.EqualError(t, err, AgentID+" CLI was not found on the panemux host")
}

func TestFixtureAgent_ParseSummaryBounds(t *testing.T) {
	long := strings.Repeat("x", ports.MaxSummaryItemBytes+10)
	answer := `{"summary":"s","remaining":["` + long + `"]}`
	got, err := parseFixtureSummary([]byte(answer))
	require.NoError(t, err)
	require.Len(t, got.Remaining, 1)
	// TruncateUTF8 adds the truncation mark past the limit.
	assert.LessOrEqual(t, len(got.Remaining[0]), ports.MaxSummaryItemBytes+len(ports.TruncationMark))
	assert.True(t, strings.HasSuffix(got.Remaining[0], ports.TruncationMark))
}
