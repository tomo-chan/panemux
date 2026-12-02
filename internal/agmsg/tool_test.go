package agmsg

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
	"panemux/internal/hosttools"
)

type toolExecution struct {
	raw    *string // the whole probe output, marker included, when set
	probe  string
	err    error
	script string
	args   []string
	inputs int
}

func (e *toolExecution) Run(context.Context, host.Host, string, ...string) ([]byte, error) {
	if e.raw != nil {
		return []byte(*e.raw), e.err
	}
	return []byte(probeMarker + "\n" + e.probe), e.err
}
func (e *toolExecution) RunInput(
	_ context.Context, _ host.Host, script string, in io.Reader, args ...string,
) ([]byte, error) {
	if script == targetPrerequisites {
		return []byte(e.probe), e.err
	}
	e.inputs++
	e.script, e.args = script, args
	_, err := io.ReadAll(in)
	if err != nil {
		return nil, err
	}
	return []byte("installer output"), e.err
}

func TestAgmsgToolStatesAndInstallSafety(t *testing.T) {
	for _, tc := range []struct {
		probe  string
		status hosttools.Status
		mode   string
	}{
		{"missing\n", hosttools.Missing, ""},
		{"installed\n1.1.9\n", hosttools.Outdated, "--update"},
		{"installed\nv" + TestedAgmsgVersion + "\n", hosttools.Installed, "refuse"},
		{"installed\n" + newerAgmsgPatch(t, 1) + "\n", hosttools.Newer, "refuse"},
		{"installed\nunknown\n", hosttools.Unknown, "refuse"},
		{"alternate\n", hosttools.Invalid, "refuse"},
	} {
		t.Run(tc.probe, func(t *testing.T) {
			e := &toolExecution{probe: tc.probe}
			tool := NewTool(ToolOptions{Execution: e, Input: e, Archive: func(context.Context) ([]byte, error) {
				return []byte("archive"), nil
			}})
			state := tool.Check(context.Background(), host.Local)
			require.Equal(t, tc.status, state.Status)
			_, err := tool.Install(context.Background(), host.Local)
			if tc.mode == "refuse" {
				require.Error(t, err)
				require.Zero(t, e.inputs)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, e.inputs)
			require.Equal(t, []string{tc.mode}, e.args)
			require.Contains(t, e.script, "mktemp")
			require.Contains(t, e.script, "</dev/null")
		})
	}
}

func TestAgmsgToolPreservesFailureOutputAndSourceFailure(t *testing.T) {
	e := &toolExecution{probe: "missing\n"}
	tool := NewTool(ToolOptions{Execution: e, Input: e, Archive: func(context.Context) ([]byte, error) {
		return nil, errors.New("source unavailable")
	}})
	_, err := tool.Install(context.Background(), host.Local)
	require.ErrorContains(t, err, "source unavailable")
	require.Zero(t, e.inputs)
}

func TestAgmsgCheckRequiresTheProbeMarker(t *testing.T) {
	e := &toolExecution{}
	tool := NewTool(ToolOptions{Execution: e, Input: e})
	for out, want := range map[string]hosttools.Status{
		"missing\n": hosttools.Unknown,
		"Welcome\n" + probeMarker + "\nmissing\n":                                        hosttools.Missing,
		"installed\n9.9.9\n" + probeMarker + "\nmissing":                                 hosttools.Missing,
		"Welcome\r\n" + probeMarker + "\r\ninstalled\r\nv" + TestedAgmsgVersion + "\r\n": hosttools.Installed,
		probeMarker + "\ninstalled\n1.0.0\n" + probeMarker + "\nmissing\n":               hosttools.Missing,
	} {
		e.raw = &out
		require.Equal(t, want, tool.Check(context.Background(), host.Local).Status, out)
	}
}

func TestPinnedWarningIncludesNewerPatch(t *testing.T) {
	require.NotEmpty(t, VersionMismatchWarning("demo", newerAgmsgPatch(t, 1)))
	data, err := os.ReadFile(filepath.Join(fixtureDir, "COMMIT.txt"))
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(string(data)), TestedAgmsgCommit)
}

func TestToolReleaseOrderingAtEveryComponent(t *testing.T) {
	want := agmsgRelease{1, 2, 5}
	for _, tc := range []struct {
		status hosttools.Status
		got    agmsgRelease
	}{
		{hosttools.Installed, agmsgRelease{1, 2, 5}},
		{hosttools.Outdated, agmsgRelease{0, 9, 9}},
		{hosttools.Outdated, agmsgRelease{1, 1, 9}},
		{hosttools.Outdated, agmsgRelease{1, 2, 4}},
		{hosttools.Newer, agmsgRelease{1, 2, 6}},
		{hosttools.Newer, agmsgRelease{1, 3, 0}},
		{hosttools.Newer, agmsgRelease{2, 0, 0}},
	} {
		require.Equal(t, tc.status, toolReleaseStatus(tc.got, want))
	}
}
