package hostlink

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
)

func writeExecutable(t *testing.T, path, contents string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o700)) //nolint:gosec // G306: it has to be executable
}

// The probe is its own fixed script: no value of any request is put into
// it, it is the same on every host, and each agent it asks about is a
// registry ID of an agent panemux can launch or resume.
func TestProbeScriptIsFixedAndAsksAboutEveryLaunchableAgent(t *testing.T) {
	registrations := agent.Registrations()
	ids := probeAgentIDs(registrations)
	script := mustComposeProbe(ids)
	var want []string
	for _, registration := range registrations {
		if registration.Launch != nil || registration.Resume != nil {
			want = append(want, registration.ID)
		}
	}
	assert.Equal(t, want, ids)
	assert.Contains(t, ids, "claude")
	assert.Contains(t, ids, "codex")
	assert.Contains(t, ids, "devin")
	assert.True(t, strings.HasPrefix(script, "LC_ALL=C\n"))
	assert.Contains(t, script, "echo '"+probeHeader+"'\n")
	assert.Contains(t, script, `bin=$(command -v "$1" 2>/dev/null)`)
	assert.Contains(t, script, `"${SHELL:-/bin/sh}" -lc "command -v $1" </dev/null`)
	for _, id := range ids {
		assert.Contains(t, script, "probe_cli "+id+"\n")
	}
	assert.True(t, strings.HasSuffix(script, "echo '::end'\n"))
	assert.NotContains(t, mustComposeCollect(registrations).full.script, probeHeader,
		"the probe is not part of the collection")
}

func TestComposeProbeRefusesAnIDTheShellCouldReadAsMoreThanAWord(t *testing.T) {
	_, err := composeProbe([]string{"claude; rm"})
	require.Error(t, err)
	script, err := composeProbe([]string{"grok-build"})
	require.NoError(t, err)
	assert.Contains(t, script, "probe_cli grok-build\n")
}

func TestParseProbeOutput(t *testing.T) {
	agents := []string{"claude", "codex"}
	ok := "noise from a profile\n" + probeHeader + "\ncli claude found\ncli codex missing\n::end\n"
	found, err := parseProbeOutput([]byte(ok), agents)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"claude": true, "codex": false}, found)

	for name, out := range map[string]string{
		"no header":         "cli claude found\ncli codex found\n::end\n",
		"no end":            probeHeader + "\ncli claude found\ncli codex found\n",
		"an agent missing":  probeHeader + "\ncli claude found\n::end\n",
		"an unknown answer": probeHeader + "\ncli claude found\ncli codex maybe\n::end\n",
		"an unknown agent":  probeHeader + "\ncli claude found\ncli codex found\ncli gemini found\n::end\n",
		"a malformed line":  probeHeader + "\ncli claude found\ncli codex found\nbogus\n::end\n",
		"an agent twice":    probeHeader + "\ncli claude found\ncli claude missing\ncli codex found\n::end\n",
	} {
		_, err := parseProbeOutput([]byte(out), agents)
		assert.Error(t, err, name)
	}
}

// The probe run for real: a CLI on PATH is found with command -v, one only
// a login shell knows is found through it, and one neither knows is missing.
func TestRunLocalProbeFindsTheCLIOnPathOrThroughALoginShell(t *testing.T) {
	bin := t.TempDir()
	hidden := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "claude"), "#!/bin/sh\nexit 0\n")
	writeExecutable(t, filepath.Join(hidden, "codex"), "#!/bin/sh\nexit 0\n")
	// The stand-in login shell answers `-lc "command -v codex"` with the
	// path only it knows, as a profile that extends PATH would.
	shell := filepath.Join(t.TempDir(), "login-shell")
	writeExecutable(t, shell, "#!/bin/sh\ncase \"$2\" in *' codex') echo '"+filepath.Join(hidden, "codex")+"' ;; esac\n")

	registrations := agent.Registrations()
	ids := probeAgentIDs(registrations)
	script := mustComposeProbe(ids)
	run := func(t *testing.T, env ...string) map[string]bool {
		t.Helper()
		cmd := exec.Command("sh", "-s")
		cmd.Stdin = strings.NewReader(script)
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin"}, env...)
		out, err := cmd.Output()
		require.NoError(t, err)
		found, err := parseProbeOutput(out, ids)
		require.NoError(t, err)
		return found
	}
	want := func(claude, codex bool) map[string]bool {
		out := map[string]bool{}
		for _, id := range ids {
			out[id] = false
		}
		out["claude"] = claude
		out["codex"] = codex
		return out
	}
	assert.Equal(t, want(true, true), run(t, "SHELL="+shell))
	assert.Equal(t, want(true, false), run(t, "SHELL="+filepath.Join(t.TempDir(), "no-such-shell")))
}
