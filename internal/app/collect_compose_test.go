package app

import (
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
)

// Every agent the registry says collects has an adapter registered under
// its ID, and no adapter is registered for an agent that does not collect.
func TestCollectAdapters_MatchTheRegistry(t *testing.T) {
	registered := map[agent.ID]bool{}
	for _, r := range collectAdapters(agent.Registrations()) {
		registered[r.id] = true
	}
	for _, d := range agent.All() {
		assert.Equal(t, d.Has(agent.Collect), registered[d.ID], d.ID)
	}
}

// The cwd and env prefilter is composed from the adapters' hints, and lets
// through every process a task rule lists: a process it dropped would be
// listed without its working directory or pane.
// taskRuleSampleCommands are command lines the agents' Task rules are
// checked against. The uppercase Claude and Codex rows are deliberate
// negatives: their task rules match the lower-case CLI names exactly, while
// Devin's legacy case-insensitive rule still passes.
var taskRuleSampleCommands = []string{
	"claude", "/usr/local/bin/claude --verbose", "claude -p hello", "claude-code",
	"/home/user/.local/share/claude/versions/2.1.0", "claude --resume 5d0b91c2",
	"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js",
	"bun /opt/claude-code/cli.js --continue", "deno run claude/cli.ts",
	"codex", "/usr/local/bin/codex --yolo", "codex exec 'fix it'", "codex app-server --listen unix://",
	"/opt/homebrew/bin/codex resume 01a0e2b9-d054-7cc2-9278-000000000001", "codex -c model=o3 review",
	"codex-helper", "/usr/local/bin/codexx", "node /opt/codex/cli.js",
	"devin", "/usr/local/bin/devin --cloud", "devin -p hi", "devin acp", "devin-helper",
	"agy", "/usr/local/bin/agy-beta --mode plan",
	// The Task rules compare base names in lower case, so the prefilter does
	// too (issue #375).
	"/Applications/Claude.app/Contents/MacOS/CLAUDE", "/opt/Claude-Code/bin/x", "NODE /x/Claude/cli.js",
	"/usr/local/bin/CODEX", "Codex resume", "/usr/local/bin/DEVIN", "Devin --cloud",
}

var prefilterInvocation = regexp.MustCompile(
	`(?s)\t\} \| awk -F '\\t' -v cs='([^']*)' -v ci='([^']*)' -v css='([^']*)' -v cis='([^']*)' '\n(.*?)\n'\n\)\nif`)

func TestCollectPrefilter_CoversEveryTaskRule(t *testing.T) {
	for _, r := range collectAdapters(agent.Registrations()) {
		definition, ok := agent.Lookup(r.id)
		require.True(t, ok, r.id)
		for _, hint := range r.adapter.ProcessHints() {
			want := hint
			if definition.Detection.Task == nil || !definition.Detection.Task.CaseSensitiveNames {
				want = strings.ToLower(want)
			}
			if strings.HasPrefix(want, "/") {
				want = strings.ReplaceAll(regexp.QuoteMeta(want), `\`, `\\`)
			}
			assert.Contains(t, collectScript, want)
		}
	}
	m := prefilterInvocation.FindStringSubmatch(collectScript)
	require.NotNil(t, m, "the cwd section's executable prefilter")
	samples := slices.Concat(taskRuleSampleCommands, fixtureSampleCommands)
	var rows []string
	for i, command := range samples {
		rows = append(rows, "C\t"+strconv.Itoa(1000+i)+"\t"+command)
	}
	rows = append(rows, prefilterExecutableRows()...)
	//nolint:gosec // the program is collectScript's own constant
	cmd := exec.Command("awk", "-F", "\t",
		"-v", "cs="+m[1],
		"-v", "ci="+m[2],
		"-v", "css="+m[3],
		"-v", "cis="+m[4],
		m[5],
	)
	cmd.Stdin = strings.NewReader(strings.Join(rows, "\n") + "\n")
	out, err := cmd.Output()
	require.NoError(t, err)
	passed := map[string]bool{}
	for _, pid := range strings.Fields(string(out)) {
		passed[pid] = true
	}

	for _, d := range agent.All() {
		if d.Detection.Task == nil {
			continue
		}
		matched := 0
		for _, command := range samples {
			if !d.Detection.Task.Process(command, "") {
				continue
			}
			matched++
			assert.True(t, passed[strconv.Itoa(1000+slices.Index(samples, command))], "%s: %q", d.ID, command)
		}
		assert.Positive(t, matched, "%s matched none of the sample commands", d.ID)
	}
	assert.False(t, passed["2000"], "the desktop helper is not probed")
	assert.False(t, passed["2001"], "the desktop application is not probed")
	assert.True(t, passed["2002"], "desktop Claude Code below a path with spaces is probed")
	assert.True(t, passed["2003"], "codex below a path with spaces is probed")
	assert.True(t, passed["2004"], "a Claude node script below a path with spaces is probed")
	assert.False(t, passed["2005"], "a longer script name does not end at the declared path fragment")
}

// prefilterExecutableRows are command/exe rows for the desktop application
// helpers and spaced CLI installations of issue #629.
func prefilterExecutableRows() []string {
	const (
		helper     = "/Applications/Claude.app/Contents/Frameworks/Claude Helper.app/Contents/MacOS/Claude Helper"
		app        = "/Applications/Claude.app/Contents/MacOS/Claude"
		desktopCLI = "/Users/demo/home dir with spaces/Library/Application Support/Claude/claude-code-fixed/a/" +
			"claude.app/Contents/MacOS/claude"
		spacedCodex = "/Users/demo/home dir with spaces/.local/bin/codex"
	)
	var rows []string
	for i, tc := range []struct{ command, executable string }{
		{helper + " --type=renderer", helper},
		{app, app},
		{desktopCLI + " --args-from-env", desktopCLI},
		{spacedCodex, spacedCodex},
		{"node /home/demo/home dir with spaces/.npm/lib/node_modules/@anthropic-ai/claude-code/cli.js", "/usr/bin/node"},
		{"node /home/demo/home dir with spaces/.npm/lib/node_modules/@anthropic-ai/claude-code/cli.jsx", "/usr/bin/node"},
	} {
		pid := strconv.Itoa(2000 + i)
		rows = append(rows, "E\t"+pid+"\t"+tc.executable, "C\t"+pid+"\t"+tc.command)
	}
	return rows
}

// parityOutput is one host's output: the live sections with a waiting
// claude session, one in a state panemux does not know, a claude process no
// state file explains, a codex session waiting on a question and a codex
// process without a rollout yet; and the stopped sections.
func parityOutput() (live, stopped []string) {
	const rollout = "/home/demo/.codex/sessions/2026/10/16/" +
		"rollout-2026-10-16T00-00-00-01a0e2b9-d054-7cc2-9278-000000000001.jsonl"
	live = []string{
		collectHeader,
		"::now 1790346631",
		"::section agy/open",
		"::section claude/state",
		"::file 121.json",
		`{"pid":121,"sessionId":"5d0b91c2","cwd":"/workspace/user/project","status":"waiting",` +
			`"waitingFor":"approve Bash","statusUpdatedAt":1790346600000}`,
		"::file 122.json",
		`{"pid":122,"sessionId":"77aa","cwd":"/workspace/user/other","status":"mystery"}`,
		"::section codex/open",
		"131\t05:00",
		"131\t05:00\t1790346500 900\t\t" +
			`{"timestamp":"2026-10-16T00:00:00.000Z","type":"event_msg","payload":{"type":"task_started"}}` + "\t" +
			`{"timestamp":"2026-10-16T00:01:00.000Z","type":"response_item",` +
			`"payload":{"type":"function_call","name":"request_user_input"}}` +
			"\t\"cwd\":\"/workspace/user/api\"\t\"originator\":\"codex-tui\"\t" + rollout,
		"::section codex/permission",
		"::section devin/locks",
		"::section ps",
		"  89     1 bash",
		"  121    89 claude",
		"  122    89 claude --resume 77aa",
		"  123    89 claude",
		"  131    89 codex",
		"  132    89 codex",
		"::section exe",
		"::section tmux",
		"89 task-7c21",
		"::section cwd",
		"123 /workspace/user/unexplained",
		"132 /workspace/user/fresh",
		"::section argv",
		"::section env",
	}
	stopped = []string{
		"::section agy/conversations",
		"::section claude/transcripts",
		"1790346000\t5d0b91c2.jsonl\t\"cwd\":\"/workspace/user/project\"\t2048",
		"1790340000\told-session.jsonl\t\t17",
		"::section codex/rollouts",
		"1790300000\t500\trollout-2026-10-15T00-00-00-01a0e2b9-d054-7cc2-9278-000000000009.jsonl" +
			"\t\"cwd\":\"/w\"\t\"originator\":\"codex-tui\"",
		"::section devin/sessions",
	}
	return live, stopped
}

// One output read by the full and the attention collection lists the same
// running tasks: both decide a live task's state from the live sections
// alone. The full collection adds the stopped sessions and, from the
// conversation logs, a claude task's log version; nothing else differs.
func TestLiveTasks_AreTheSameInTheFullAndTheAttentionCollection(t *testing.T) {
	live, stopped := parityOutput()
	fullRaw, err := parseCollectOutput(joinLines(slices.Concat(live, stopped, []string{"::end"})...), collectPlan.full)
	require.NoError(t, err)
	attentionRaw, err := parseCollectOutput(joinLines(slices.Concat(live, []string{"::end"})...), collectPlan.live)
	require.NoError(t, err)

	full := buildTasks("build-box", fullRaw, collectedAt)
	attention := buildLiveTasks("build-box", attentionRaw, collectedAt)

	var fullLive []Task
	for _, task := range full {
		if task.Location.Kind == LocationNone {
			assert.Equal(t, domainagent.StateStop, task.State, task.ID)
			continue
		}
		if task.Agent == AgentClaude {
			task.Log = nil
		}
		fullLive = append(fullLive, task)
	}
	require.Len(t, attention, 5)
	assert.Equal(t, attention, fullLive)

	states := map[string]State{}
	for _, task := range attention {
		states[task.ID] = task.State
		if task.State != domainagent.StateWait {
			assert.Empty(t, task.WaitSignature, "%s: no wait is guessed", task.ID)
		}
	}
	assert.Equal(t, map[string]State{
		"ssh:build-box:claude:5d0b91c2":                            domainagent.StateWait,
		"ssh:build-box:claude:77aa":                                domainagent.StateUnknown,
		"ssh:build-box:claude:pid-123":                             domainagent.StateUnknown,
		"ssh:build-box:codex:01a0e2b9-d054-7cc2-9278-000000000001": domainagent.StateWait,
		"ssh:build-box:codex:pid-132":                              domainagent.StateRun,
	}, states)
}

// A session ID names a session only within its agent on its host: the
// same ID under the two agents, or on two hosts, is two tasks.
func TestBuildTasks_TellsTheSameSessionIDApartByHostAndAgent(t *testing.T) {
	const id = "01a0e2b9-d054-7cc2-9278-000000000007"
	raw := fixtureRaw{
		Now:           hostNow,
		Transcripts:   []transcript{{SessionID: id, ModTime: hostNow - 60}},
		CodexRollouts: []codexRollout{{SessionID: id, Originator: codexOriginatorTUI, ModTime: hostNow - 30}},
	}.snapshot()

	ids := map[string]agent.SessionKey{}
	for _, host := range []string{"", "build-box"} {
		for _, task := range buildTasks(host, raw, collectedAt) {
			ids[task.ID] = task.Key()
		}
	}
	assert.Equal(t, map[string]agent.SessionKey{
		"local:claude:" + id:         {Host: "", Agent: agent.Claude, SessionID: id},
		"local:codex:" + id:          {Host: "", Agent: agent.Codex, SessionID: id},
		"ssh:build-box:claude:" + id: {Host: "build-box", Agent: agent.Claude, SessionID: id},
		"ssh:build-box:codex:" + id:  {Host: "build-box", Agent: agent.Codex, SessionID: id},
	}, ids)
}

// A session's log version is its newest transcript's; among transcripts of
// one session with the same time (one ID in two project directories), the
// host's first is kept.
func TestBuildTasks_LogVersionIsTheNewestTranscript(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		Transcripts: []transcript{
			{SessionID: "sess-a", ModTime: hostNow - 60, Size: 10},
			{SessionID: "sess-a", ModTime: hostNow - 60, Size: 20},
			{SessionID: "sess-a", ModTime: hostNow - 600, Size: 30},
		},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1)
	assert.Equal(t, &LogVersion{ModTime: hostNow - 60, Size: 10}, tasks[0].Log)
}

// A snapshot with no part for an adapter is read as that adapter having
// reported nothing: a running claude no state file explains is still listed.
func TestBuildTasks_AnAdapterWithoutAPartReportsNothing(t *testing.T) {
	raw := rawSnapshot{Now: hostNow, Processes: []process{claudeProc(121, 1)}}
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1)
	assert.Equal(t, "local:claude:pid-121", tasks[0].ID)
	assert.Equal(t, domainagent.StateUnknown, tasks[0].State)
}
