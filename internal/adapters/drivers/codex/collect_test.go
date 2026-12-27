package codex

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	codexSessionA = "01a0e2b9-d054-7cc2-9278-a5e25ebcc524"
	codexSessionB = "01a0e2bc-bdf9-71b2-867a-df8302180efe"
)

func rolloutName(stamp, sessionID string) string {
	return "rollout-" + stamp + "-" + sessionID + ".jsonl"
}

func collectRows(rows map[string][]string) *Collected {
	c := &Collected{}
	for _, section := range []string{codexSectionOpen, codexSectionPermission, codexSectionRollouts} {
		for _, row := range rows[section] {
			c.AddRow(section, row)
		}
	}
	return c
}

// Each row of the codex-open section is one rollout a codex process holds
// open: its pid, how long it has run (ps's etime), the rollout's mtime and
// size, the newest thread_turns row, the last turn event and response item
// the rollout's tail holds, the cwd of its session_meta, and its path.
func TestCollected_ReadsTheCodexSections(t *testing.T) {
	openPath := "/remote/home/demo/.codex/sessions/2026/09/27/" + rolloutName("2026-09-27T11-57-03", codexSessionA)
	c := collectRows(map[string][]string{
		codexSectionOpen: {
			"899\t   02:05",
			"901\t??",
			"899\t   02:05\t1790510485 48396\tinProgress 1790510480\t" +
				`{"timestamp":"2026-09-27T11:58:30.057Z","ordinal":40,"type":"event_msg",` +
				`"payload":{"type":"task_started","turn_id":"x"}}` + "\t" +
				`{"timestamp":"2026-09-27T11:59:52.794Z","ordinal":67,"type":"response_item",` +
				`"payload":{"type":"function_call","id":"fc_1","name":"request_user_input","arguments":"{}"` + "\t" +
				`"cwd":"/tmp/sample-project"` + "\t" + `"originator":"codex-tui"` + "\t" + openPath,
			"900\t1-02:03:04\t1790510000 10\t\t\t\t\t\t/remote/home/demo/.codex/sessions/2026/09/27/" +
				rolloutName("2026-09-27T12-00-15", codexSessionB),
		},
		codexSectionRollouts: {
			"1790510485\t48396\t" + rolloutName("2026-09-27T11-57-03", codexSessionA) + "\t" +
				`"cwd":"/tmp/sample-project"` + "\t" + `"originator":"codex-tui"`,
			"1790500000\t17\t" + rolloutName("2026-09-27T09-00-00", codexSessionB) + "\t\t",
		},
	})

	assert.Equal(t, map[int]int64{899: 125}, c.Ages, "a process whose etime ps could not give has no age")
	assert.Equal(t, []OpenRollout{
		{
			PID: 899, Elapsed: 125, File: rolloutName("2026-09-27T11-57-03", codexSessionA),
			Rollout: Rollout{
				File:      rolloutName("2026-09-27T11-57-03", codexSessionA),
				SessionID: codexSessionA, CWD: "/tmp/sample-project", Originator: "codex-tui", ModTime: 1790510485, Size: 48396,
			},
			Turn: Turn{
				DBStatus: "inProgress", DBStartedAt: 1790510480,
				Event: "task_started", EventAt: 1790510310057,
				LastItem: "function_call", LastItemName: "request_user_input", LastItemAt: 1790510392794,
			},
		},
		{
			PID: 900, Elapsed: 93784, File: rolloutName("2026-09-27T12-00-15", codexSessionB),
			Rollout: Rollout{
				File:      rolloutName("2026-09-27T12-00-15", codexSessionB),
				SessionID: codexSessionB, ModTime: 1790510000, Size: 10,
			},
		},
	}, c.Open)
	assert.Equal(t, []Rollout{
		{File: rolloutName("2026-09-27T11-57-03", codexSessionA),
			SessionID: codexSessionA, CWD: "/tmp/sample-project", Originator: "codex-tui", ModTime: 1790510485, Size: 48396},
		{File: rolloutName("2026-09-27T09-00-00", codexSessionB), SessionID: codexSessionB, ModTime: 1790500000, Size: 17},
	}, c.Rollouts)
}

func TestCollected_SkipsMalformedRows(t *testing.T) {
	good := rolloutName("2026-09-27T11-57-03", codexSessionA)
	c := collectRows(map[string][]string{
		codexSectionOpen: {
			"x\t00:10",
			"0\t00:10",
			"899\t00:01\t1\t\t\t\t\t\t/x/" + good,
			"899\t00:01\t1 x\t\t\t\t\t\t/x/" + good,
			"not-a-pid\t00:01\t1 1\t\t\t\t\t\t/x/" + good,
			"0\t00:01\t1 1\t\t\t\t\t\t/x/" + good,
			"899\t00:01\t1 1\t\t\t\t", // too few fields
			"899\t00:01\tnope\t\t\t\t\t\t/x/" + good,
			"899\t00:01\t1 1\t\t\t\t\t\t/x/rollout-2026-09-27T11-57-03-not-a-uuid.jsonl",
			"899\t00:01\t1 1\t\t\t\t\t\t/x/other.jsonl",
		},
		codexSectionRollouts: {
			"x\t1\t" + good + "\t\t",
			"1\tx\t" + good + "\t\t",
			"1\t1\trollout-2026-09-27T11-57-03-" + codexSessionA + "-extra.jsonl\t\t",
			"1\t1",
		},
	})
	assert.Empty(t, c.Open)
	assert.Empty(t, c.Rollouts)
	assert.Empty(t, c.Ages)
}

func TestCodexScanDiagnosticRows(t *testing.T) {
	count, ok := parseCodexScanDiagnosticRow("X\tscan-metadata-withheld\t3")
	assert.True(t, ok)
	assert.Equal(t, 3, count)
	for _, row := range []string{
		"",
		"X\tscan-metadata-withheld",
		"X\tscan-metadata-withheld\t3\textra",
		"Y\tscan-metadata-withheld\t3",
		"X\tother\t3",
		"X\tscan-metadata-withheld\tnope",
		"X\tscan-metadata-withheld\t0",
		"X\tscan-metadata-withheld\t-1",
	} {
		parsed, ok := parseCodexScanDiagnosticRow(row)
		assert.False(t, ok, row)
		assert.Zero(t, parsed, row)
	}

	c := collectRows(map[string][]string{codexSectionOpen: {"X\tscan-metadata-withheld\t3"}})
	count, withheld := c.ScanMetadataWithheld()
	assert.True(t, withheld)
	assert.Equal(t, 3, count)
	count, withheld = c.Prepared().(interface{ ScanMetadataWithheld() (int, bool) }).ScanMetadataWithheld()
	assert.True(t, withheld, "the prepared collection keeps the diagnostic")
	assert.Equal(t, 3, count)
	count, withheld = (&Collected{}).ScanMetadataWithheld()
	assert.False(t, withheld)
	assert.Zero(t, count)
}

func TestJSONFragmentString(t *testing.T) {
	assert.Equal(t, "codex-tui", jsonFragmentString(`"originator":"codex-tui"`, `"originator":`))
	assert.Empty(t, jsonFragmentString(`"cwd":"codex-tui"`, `"originator":`), "another key")
	assert.Empty(t, jsonFragmentString(`"originator":"a\q"`, `"originator":`), "not a string codex could have written")
}

func TestTranscriptCWD(t *testing.T) {
	assert.Equal(t, "/workspace/user/api", transcriptCWD(`"cwd":"/workspace/user/api"`))
	assert.Empty(t, transcriptCWD(`"originator":"codex-tui"`), "another key")
	assert.Empty(t, transcriptCWD(`"cwd":"/workspace\q"`), "not a string codex could have written")
}

// A codex-rollouts row may end after the file name (no session_meta line
// read) or after the cwd (no source in it).
func TestCollected_ShortRolloutRows(t *testing.T) {
	name := rolloutName("2026-09-27T11-57-03", codexSessionA)
	c := collectRows(map[string][]string{codexSectionRollouts: {
		"1\t2\t" + name,
		"3\t4\t" + name + "\t" + `"cwd":"/workspace/user/api"`,
	}})
	assert.Equal(t, []Rollout{
		{File: name, SessionID: codexSessionA, ModTime: 1, Size: 2},
		{File: name, SessionID: codexSessionA, CWD: "/workspace/user/api", ModTime: 3, Size: 4},
	}, c.Rollouts)
}

// A row whose etime ps could not give still names the rollout; the process's
// age is then unknown (-1), and whatever else is missing reads as empty.
func TestCollected_OpenRowWithOnlyTheRollout(t *testing.T) {
	name := rolloutName("2026-09-27T11-57-03", codexSessionA)
	c := collectRows(map[string][]string{codexSectionOpen: {
		"899\t\t1790510485 12\tgarbage\tnot json\t{\"type\":\"response_item\"}\t\t\t/x/" + name,
	}})
	if assert.Len(t, c.Open, 1) {
		got := c.Open[0]
		assert.Equal(t, int64(-1), got.Elapsed)
		assert.Equal(t, Turn{}, got.Turn,
			"a thread_turns row without a start time and fragments without the markers read as nothing")
	}
}

func TestParseEtime(t *testing.T) {
	tests := []struct {
		in   string
		want int64
	}{
		{"00:00", 0},
		{"05", -1},
		{"02:05", 125},
		{"  02:05 ", 125},
		{"1:02:05", 3725},
		{"3-01:02:05", 3*86400 + 3725},
		{"", -1},
		{"a:b", -1},
		{"1:2:3:4", -1},
		{"x-01:02:03", -1},
		{"-1:00", -1},
		{"01:-5", -1},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, parseEtime(tt.in), "%q", tt.in)
	}
}

func TestRolloutSessionID(t *testing.T) {
	id, ok := rolloutSessionID(rolloutName("2026-09-27T11-57-03", codexSessionA))
	assert.True(t, ok)
	assert.Equal(t, codexSessionA, id)

	for _, bad := range []string{
		"rollout-" + codexSessionA + ".jsonl",
		rolloutName("2026-09-27T11-57-03", "--help"),
		rolloutName("2026-09-27T11-57-03", codexSessionA) + ".bak",
		"x" + rolloutName("2026-09-27T11-57-03", codexSessionA),
	} {
		_, ok := rolloutSessionID(bad)
		assert.False(t, ok, bad)
	}
}

func TestParseCodexTurn(t *testing.T) {
	tests := []struct {
		name, db, event, item string
		want                  Turn
	}{
		{name: "nothing", want: Turn{}},
		{name: "db row", db: "completed 1790510240", want: Turn{DBStatus: "completed", DBStartedAt: 1790510240}},
		{name: "db row without a start", db: "failed ", want: Turn{DBStatus: "failed"}},
		{name: "db row with a start that is not a number", db: "failed x", want: Turn{DBStatus: "failed"}},
		{name: "db row with a start of zero", db: "inProgress 0", want: Turn{DBStatus: "inProgress"}},
		{
			name: "turn aborted",
			event: `{"timestamp":"2026-09-27T11:58:30.5Z","type":"event_msg",` +
				`"payload":{"type":"turn_aborted","reason":"interrupted"}}`,
			want: Turn{Event: "turn_aborted", EventAt: 1790510310500},
		},
		{
			name:  "event without a timestamp",
			event: `{"type":"event_msg","payload":{"type":"task_complete"}}`,
			want:  Turn{Event: "task_complete"},
		},
		{
			name:  "event with an unreadable timestamp",
			event: `{"timestamp":"yesterday","type":"event_msg","payload":{"type":"task_complete"}}`,
			want:  Turn{Event: "task_complete"},
		},
		{
			name: "an item carries its own time",
			item: `{"timestamp":"2026-09-27T11:59:52.794Z","type":"response_item",` +
				`"payload":{"type":"function_call","name":"request_user_input","arguments":"{}"}}`,
			want: Turn{LastItem: "function_call", LastItemName: "request_user_input", LastItemAt: 1790510392794},
		},
		{
			name: "an item time that is not the line's own is not read",
			item: `{"type":"response_item","payload":{"type":"function_call","name":"request_user_input",` +
				`"timestamp":"2026-09-27T11:59:52.794Z"}}`,
			want: Turn{LastItem: "function_call", LastItemName: "request_user_input"},
		},
		{
			name: "an item with an unreadable time",
			item: `{"timestamp":"soon","type":"response_item","payload":{"type":"function_call","name":"request_user_input"}}`,
			want: Turn{LastItem: "function_call", LastItemName: "request_user_input"},
		},
		{
			name: "an item time before the epoch",
			item: `{"timestamp":"1960-01-01T00:00:00Z","type":"response_item","payload":{"type":"message"}}`,
			want: Turn{LastItem: "message"},
		},
		{
			name: "an item that is not a call has no name",
			item: `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[]}}`,
			want: Turn{LastItem: "message"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseCodexTurn(tt.db, tt.event, tt.item))
		})
	}
}

func TestParseCodexTurn_AnUnknownTurnEventIsKeptApart(t *testing.T) {
	turn := parseCodexTurn("",
		`{"timestamp":"2026-09-27T11:58:30.057Z","type":"event_msg","payload":{"type":"turn_started","turn_id":"x"}}`, "")
	assert.Empty(t, turn.Event)
	assert.Equal(t, "turn_started", turn.UnknownEvent)
	assert.Zero(t, turn.EventAt, "no time is read from an event this build does not know")

	diff := parseCodexTurn("", `{"type":"event_msg","payload":{"type":"turn_diff","unified_diff":""}}`, "")
	assert.Equal(t, Turn{}, diff, "turn_diff is not a turn's start or end")
}

// A codex/rollouts row carries the session_meta's cli_version last.
func TestCollected_RolloutRowWithAVersion(t *testing.T) {
	name := rolloutName("2026-09-27T11-57-03", codexSessionA)
	c := collectRows(map[string][]string{codexSectionRollouts: {
		"7\t9\t" + name + "\t\"cwd\":\"/w\"\t\"originator\":\"codex-tui\"\t\"cli_version\":\"0.160.1\"",
	}})
	if assert.Len(t, c.Rollouts, 1) {
		assert.Equal(t, "0.160.1", c.Rollouts[0].Version)
		assert.Equal(t, "codex-tui", c.Rollouts[0].Originator)
	}
}

func TestCollected_ReadsPermissionRows(t *testing.T) {
	turnA := "01a0ec57-1885-7d80-82a2-420432147b62"
	turnB := "01a0ec5e-bf05-7552-99da-92f79c51f8aa"
	c := collectRows(map[string][]string{codexSectionPermission: {
		codexSessionA + " " + turnA + " 1790510400",
		codexSessionB + " " + turnB,
		codexSessionB + " not-a-turn 1790510400",
		"not-a-session " + turnB + " 1790510400",
		codexSessionB + " " + turnB + " soon",
		codexSessionB + " " + turnB + " 0",
		"",
	}})
	assert.Equal(t, map[string]Permission{
		codexSessionA: {TurnID: turnA, At: 1790510400000},
	}, c.Permissions)
}

// The turn a task_started event starts is the turn a record names.
func TestParseCodexTurn_ReadsTheStartedTurnsID(t *testing.T) {
	turnA := "01a0ec57-1885-7d80-82a2-420432147b62"
	started := `{"timestamp":"2026-09-27T11:58:30.057Z","type":"event_msg","payload":{"type":"task_started","turn_id":"` +
		turnA + `"}}`
	assert.Equal(t, turnA, parseCodexTurn("", started, "").TurnID)
	complete := strings.Replace(started, "task_started", "task_complete", 1)
	assert.Empty(t, parseCodexTurn("", complete, "").TurnID, "a finished turn is no turn to wait in")
}

func TestIsCodexDaemon(t *testing.T) {
	assert.True(t, isCodexDaemon("/remote/home/demo/.codex/packages/app-server-daemon/releases/0.157.1/bin/codex "+
		"app-server --listen unix:// --managed-daemon", ""))
	assert.True(t, isCodexDaemon("codex -c x=y app-server", ""))
	assert.False(t, isCodexDaemon("codex exec app-server", ""))
	assert.False(t, isCodexDaemon("codex", ""))
	assert.False(t, isCodexDaemon("/usr/bin/app-server codex", ""))
}
