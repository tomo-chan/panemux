package app_test

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostexec"
)

// characterizationLaunch is outside the collection behavior these tests pin.
type characterizationLaunch struct{}

func (characterizationLaunch) Launch(context.Context, app.LaunchRequest) (app.Launched, error) {
	return app.Launched{}, errors.New("launch is outside the characterization fixture")
}
func (characterizationLaunch) Resume(context.Context, string, string, string) (app.Launched, error) {
	return app.Launched{}, errors.New("resume is outside the characterization fixture")
}
func (characterizationLaunch) CanLaunch(string) bool  { return false }
func (characterizationLaunch) LaunchAgents() []string { return nil }

func newCharacterizationService(
	runLocal func(context.Context, string) ([]byte, error), now func() time.Time, logf func(string, ...any),
) *app.Service {
	execution := hostexec.New(hostexec.Options{RunLocal: runLocal, Now: now})
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     execution,
		Now:           now,
		Logf:          logf,
	})
	return app.New(app.Options{
		Execution:     hostlink.NewHostExecution(execution),
		Observer:      observer,
		TaskLauncher:  characterizationLaunch{},
		Registrations: agent.Registrations(),
		Now:           now,
		Logf:          logf,
	})
}

// These tests pin what a host's collection output turns into, through the
// application's public API only: app.New around an execution port whose local
// run answers the collection script, then Collect. They are the characterization
// the agent state rules are rebuilt against (docs/decisions/ideal-architecture.md), so
// they name no unexported function or type and hold whatever the code
// behind Collect becomes.

const (
	charNow       = int64(1_790_000_000) // the host's clock, in seconds
	charSession   = "01a0e2b9-d054-7cc2-9278-a5e25ebcc524"
	charTurn      = "01a0ec57-1885-7d80-82a2-420432147b62"
	charRollout   = "rollout-2026-09-27T11-57-03-" + charSession + ".jsonl"
	charRollPath  = "/remote/home/demo/.codex/sessions/2026/09/27/" + charRollout
	charStarted   = charNow - 120
	charClaudeSID = "live-sess"
)

var charCollectedAt = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

// scriptSection is a section line of the collection script.
var scriptSection = regexp.MustCompile(`echo '::section ([a-z/]+)'`)

// answerScript answers a collection script with the rows given for its
// sections, printing every other section it asks for empty, as a host with
// nothing in them would. A script without sections (the availability probe)
// gets no answer.
func answerScript(rows map[string][]string) func(context.Context, string) ([]byte, error) {
	return func(_ context.Context, script string) ([]byte, error) {
		names := scriptSection.FindAllStringSubmatch(script, -1)
		if len(names) == 0 {
			return nil, context.Canceled
		}
		out := []string{"::panemux-tasks v2", "::now " + strconv.FormatInt(charNow, 10)}
		for _, m := range names {
			out = append(out, "::section "+m[1])
			out = append(out, rows[m[1]]...)
		}
		out = append(out, "::end")
		return []byte(strings.Join(out, "\n") + "\n"), nil
	}
}

func claudeState(status, waitingFor string) []string {
	return []string{
		"::file 7.json",
		`{"pid":7,"sessionId":"` + charClaudeSID + `","cwd":"/workspace/user/project","status":"` + status +
			`","waitingFor":"` + waitingFor + `","statusUpdatedAt":` + strconv.FormatInt((charNow-10)*1000, 10) + `}`,
	}
}

// codexOpen is a codex/open row of pid 31 holding the session's rollout:
// db is the thread_turns answer ("<status> <started_at>"), event the
// rollout's last turn event and item its last item.
func codexOpen(etime, db, event, item string) string {
	return strings.Join([]string{
		"31", etime, strconv.FormatInt(charNow-30, 10) + " 100", db, event, item,
		`"cwd":"/workspace/user/project"`, `"originator":"codex-tui"`, charRollPath,
	}, "\t")
}

func codexStartedEvent() string {
	return `{"timestamp":"2026-09-27T11:58:30.057Z","type":"event_msg",` +
		`"payload":{"type":"task_started","turn_id":"` + charTurn + `"}}`
}

func inProgress(started int64) string { return "inProgress " + strconv.FormatInt(started, 10) }

// charAskUser is a rollout's last item when codex asks the user a question.
const charAskUser = `{"timestamp":"2026-09-27T11:59:00.000Z","type":"response_item",` +
	`"payload":{"type":"function_call","name":"request_user_input"}}`

var stateCases = []struct {
	rows       map[string][]string
	name       string
	id         string // "" when the output lists no task
	state      app.State
	waitingFor string
	location   app.LocationKind
	tmux       string
	signed     bool // the wait carries a wait signature
	attachable bool
}{
	{
		name: "claude busy",
		rows: map[string][]string{"claude/state": claudeState("busy", ""), "ps": {"7 1 claude"}},
		id:   "local:claude:" + charClaudeSID, state: domainagent.StateBusy, location: app.LocationOutside,
	},
	{
		name: "claude waiting names what it waits for",
		rows: map[string][]string{"claude/state": claudeState("waiting", "approve Bash"), "ps": {"7 1 claude"}},
		id:   "local:claude:" + charClaudeSID, state: domainagent.StateWait, waitingFor: "approve Bash", signed: true,
		location: app.LocationOutside,
	},
	{
		name: "claude idle",
		rows: map[string][]string{"claude/state": claudeState("idle", ""), "ps": {"7 1 claude"}},
		id:   "local:claude:" + charClaudeSID, state: domainagent.StateIdle, location: app.LocationOutside,
	},
	{
		name: "claude status this build does not know",
		rows: map[string][]string{"claude/state": claudeState("pondering", ""), "ps": {"7 1 claude"}},
		id:   "local:claude:" + charClaudeSID, state: domainagent.StateUnknown, location: app.LocationOutside,
	},
	{
		name: "claude state file whose process is gone lists nothing",
		rows: map[string][]string{"claude/state": claudeState("busy", "")},
	},
	{
		name: "claude process without a state file",
		rows: map[string][]string{"ps": {"7 1 claude"}},
		id:   "local:claude:pid-7", state: domainagent.StateUnknown, location: app.LocationOutside,
	},
	{
		name: "claude in a tmux pane, found through its parent",
		rows: map[string][]string{
			"claude/state": claudeState("busy", ""), "ps": {"5 1 zsh", "7 5 claude"},
			"tmux": {"5 1:1 work"},
		},
		id: "local:claude:" + charClaudeSID, state: domainagent.StateBusy,
		location: app.LocationTmux, tmux: "work", attachable: true,
	},
	{
		name: "claude transcript without a process is stopped",
		rows: map[string][]string{"claude/transcripts": {
			strconv.FormatInt(charNow-60, 10) + "\tstopped-sess.jsonl\t\"cwd\":\"/workspace/user/project\"\t10",
		}},
		id: "local:claude:stopped-sess", state: domainagent.StateStop, location: app.LocationNone,
	},
	{
		name: "codex turn in progress",
		rows: map[string][]string{"ps": {"31 1 codex"}, "codex/open": {
			codexOpen("10:00", inProgress(charStarted), codexStartedEvent(), ""),
		}},
		id: "local:codex:" + charSession, state: domainagent.StateBusy, location: app.LocationOutside,
	},
	{
		name: "codex turn completed",
		rows: map[string][]string{"ps": {"31 1 codex"}, "codex/open": {
			codexOpen("10:00", "completed "+strconv.FormatInt(charStarted, 10), "", ""),
		}},
		id: "local:codex:" + charSession, state: domainagent.StateIdle, location: app.LocationOutside,
	},
	{
		name: "codex turn status this build does not know",
		rows: map[string][]string{"ps": {"31 1 codex"}, "codex/open": {
			codexOpen("10:00", "paused "+strconv.FormatInt(charStarted, 10), codexStartedEvent(), ""),
		}},
		id: "local:codex:" + charSession, state: domainagent.StateUnknown, location: app.LocationOutside,
	},
	{
		name: "codex turn left over from before the process started",
		rows: map[string][]string{"ps": {"31 1 codex"}, "codex/open": {
			codexOpen("01:00", inProgress(charStarted), codexStartedEvent(), ""),
		}},
		id: "local:codex:" + charSession, state: domainagent.StateIdle, location: app.LocationOutside,
	},
	{
		name: "codex asking the user a question",
		rows: map[string][]string{"ps": {"31 1 codex"}, "codex/open": {
			codexOpen("10:00", inProgress(charStarted), codexStartedEvent(), charAskUser),
		}},
		id: "local:codex:" + charSession, state: domainagent.StateWait, waitingFor: "a question from codex",
		signed: true, location: app.LocationOutside,
	},
	{
		name: "codex permission request of the running turn",
		rows: map[string][]string{
			"ps":               {"31 1 codex"},
			"codex/open":       {codexOpen("10:00", inProgress(charStarted), codexStartedEvent(), "")},
			"codex/permission": {charSession + " " + charTurn + " " + strconv.FormatInt(charNow-40, 10)},
		},
		id: "local:codex:" + charSession, state: domainagent.StateWait, waitingFor: "a permission request from codex",
		signed: true, location: app.LocationOutside,
	},
	{
		name: "codex process without a readable rollout",
		rows: map[string][]string{"ps": {"31 1 codex"}},
		id:   "local:codex:pid-31", state: domainagent.StateRun, location: app.LocationOutside,
	},
	{
		name: "codex rollout without a process is stopped",
		rows: map[string][]string{"codex/rollouts": {
			strconv.FormatInt(charNow-60, 10) + "\t10\t" + charRollout + "\t\"cwd\":\"/workspace/user/project\"\t" +
				`"originator":"codex-tui"`,
		}},
		id: "local:codex:" + charSession, state: domainagent.StateStop, location: app.LocationNone,
	},
	{
		name: "devin lock with no detailed turn state",
		rows: map[string][]string{
			"ps": {"41 1 devin"},
			"devin/locks": {"41\tdevin-live\t" + strconv.FormatInt(charNow-3600, 10) + "\t" +
				strconv.FormatInt(charNow-30, 10) + "\t0\t0\t0\t/workspace/user/project"},
		},
		id: "local:devin:devin-live", state: domainagent.StateRun, location: app.LocationOutside,
	},
	{
		name: "devin process without a lock",
		rows: map[string][]string{"ps": {"41 1 devin"}},
		id:   "local:devin:pid-41", state: domainagent.StateRun, location: app.LocationOutside,
	},
	{
		name: "devin session row without a process is stopped",
		rows: map[string][]string{"devin/sessions": {
			strconv.FormatInt(charNow-60, 10) + "\tdevin-stopped\t" + strconv.FormatInt(charNow-3600, 10) +
				"\t0\t0\t0\t/workspace/user/project",
		}},
		id: "local:devin:devin-stopped", state: domainagent.StateStop, location: app.LocationNone,
	},
}

func TestCharacterization_HostOutputToTaskState(t *testing.T) {
	for _, tt := range stateCases {
		t.Run(tt.name, func(t *testing.T) {
			svc := newCharacterizationService(
				answerScript(tt.rows),
				func() time.Time { return charCollectedAt },
				func(string, ...any) {},
			)
			defer svc.Close()
			snap := svc.Collect(context.Background())
			require.Len(t, snap.Hosts, 1)
			require.Equal(t, app.HostOK, snap.Hosts[0].Status, snap.Hosts[0].Error)
			if tt.id == "" {
				assert.Empty(t, snap.Tasks)
				return
			}
			require.Len(t, snap.Tasks, 1, "%+v", snap.Tasks)
			task := snap.Tasks[0]
			assert.Equal(t, tt.id, task.ID)
			assert.Equal(t, tt.state, task.State)
			assert.Equal(t, tt.waitingFor, task.WaitingFor)
			assert.Equal(t, tt.signed, task.WaitSignature != "", "wait signature %q", task.WaitSignature)
			assert.Equal(t, tt.location, task.Location.Kind)
			assert.Equal(t, tt.tmux, task.Location.TmuxSession)
			assert.Equal(t, tt.attachable, task.Location.Attachable)
			assert.Equal(t, "", task.Host)
		})
	}
}

// "Input given" on a codex permission request shows the task busy until the
// same turn asks again; a dismissed signature leaves every other wait alone.
func TestCharacterization_InputGivenClearsOnlyThatWait(t *testing.T) {
	at := charNow - 40
	rows := func() map[string][]string {
		return map[string][]string{
			"ps":               {"31 1 codex"},
			"codex/open":       {codexOpen("10:00", inProgress(charStarted), codexStartedEvent(), "")},
			"codex/permission": {charSession + " " + charTurn + " " + strconv.FormatInt(at, 10)},
		}
	}
	svc := newCharacterizationService(
		func(ctx context.Context, script string) ([]byte, error) {
			// The availability probe runs beside the test and has no sections:
			// it must not read at, which the test moves between collections.
			if !scriptSection.MatchString(script) {
				return nil, context.Canceled
			}
			return answerScript(rows())(ctx, script)
		},
		func() time.Time { return charCollectedAt },
		func(string, ...any) {},
	)
	defer svc.Close()

	first := svc.Collect(context.Background()).Tasks
	require.Len(t, first, 1)
	require.Equal(t, domainagent.StateWait, first[0].State)
	assert.ErrorIs(t, svc.DismissWait(""), app.ErrInvalidWait)
	require.NoError(t, svc.DismissWait("some-other-wait"))
	assert.Equal(t, domainagent.StateWait, svc.Collect(context.Background()).Tasks[0].State)

	require.NoError(t, svc.DismissWait(first[0].WaitSignature))
	for _, snap := range []app.Snapshot{svc.Collect(context.Background()), svc.CollectAttention(context.Background())} {
		require.Len(t, snap.Tasks, 1)
		assert.Equal(t, domainagent.StateBusy, snap.Tasks[0].State)
		assert.Empty(t, snap.Tasks[0].WaitSignature)
	}

	at = charNow - 5
	again := svc.Collect(context.Background()).Tasks[0]
	assert.Equal(t, domainagent.StateWait, again.State, "the next request in the same turn waits again")
	assert.NotEqual(t, first[0].WaitSignature, again.WaitSignature)
}
