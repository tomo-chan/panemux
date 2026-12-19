package tasks

import (
	"regexp"
	"sort"
	"time"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// State is a task's column on the dashboard; internal/domain/agent decides
// it, and these names are that package's.
type State = domainagent.State

// The states; see internal/domain/agent.
const (
	StateBusy    = domainagent.StateBusy
	StateWait    = domainagent.StateWait
	StateIdle    = domainagent.StateIdle
	StateRun     = domainagent.StateRun
	StateUnknown = domainagent.StateUnknown
	StateStop    = domainagent.StateStop
)

// Agent kinds.
const (
	AgentClaude = string(agent.Claude)
	AgentCodex  = string(agent.Codex)
	AgentDevin  = string(agent.Devin)
)

// LocationKind and Location are the collection port's plain location values;
// the task API keeps using the same types through these aliases.
type LocationKind = ports.LocationKind
type Location = ports.Location

const (
	LocationTmux    = ports.LocationTmux
	LocationOutside = ports.LocationOutside
	LocationNone    = ports.LocationNone
	LocationDaemon  = ports.LocationDaemon
)

// Task is one agent session on one host.
type Task struct {
	StatusSince *time.Time `json:"status_since,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	// Log is the version of the session's conversation log the collection
	// saw, nil when none was collected. It is what a summary is keyed on,
	// and is not part of the API.
	Log *LogVersion `json:"-"`
	// Host is the ssh_connections key, or "" for the panemux host itself.
	Host       string `json:"host"`
	ID         string `json:"id"`
	Agent      string `json:"agent"`
	SessionID  string `json:"session_id,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	State      State  `json:"state"`
	WaitingFor string `json:"waiting_for,omitempty"`
	// WaitSignature identifies the wait a task in StateWait is in, when the
	// agent recorded when it began; see waitSignature.
	WaitSignature string   `json:"wait_signature,omitempty"`
	Location      Location `json:"location"`
	PID           int      `json:"pid,omitempty"`
}

// WorkdirSession is the session the task names, for internal/session's
// Workdir capability to resolve every working directory of. The log is left
// for the agent's adapter to find: LogVersion carries a rollout's name, not
// where it is.
func (t Task) WorkdirSession() session.WorkdirSession {
	return session.WorkdirSession{
		Key: agent.SessionKey{Host: t.Host, Agent: agent.ID(t.Agent), SessionID: t.SessionID},
		PID: t.PID, CWD: t.CWD,
	}
}

// LogVersion is the collection port's conversation-log version, kept as an
// alias because summaries key their work on the same value.
type LogVersion = ports.LogVersion

// maxStoppedTasks caps the stopped sessions listed per host (issue #252:
// the last 7 days, at most 50 per host).
const maxStoppedTasks = 50

// maxParentWalk bounds the walk up the process tree; a real tree is far
// shallower, and the bound also ends a cycle in a malformed `ps` listing.
const maxParentWalk = 64

// validSessionID is the shape a Claude Code session id must have before it
// is used in an id or a file name. It matches internal/session's own
// validClaudeSessionID.
var validSessionID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// validTmuxSessionName is the tmux session name a pane config accepts. It
// matches internal/session's validTmuxSessionName, the guard in front of the
// `tmux new-session -A -s <name>` a pane runs.
var validTmuxSessionName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// validPaneID is the PANEMUX_PANE_ID value collection keeps. It matches
// internal/session's validPaneEnvID, the only IDs a pane's shell is given.
var validPaneID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// claudeState is the part of ~/.claude/sessions/<pid>.json the dashboard
// reads, as internal/session's one parser reads it.
type claudeState = session.ClaudeSessionState

// UnreadableReason is why a Claude Code state file could not be read.
type UnreadableReason string

// Unreadable reasons: the file is not a JSON object, its pid is missing or
// not a positive integer, or its sessionId is missing or not a session ID.
const (
	UnreadableNotJSON          = UnreadableReason(session.ClaudeStateNotJSON)
	UnreadableInvalidPID       = UnreadableReason(session.ClaudeStateInvalidPID)
	UnreadableInvalidSessionID = UnreadableReason(session.ClaudeStateInvalidSessionID)
)

// Bounds, in runes, on the host-supplied text an unreadable state file
// carries to the API and the log.
const (
	maxUnreadableFileName = 128
	maxUnreadableDetail   = 120
)

// UnreadableStateFile is a state file under ~/.claude/sessions that could
// not be read (issue #313). It is not a task; the dashboard shows it as a
// diagnostic so the operator can compare it with what panemux reads.
type UnreadableStateFile struct {
	// Location is where PID runs, present with PID.
	Location *Location        `json:"location,omitempty"`
	File     string           `json:"file"`
	Reason   UnreadableReason `json:"reason"`
	// Detail is what was found: the JSON error, or the offending field's
	// value as written, bounded and without control characters.
	Detail string `json:"detail,omitempty"`
	// SourceName is the file's full name, which tells two files apart when
	// their bounded File is the same.
	SourceName string `json:"-"`
	// PID is the live claude process the file name (<pid>.json) names;
	// omitted when the name carries no pid.
	PID int `json:"pid,omitempty"`
}

// buildTasks turns one host's raw collection into tasks. host is "" for the
// panemux host. collectedAt is panemux's own clock when the output arrived:
// every time a host reports is converted by its age against the host's own
// clock (raw.Now), so a host whose clock is off does not shift the dashboard.
func buildTasks(host string, raw rawSnapshot, collectedAt time.Time) []Task {
	tasks, _, _ := buildTasksWithDiagnostics(host, raw, collectedAt)
	return tasks
}

// buildTasksWithDiagnostics is buildTasks with the host's unreadable state
// files, ordered by file name, and what each agent wrote in a format this
// build does not know.
func buildTasksWithDiagnostics(
	host string, raw rawSnapshot, collectedAt time.Time,
) ([]Task, []UnreadableStateFile, map[agent.ID]formatReport) {
	b := newTaskBuilder(host, raw, collectedAt)
	live := b.liveTasks()
	tasks := b.withLogVersions(append(live, b.stoppedTasks()...))
	var unreadable []UnreadableStateFile
	formats := map[agent.ID]formatReport{}
	for _, a := range b.agents {
		if d, ok := a.collected.(ports.StateFileDiagnostics); ok {
			for _, problem := range d.StateFileProblems(b.observation) {
				unreadable = append(unreadable, b.unreadableStateFile(problem))
			}
		}
		if f, ok := a.collected.(ports.FormatDiagnostics); ok {
			formats[a.id] = formatReportFrom(f.InspectFormats(b.observation))
		}
	}
	return tasks, unreadable, formats
}

// buildLiveTasks is buildTasks without the stopped sessions and their log
// versions: the running tasks alone, as the attention collection lists them.
// A Devin lock's own metadata already carries the live session's activity.
func buildLiveTasks(host string, raw rawSnapshot, collectedAt time.Time) []Task {
	return newTaskBuilder(host, raw, collectedAt).liveTasks()
}

// unreadableStateFile enriches a driver's state-file problem with the same
// bounds and process location the API has always carried.
func (b *taskBuilder) unreadableStateFile(problem ports.StateFileProblem) UnreadableStateFile {
	file := UnreadableStateFile{
		SourceName: problem.Name,
		File:       boundedText(problem.Name, maxUnreadableFileName),
		Reason:     UnreadableReason(problem.Reason),
		Detail:     boundedText(problem.Detail, maxUnreadableDetail),
	}
	if problem.PID > 0 {
		location := b.locationFor(problem.PID)
		file.PID, file.Location = problem.PID, &location
	}
	return file
}

// formatReportFrom folds a driver's plain format facts into the bounded,
// counted report availability uses.
func formatReportFrom(facts ports.FormatFacts) formatReport {
	var report formatReport
	for _, observation := range facts.Observations {
		report.add(observation.Kind, observation.Example)
	}
	for _, version := range facts.Versions {
		report.observeVersion(version.Version, version.At)
	}
	return report
}

type taskBuilder struct {
	collectedAt time.Time
	procs       map[int]process
	panes       map[int]tmuxPane
	host        string
	observation ports.HostObservation
	// liveSessions are each adapter's live sessions as the adapter returned
	// them, kept for that adapter's stopped-session narrowing.
	liveSessions map[agent.ID][]ports.Session
	// locationCache is the locations resolved for sessions and diagnostics,
	// computed lazily so ordinary processes never walk their parent chain.
	locationCache map[int]ports.Location
	// agents are the adapters' prepared parts, in registration order. An
	// adapter the output has no part for gets an empty one.
	agents []builderAgent
	raw    rawSnapshot
}

type builderAgent struct {
	collected ports.AgentCollection
	id        agent.ID
}

func newTaskBuilder(host string, raw rawSnapshot, collectedAt time.Time) *taskBuilder {
	b := &taskBuilder{
		host:          host,
		raw:           raw,
		collectedAt:   collectedAt,
		procs:         make(map[int]process, len(raw.Processes)),
		panes:         make(map[int]tmuxPane, len(raw.TmuxPanes)),
		locationCache: make(map[int]ports.Location),
	}
	for _, p := range raw.Processes {
		b.procs[p.PID] = p
	}
	for _, p := range raw.TmuxPanes {
		b.panes[p.PanePID] = p
	}
	b.observation = ports.HostObservation{
		Host:         host,
		Now:          raw.Now,
		Processes:    append([]ports.Process(nil), raw.Processes...),
		ProcessByPID: b.procs,
		ProcessCWDs:  raw.ProcessCWDs,
	}
	for _, r := range collectPlan.full.adapters {
		collected, ok := raw.Agents[r.id]
		if !ok {
			collected = r.adapter.NewCollection()
		}
		b.agents = append(b.agents, builderAgent{id: r.id, collected: collected.Prepared()})
	}
	return b
}

// liveTasks are every adapter's running tasks, ordered by ID.
func (b *taskBuilder) liveTasks() []Task {
	var live []Task
	b.liveSessions = make(map[agent.ID][]ports.Session, len(b.agents))
	for _, a := range b.agents {
		sessions := a.collected.LiveSessions(b.observation)
		b.liveSessions[a.id] = append([]ports.Session(nil), sessions...)
		for _, session := range sessions {
			live = append(live, b.taskForSession(a.id, session))
		}
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — ids are unique within a host, so no two compare equal
	sort.Slice(live, func(i, j int) bool { return live[i].ID < live[j].ID })
	return live
}

// taskForSession assembles the task core's API value from a driver's plain
// session. The driver supplies identity material, timestamps on the host's
// clock and evidence; the builder owns the public ID, clock conversion and
// state reduction.
func (b *taskBuilder) taskForSession(id agent.ID, session ports.Session) Task {
	vendor := string(id)
	location := session.Location
	if location.Kind == "" {
		location = b.locationFor(session.PID)
	}
	task := Task{
		Host:      b.host,
		ID:        b.id(vendor, session.SessionID, session.PID),
		Agent:     vendor,
		SessionID: session.SessionID,
		CWD:       session.CWD,
		Log:       session.Log,
		StartedAt: b.hostMillis(session.StartedAt),
		Location:  location,
		PID:       session.PID,
	}
	evidence := append([]domainagent.Evidence(nil), session.Evidence...)
	b.decide(&task, evidence...)
	return task
}

// stoppedTasks are the sessions no live task handles, newest first across
// the agents and at most maxStoppedTasks of them together. Each adapter
// narrows its own logs; among equal times the adapters' registration order,
// and each adapter's own order, are kept.
func (b *taskBuilder) stoppedTasks() []Task {
	var candidates []stoppedCandidate
	for _, a := range b.agents {
		for _, session := range a.collected.StoppedSessions(b.observation, b.liveSessions[a.id]) {
			candidates = append(candidates, stoppedCandidate{
				agent: string(a.id), sessionID: session.SessionID, cwd: session.CWD, modTime: session.ModTime,
			})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].modTime > candidates[j].modTime })
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at exactly the cap the slice keeps every candidate
	if len(candidates) > maxStoppedTasks {
		candidates = candidates[:maxStoppedTasks]
	}
	tasks := make([]Task, 0, len(candidates))
	for _, c := range candidates {
		task := Task{
			Host:      b.host,
			ID:        b.id(c.agent, c.sessionID, 0),
			Agent:     c.agent,
			SessionID: c.sessionID,
			CWD:       c.cwd,
			Location:  Location{Kind: LocationNone},
		}
		// The log's last write is when the session stopped, as far as the
		// host shows.
		b.decide(&task, domainagent.Evidence{
			Source: domainagent.SourceProcess, Reading: domainagent.ReadingExited, Since: c.modTime * 1000,
		})
		tasks = append(tasks, task)
	}
	return tasks
}

// stoppedCandidate is a conversation log that may be listed as a stopped
// task.
type stoppedCandidate struct {
	agent, sessionID, cwd string
	modTime               int64
}

// withLogVersions lets each task's adapter supply the version of its log.
func (b *taskBuilder) withLogVersions(tasks []Task) []Task {
	for i := range tasks {
		for _, a := range b.agents {
			if tasks[i].Agent == string(a.id) {
				tasks[i].Log = a.collected.LogVersionFor(tasks[i].SessionID, tasks[i].Log)
			}
		}
	}
	return tasks
}

// decide sets task's state from evidence through internal/domain/agent's
// Reduce: the vendor code reads its files into evidence, and decides no
// state itself. Every piece is observed at this collection.
func (b *taskBuilder) decide(task *Task, evidence ...domainagent.Evidence) {
	for i := range evidence {
		evidence[i].Observed = b.raw.Now * 1000
	}
	a := domainagent.Reduce(domainagent.Observation{
		Key:      domainagent.Key{Host: b.host, Vendor: task.Agent, SessionID: task.SessionID},
		Evidence: evidence,
		Answered: b.raw.Answered,
	})
	task.State, task.StatusSince = a.State, b.hostMillis(a.Since)
	task.WaitingFor, task.WaitSignature = a.WaitingFor, a.WaitID
}

// Key is the task's session key; it is not Valid while the session ID is
// unknown.
func (t Task) Key() agent.SessionKey {
	return agent.SessionKey{Host: t.Host, Agent: agent.ID(t.Agent), SessionID: t.SessionID}
}

// id is the ID of the session of agent on this host: by its session ID, or
// by its process, pid, while it has none.
func (b *taskBuilder) id(agent, sessionID string, pid int) string {
	return domainagent.Key{Host: b.host, Vendor: agent, SessionID: sessionID}.ID(pid)
}

// locationFor resolves the one process a session, diagnostic or board agent
// is bound to. Results are cached within this collection; no process's
// parents are walked before a driver or the board actually uses that process.
func (b *taskBuilder) locationFor(pid int) Location {
	if location, ok := b.locationCache[pid]; ok {
		return location
	}
	location := b.locate(pid)
	b.locationCache[pid] = location
	return location
}

// locate walks from pid up its parents until one is a tmux pane's process.
// An agent outside tmux carries the pane its own environment names; an
// ancestor's is not used, as the agent is what inherited it from the pane.
func (b *taskBuilder) locate(pid int) Location {
	if pane, ok := b.tmuxPane(pid); ok {
		return Location{
			Kind: LocationTmux, TmuxSession: pane.Session,
			Attachable: validTmuxSessionName.MatchString(pane.Session),
		}
	}
	return Location{Kind: LocationOutside, PaneID: b.raw.PaneIDs[pid]}
}

func (b *taskBuilder) tmuxPane(pid int) (tmuxPane, bool) {
	seen := map[int]bool{}
	for current, steps := pid, 0; steps < maxParentWalk; steps++ {
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — parsed PIDs and parent PIDs cannot be negative
		if current <= 0 || seen[current] {
			break
		}
		seen[current] = true
		if pane, ok := b.panes[current]; ok {
			return pane, true
		}
		proc, ok := b.procs[current]
		if !ok {
			break
		}
		current = proc.PPID
	}
	return tmuxPane{}, false
}

// hostMillis converts a host timestamp (Unix milliseconds on the host's own
// clock) to panemux's clock by its age. Zero means "not reported". A
// timestamp ahead of the host's clock is treated as "just now".
func (b *taskBuilder) hostMillis(millis int64) *time.Time {
	if millis <= 0 {
		return nil
	}
	age := time.Duration(b.raw.Now*1000-millis) * time.Millisecond
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at zero the clamp assigns the value it already holds
	if age < 0 {
		age = 0
	}
	t := b.collectedAt.Add(-age)
	return &t
}

func firstNonZero(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}
