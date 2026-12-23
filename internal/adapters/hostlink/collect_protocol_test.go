package hostlink

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

func protocolPlans(t *testing.T) collectPlans {
	t.Helper()
	adapter := testCollectionDriver{
		hints: []string{"third"},
		sections: []ports.CollectSection{
			{Name: "state", Stage: ports.StageLive, Files: true},
			{Name: "open", Stage: ports.StageLive},
			{Name: "logs", Stage: ports.StageStopped},
		},
	}
	return composeTestPlans(t, testRegistration("third", adapter))
}

// An executable value is one row of the line protocol. A pathname may hold
// control characters, so the shell helper refuses the value rather than
// letting an embedded newline become a row or directive of its own.
func TestExeValueSafeRejectsControlCharacters(t *testing.T) {
	script := collectPreamble + `
check() {
	out=$(exe_value_safe "$1")
	status=$?
	printf '%s|%s\n' "$status" "$out"
}
value=$(printf '/x/a\n::end\nb/codex')
check "$value"
check "$(printf '/x/a\rb')"
check "$(printf '/x/a\tb')"
check /x/codex
`
	cmd := exec.Command("sh", "-s") //nolint:gosec // collectPreamble is this package's constant
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	require.GreaterOrEqual(t, len(lines), 4, string(out))
	assert.Equal(t, []string{"1|", "1|", "1|", "0|/x/codex"}, lines[len(lines)-4:])
}

// Exact argv is hex-framed data: even an argument containing a newline or a
// space reaches the process row whole rather than becoming protocol lines or
// two whitespace-separated fields.
func TestParseCollectOutputReadsExactArgv(t *testing.T) {
	plans := protocolPlans(t)
	const (
		command = "/home/demo/codex projects/bin/codex exec fix-it"
		exe     = "/opt/codex/bin/codex"
	)
	argv := []string{"/home/demo/codex projects/bin/codex", "exec", "line one\nline two"}
	raw, err := parseCollectOutput(outputFor(plans.full,
		"::section ps",
		"42 1 "+command,
		"::section exe",
		"42 "+exe,
		"::section argv",
		"42 "+hexArgv(argv...),
	), plans.full)
	require.NoError(t, err)
	require.Len(t, raw.Processes, 1)
	assert.Equal(t, command, raw.Processes[0].Command)
	assert.Equal(t, exe, raw.Processes[0].Executable)
	assert.Equal(t, argv, raw.Processes[0].Args)
}

func TestParseCollectOutputReadsCommonSectionsAndAgentParts(t *testing.T) {
	plans := protocolPlans(t)
	out := outputFor(plans.full,
		"::section third/state",
		"::file 121.json",
		`{"pid":121,"sessionId":"5d0b91c2"}`,
		"",
		"::file 200.json",
		"{",
		`  "pid": 200`,
		"}",
		"",
		"::section third/open",
		"first row",
		"second row",
		"::section ps",
		"    1     0 /sbin/init",
		"  121    89 /usr/local/bin/agent --verbose",
		"::section tmux",
		"89 task-7c21",
		"90 name with spaces",
		"::section cwd",
		"300 /workspace/user/sample api",
		"::section env",
		"121 pane-1790346631000-a1b2c",
		"::section third/logs",
		"log row",
	)

	raw, err := parseCollectOutput(out, plans.full)
	require.NoError(t, err)

	assert.Equal(t, int64(5), raw.Now)
	part := collectionOf(raw, "third")
	assert.Equal(t, []string{"first row", "second row"}, part.rows["open"])
	assert.Equal(t, []string{"log row"}, part.rows["logs"])
	require.Len(t, part.files["state"], 2)
	assert.JSONEq(t, `{"pid":121,"sessionId":"5d0b91c2"}`, string(part.files["state"]["121.json"]))
	assert.JSONEq(t, `{"pid":200}`, string(part.files["state"]["200.json"]), "a multi-line file is kept whole")
	assert.Equal(t, []process{
		{PID: 1, PPID: 0, Command: "/sbin/init"},
		{PID: 121, PPID: 89, Command: "/usr/local/bin/agent --verbose"},
	}, raw.Processes)
	assert.Equal(t, []tmuxPane{
		{PanePID: 89, Session: "task-7c21"},
		{PanePID: 90, Session: "name with spaces"},
	}, raw.TmuxPanes)
	assert.Equal(t, map[int]string{300: "/workspace/user/sample api"}, raw.ProcessCWDs)
	assert.Equal(t, map[int]string{121: "pane-1790346631000-a1b2c"}, raw.PaneIDs)
}

func TestParseCollectOutputBlankLinesBetweenFilesAreIgnored(t *testing.T) {
	plans := protocolPlans(t)
	raw, err := parseCollectOutput(outputFor(plans.full,
		"::section third/state",
		"",
		"::file 1.json",
		`{"pid":1}`,
		"",
	), plans.full)
	require.NoError(t, err)
	files := collectionOf(raw, "third").files["state"]
	require.Len(t, files, 1)
	assert.JSONEq(t, `{"pid":1}`, string(files["1.json"]))
}

func TestParseCollectOutputEmptySectionsAreFine(t *testing.T) {
	plans := protocolPlans(t)
	raw, err := parseCollectOutput(outputFor(plans.full), plans.full)
	require.NoError(t, err)
	assert.Equal(t, int64(5), raw.Now)
	assert.Empty(t, raw.PaneIDs)
	assert.Empty(t, raw.Processes)
	assert.Empty(t, raw.TmuxPanes)
	assert.Empty(t, raw.ProcessCWDs)
	assert.Empty(t, collectionOf(raw, "third").rows)
	assert.Empty(t, collectionOf(raw, "third").files)
}

func TestParseCollectOutputSkipsMalformedRows(t *testing.T) {
	plans := protocolPlans(t)
	raw, err := parseCollectOutput(outputFor(plans.full,
		"::section ps",
		"not-a-pid 1 cmd",
		"12 not-a-ppid cmd",
		"13",
		"0 0 kernel_task",
		"14 1 ok",
		"::section tmux",
		"abc session",
		"15",
		"0 zero",
		"16 good",
		"::section cwd",
		"x /path",
		"17",
		"18 /ok",
		"::section env",
		"x pane-1",
		"19",
		"0 pane-0",
		"20 pane-ok",
	), plans.full)
	require.NoError(t, err)
	assert.Equal(t, []process{{PID: 14, PPID: 1, Command: "ok"}}, raw.Processes)
	assert.Equal(t, []tmuxPane{{PanePID: 16, Session: "good"}}, raw.TmuxPanes)
	assert.Equal(t, map[int]string{18: "/ok"}, raw.ProcessCWDs)
	assert.Equal(t, map[int]string{20: "pane-ok"}, raw.PaneIDs)
}

func TestParseCollectOutputRejectsIncompleteOutput(t *testing.T) {
	plans := protocolPlans(t)
	cases := map[string][]byte{
		"empty":             nil,
		"no header":         joinLines("::now 5", "::end"),
		"wrong version":     joinLines("::panemux-tasks v3", "::now 5", "::end"),
		"truncated":         joinLines(collectHeader, "::now 5", "::section ps", "1 0 init"),
		"missing clock":     joinLines(collectHeader, "::end"),
		"unparseable clock": joinLines(collectHeader, "::now soon", "::end"),
		"unknown section":   joinLines(collectHeader, "::now 5", "::section other", "::end"),
		"file outside files": joinLines(
			collectHeader, "::now 5", "::section ps", "::file 1.json", "::end"),
		"unknown directive": joinLines(collectHeader, "::now 5", "::what", "::end"),
		"row before section": joinLines(
			collectHeader, "::now 5", "1 0 init", "::end"),
		"file row before file": joinLines(
			collectHeader, "::now 5", "::section third/state", "{}", "::end"),
	}
	for name, out := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseCollectOutput(out, plans.full)
			assert.Error(t, err)
		})
	}
}

func TestParseCollectOutputFailsWhenADeclaredSectionIsMissing(t *testing.T) {
	plans := protocolPlans(t)
	for _, missing := range plans.full.sections {
		t.Run(missing, func(t *testing.T) {
			lines := []string{collectHeader, "::now 1000"}
			for _, name := range plans.full.sections {
				if name != missing {
					lines = append(lines, "::section "+name)
				}
			}
			_, err := parseCollectOutput(joinLines(append(lines, "::end")...), plans.full)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `missing section "`+missing+`"`)
		})
	}
}

// The attention collection asks for the live sections only. A stopped
// section in its output is still a section it knows: it is read, and the
// live tasks do not use it.
func TestParseCollectOutputAttentionNeedsTheLiveSectionsOnly(t *testing.T) {
	plans := protocolPlans(t)
	lines := []string{collectHeader, "::now 1000"}
	for _, name := range plans.live.sections {
		lines = append(lines, "::section "+name)
	}
	_, err := parseCollectOutput(joinLines(append(lines, "::end")...), plans.live)
	require.NoError(t, err)

	_, err = parseCollectOutput(joinLines(append(lines, "::section third/logs", "::end")...), plans.live)
	require.NoError(t, err)
	_, err = parseCollectOutput(joinLines(append(lines, "::section third/other", "::end")...), plans.live)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown section "third/other"`)
}

func TestParseCollectOutputRejectsTheFirstProtocolVersion(t *testing.T) {
	plans := protocolPlans(t)
	_, err := parseCollectOutput(joinLines("::panemux-tasks v1", "::now 1000", "::end"), plans.full)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no header")
}

// The bare section names of the first protocol are no longer sections.
func TestParseCollectOutputRejectsUnqualifiedAgentSections(t *testing.T) {
	plans := protocolPlans(t)
	for _, old := range []string{"state", "open", "logs"} {
		_, err := parseCollectOutput(joinLines(collectHeader, "::now 1000", "::section "+old, "::end"), plans.full)
		require.Error(t, err, old)
		assert.Contains(t, err.Error(), "unknown section", old)
	}
}

// ::file is accepted only in a section that declares it.
func TestParseCollectOutputAcceptsFilesOnlyWhereDeclared(t *testing.T) {
	plans := protocolPlans(t)
	for _, name := range plans.full.sections {
		out := outputFor(plans.full, "::section "+name, "::file 1.json", "{}")
		_, err := parseCollectOutput(out, plans.full)
		if name == "third/state" {
			assert.NoError(t, err, name)
		} else {
			assert.Error(t, err, name)
		}
	}
}

// A remote login shell can print before the script's own output starts: bash
// sources ~/.bashrc even for a non-interactive ssh command, and a greeting
// there lands on stdout ahead of the header.
func TestParseCollectOutputSkipsTextBeforeTheHeader(t *testing.T) {
	plans := protocolPlans(t)
	for _, greeting := range []string{"Welcome to the build host\n::now 1\n", "Welcome without a newline"} {
		out := outputFor(plans.full)
		raw, err := parseCollectOutput(append([]byte(greeting), out...), plans.full)
		require.NoError(t, err)
		assert.Equal(t, int64(5), raw.Now)
	}
}

func TestParseCollectOutputIgnoresCarriageReturnsAndTrailingText(t *testing.T) {
	plans := protocolPlans(t)
	out := outputFor(plans.full, "::section ps", "1 0 init")
	out = []byte(strings.ReplaceAll(string(out), "\n", "\r\n"))
	raw, err := parseCollectOutput(append(out, "ignored after end\n"...), plans.full)
	require.NoError(t, err)
	assert.Equal(t, int64(5), raw.Now)
	assert.Equal(t, []process{{PID: 1, PPID: 0, Command: "init"}}, raw.Processes)
}

// The pane ID an agent's environment names is untrusted: any process of the
// user can set PANEMUX_PANE_ID to anything. Only a value with the shape a
// pane is given (internal/session's validPaneEnvID) is kept; the browser then
// matches it against the panes it knows.
func TestParseCollectOutput_KeepsOnlyPaneIDsOfTheShapeAPaneIsGiven(t *testing.T) {
	plans := protocolPlans(t)
	cases := map[string]bool{
		"pane-1790346631000-a1b2c":  true,
		"api_server.2":              true,
		strings.Repeat("a", 128):    true,
		strings.Repeat("a", 129):    false,
		"my pane":                   false,
		"it's":                      false,
		"a;id":                      false,
		"ペイン":                       false,
		"<img src=x onerror=alert>": false,
	}
	for value, keep := range cases {
		t.Run(value, func(t *testing.T) {
			raw, err := parseCollectOutput(outputFor(plans.full,
				"::section env", "42 "+value), plans.full)
			require.NoError(t, err)
			if keep {
				assert.Equal(t, map[int]string{42: value}, raw.PaneIDs)
			} else {
				assert.Empty(t, raw.PaneIDs)
			}
		})
	}
}

func TestParseCollectOutputRequiresAClock(t *testing.T) {
	plans := protocolPlans(t)
	lines := []string{collectHeader}
	for _, name := range plans.full.sections {
		lines = append(lines, "::section "+name)
	}
	lines = append(lines, "::end")
	_, err := parseCollectOutput(joinLines(lines...), plans.full)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no clock")
}
