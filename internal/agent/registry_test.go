package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

// The registered set is a compatibility contract: Agent Board's detected
// types, the task board's two agents, and their order (the first matching
// Board rule wins) must not move without a deliberate change here.
var shippedAgentIDs = []ID{ID("agy"), Claude, Codex, Cursor, Devin, Gemini, GrokBuild, OpenCode}

func TestRegisteredAgents(t *testing.T) {
	ids := definitionIDs(registered())
	require.GreaterOrEqual(t, len(ids), len(shippedAgentIDs))
	assert.Equal(t, shippedAgentIDs, ids[:len(shippedAgentIDs)])

	want := map[ID]struct {
		caps []Capability
	}{
		ID("agy"): {[]Capability{Detect, Collect, Launch, Resume, Workdir, Summary, Board}},
		Claude:    {[]Capability{Detect, Collect, Launch, Resume, Workdir, Summary, Board}},
		Codex:     {[]Capability{Detect, Collect, Launch, Resume, Workdir, Summary, Board}},
		Cursor:    {[]Capability{Detect, Board}},
		Devin:     {[]Capability{Detect, Collect, Launch, Resume, Workdir, Summary, Board}},
		Gemini:    {[]Capability{Detect, Board}},
		GrokBuild: {[]Capability{Detect, Board}},
		OpenCode:  {[]Capability{Detect, Board}},
	}
	for _, d := range registered()[:len(shippedAgentIDs)] {
		w := want[d.ID]
		assert.Equal(t, w.caps, d.Capabilities, d.ID)
		for _, c := range w.caps {
			assert.True(t, d.Has(c), "%s declares %s", d.ID, c)
		}
		assert.False(t, d.Has(Usage), "%s: no agent declares the usage capability yet (#345)", d.ID)
	}
}

func TestRegisteredDefinitionsAreValid(t *testing.T) {
	require.NoError(t, Validate(registered()))
}

func TestAllReturnsACopy(t *testing.T) {
	firstID := All()[0].ID
	firstCapability := All()[0].Capabilities[0]
	all := All()
	all[0].ID = "mutated"
	all[0].Capabilities[0] = Usage
	assert.Equal(t, firstID, All()[0].ID)
	assert.Equal(t, firstCapability, All()[0].Capabilities[0])
}

func TestLookupAndResolve(t *testing.T) {
	d, ok := Lookup(Claude)
	require.True(t, ok)
	assert.Equal(t, "Claude Code", d.DisplayName)
	_, ok = Lookup("claude-code")
	assert.False(t, ok, "an alias is not an ID")
	d, ok = Lookup(Devin)
	require.True(t, ok)
	assert.Equal(t, "Devin CLI", d.DisplayName)
	d, ok = Lookup(ID("agy"))
	require.True(t, ok)
	assert.Equal(t, "Antigravity CLI", d.DisplayName)

	for name, want := range map[string]ID{
		"agy": ID("agy"), "claude": Claude, "claude-code": Claude, "codex": Codex,
		"devin": Devin, "grok-build": GrokBuild,
	} {
		got, ok := Resolve(name)
		assert.True(t, ok, name)
		assert.Equal(t, want, got, name)
	}
	for _, name := range []string{"", "Claude", "unknown-agent", "claude-*"} {
		_, ok := Resolve(name)
		assert.False(t, ok, name)
	}
}

func validDef(id ID) Definition {
	return Definition{
		ID: id, DisplayName: string(id), Capabilities: []Capability{Detect, Workdir},
		Detection: Detection{Task: &TaskRule{Process: named(string(id)), UnknownArgs: Accept}},
	}
}

func boardDef(id ID) Definition {
	d := validDef(id)
	d.Capabilities = []Capability{Detect, Workdir, Board}
	d.Detection.Board = &ProcessRule{Patterns: []string{string(id)}, UnknownArgs: Accept}
	return d
}

func modDef(id ID, f func(*Definition)) Definition {
	d := validDef(id)
	f(&d)
	return d
}

func aliased(id ID, aliases ...string) Definition {
	return modDef(id, func(d *Definition) { d.Aliases = aliases })
}

func anyProcess(string, string, ...[]string) bool { return true }

// named matches a command whose program is exactly name.
func named(name string) func(string, string, ...[]string) bool {
	return func(command, _ string, _ ...[]string) bool { return strings.Fields(command + " ")[0] == name }
}

func assertAllRejected(t *testing.T, cases map[string][]Definition) {
	t.Helper()
	for name, defs := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, Validate(defs))
		})
	}
}

func TestValidateRejectsNames(t *testing.T) {
	assertAllRejected(t, map[string][]Definition{
		"no definitions":         nil,
		"duplicate ID":           {validDef("a"), validDef("a")},
		"empty ID":               {validDef("")},
		"uppercase ID":           {validDef("Claude")},
		"ID with slash":          {validDef("a/b")},
		"ID starting with digit": {validDef("1a")},
		"ID with trailing dash":  {validDef("a-")},
		"empty display name":     {modDef("a", func(d *Definition) { d.DisplayName = "" })},
		"invalid alias":          {aliased("a", "A B")},
		"alias equals own ID":    {aliased("a", "a")},
		"alias equals other ID":  {validDef("a"), aliased("b", "a")},
		"alias collision":        {aliased("a", "x"), aliased("b", "x")},
		"ID equals other alias":  {aliased("a", "b"), validDef("b")},
	})
}

func TestValidateRejectsCapabilities(t *testing.T) {
	assertAllRejected(t, map[string][]Definition{
		"unknown capability":   {modDef("a", func(d *Definition) { d.Capabilities = append(d.Capabilities, "teleport") })},
		"duplicate capability": {modDef("a", func(d *Definition) { d.Capabilities = append(d.Capabilities, Detect) })},
		"no capabilities":      {modDef("a", func(d *Definition) { d.Capabilities = nil })},
		"board without rule": {modDef("a", func(d *Definition) {
			d.Capabilities = []Capability{Detect, Workdir, Board}
		})},
		"board rule undeclared": {modDef("a", func(d *Definition) {
			d.Detection.Board = &ProcessRule{Patterns: []string{"a"}, UnknownArgs: Accept}
		})},
		"detect without rule": {modDef("a", func(d *Definition) { d.Detection = Detection{} })},
		"rule without detect": {modDef("a", func(d *Definition) { d.Capabilities = []Capability{Workdir, Launch} })},
		"collect without task": {modDef("a", func(d *Definition) {
			d.Capabilities = []Capability{Detect, Collect, Board}
			d.Detection = Detection{Board: &ProcessRule{Patterns: []string{"a"}, UnknownArgs: Accept}}
		})},
		"workdir without rule": {modDef("a", func(d *Definition) {
			d.Capabilities = []Capability{Detect, Workdir, Board}
			d.Detection = Detection{Board: &ProcessRule{Patterns: []string{"a"}, UnknownArgs: Accept}}
		})},
	})
}

func TestValidateRejectsRules(t *testing.T) {
	withPatterns := func(patterns ...string) Definition {
		d := boardDef("a")
		d.Detection.Board.Patterns = patterns
		return d
	}
	withBoard := func(f func(*ProcessRule)) Definition {
		d := boardDef("a")
		f(d.Detection.Board)
		return d
	}
	withTask := func(rule TaskRule) Definition {
		return modDef("a", func(d *Definition) {
			d.Capabilities = []Capability{Detect, Workdir, Collect}
			d.Detection.Task = &rule
		})
	}
	assertAllRejected(t, map[string][]Definition{
		"empty patterns":              {withPatterns()},
		"uppercase pattern":           {withPatterns("A")},
		"inner wildcard":              {withPatterns("a*b")},
		"bare wildcard":               {withPatterns("*")},
		"dash-only wildcard":          {withPatterns("-*")},
		"double-dash wildcard":        {withPatterns("a--*")},
		"empty exclude token":         {withBoard(func(r *ProcessRule) { r.ExcludeTokens = []string{""} })},
		"unknown args policy":         {withBoard(func(r *ProcessRule) { r.UnknownArgs = "maybe" })},
		"missing args policy":         {withBoard(func(r *ProcessRule) { r.UnknownArgs = "" })},
		"task rule no process":        {withTask(TaskRule{UnknownArgs: Accept})},
		"unknown task policy":         {withTask(TaskRule{Process: anyProcess, UnknownArgs: "maybe"})},
		"interactive without process": {withTask(TaskRule{Interactive: anyProcess, UnknownArgs: Accept})},
	})
}

func TestValidateAccepts(t *testing.T) {
	a := aliased("a", "a-cli")
	b := boardDef("grok-build")
	b.Capabilities = append(b.Capabilities, Usage)
	b.Detection.Board.Patterns = []string{"grok", "grok-*"}
	b.Detection.Board.ExcludeTokens = []string{"-p"}
	c := validDef("c")
	c.Capabilities = []Capability{Detect, Collect, Workdir}
	c.Detection.Task = &TaskRule{Process: anyProcess, UnknownArgs: Reject}
	taskOnly := Definition{
		ID: "d", DisplayName: "d", Capabilities: []Capability{Detect, Collect},
		Detection: Detection{Task: &TaskRule{Process: anyProcess, UnknownArgs: Accept}},
	}
	detectBoardWithTask := Definition{
		ID: "e", DisplayName: "e", Capabilities: []Capability{Detect, Board},
		Detection: Detection{
			Board: &ProcessRule{Patterns: []string{"e"}, UnknownArgs: Accept},
			Task:  &TaskRule{Process: anyProcess, UnknownArgs: Accept},
		},
	}
	assert.NoError(t, Validate([]Definition{a, b, c, taskOnly, detectBoardWithTask}))
}

func TestNewRegistryPanicsOnInvalidDefinitions(t *testing.T) {
	assert.Panics(t, func() { newRegistry([]Definition{validDef("a"), validDef("a")}) })
}

// A process whose program matches one agent's rule belongs to that agent:
// an exclude token makes it no agent's, rather than handing it to a later
// agent whose patterns overlap.
func TestMatchStopsAtFirstMatchingProgram(t *testing.T) {
	first := boardDef("a")
	first.Detection.Board.Patterns = []string{"a-*"}
	first.Detection.Board.ExcludeTokens = []string{"-p"}
	second := boardDef("b")
	second.Detection.Board.Patterns = []string{"a-*"}
	r := newRegistry([]Definition{first, second})

	_, ok := r.match("a-x -p", func(d Detection) *ProcessRule { return d.Board })
	assert.False(t, ok, "excluded by the first matching program's rule")
	d, ok := r.match("a-x", func(d Detection) *ProcessRule { return d.Board })
	assert.True(t, ok)
	assert.Equal(t, ID("a"), d.ID)
}

func TestBoardRuleInteractiveOverridesExcludeTokens(t *testing.T) {
	d := boardDef("a")
	d.Detection.Board.ExcludeTokens = []string{"x"}
	d.Detection.Board.Interactive = func(command, _ string, _ ...[]string) bool {
		return command == "a x"
	}
	r := newRegistry([]Definition{d})

	matched, ok := r.match("a x", func(d Detection) *ProcessRule { return d.Board })
	require.True(t, ok, "the structured predicate decides even when a legacy token appears")
	assert.Equal(t, ID("a"), matched.ID)
	_, ok = r.match("a server", func(d Detection) *ProcessRule { return d.Board })
	assert.False(t, ok, "the structured predicate also decides when no legacy token appears")
}

// The same holds for the Task rule a pane's session is found by: a headless
// run of the first agent whose program matches is no agent's session.
func TestMatchInteractiveSessionStopsAtFirstMatchingProgram(t *testing.T) {
	notC := func(command, executable string, _ ...[]string) bool { return !named("c")(command, executable) }
	first := validDef("a")
	first.Detection.Task.Process = notC
	first.Detection.Task.Interactive = func(command, _ string, _ ...[]string) bool {
		return !strings.Contains(command, "-p")
	}
	second := validDef("b")
	second.Detection.Task.Process = notC
	taskOnly := validDef("c")
	taskOnly.Capabilities = []Capability{Detect, Collect}
	taskOnly.Detection.Task.Process = named("c")
	r := newRegistry([]Definition{taskOnly, first, second})

	_, ok := r.matchInteractiveSession("x -p", "")
	assert.False(t, ok, "headless by the first matching program's rule")
	d, ok := r.matchInteractiveSession("x", "")
	require.True(t, ok)
	assert.Equal(t, ID("a"), d.ID)
	_, ok = r.matchInteractiveSession("c", "")
	assert.False(t, ok, "an agent that declares no workdir has no pane session")
}

// What All and Lookup return shares nothing with the registry, rules
// included.
func TestDefinitionsAreDeepCopies(t *testing.T) {
	for _, d := range []Definition{All()[0], must(Lookup(Claude))} {
		d.Detection.Board.Patterns[0] = "mutated"
		if len(d.Detection.Board.ExcludeTokens) > 0 {
			d.Detection.Board.ExcludeTokens[0] = "mutated"
		}
		d.Detection.Task.Process = func(string, string, ...[]string) bool { return false }
		d.Detection.Board = nil
	}
	d, ok := MatchBoardProcess("claude -p")
	assert.False(t, ok, "%+v", d)
	d, ok = MatchBoardProcess("claude")
	require.True(t, ok)
	assert.Equal(t, Claude, d.ID)
	_, ok = MatchInteractiveSession("claude")
	assert.True(t, ok)
	claude := must(Lookup(Claude))
	assert.True(t, claude.Detection.Task.Process("claude", ""))
}

func must(d Definition, ok bool) Definition {
	if !ok {
		panic("not registered")
	}
	return d
}

type stubSummarySource struct{}

func (stubSummarySource) ValidSummarySessionID(string) bool { return false }
func (stubSummarySource) LogScript(string, ports.LogVersion) (string, error) {
	return "", nil
}
func (stubSummarySource) Excerpt([]byte, string) (string, bool, error) { return "", false, nil }
func (stubSummarySource) SourceVersion() string                        { return "" }

type stubWorkdirResolver struct{}

func (stubWorkdirResolver) Locate(ports.WorkdirHost, int) (ports.WorkdirSession, bool, error) {
	return ports.WorkdirSession{}, false, nil
}
func (stubWorkdirResolver) Workdirs(ports.WorkdirHost, ports.WorkdirSession) ([]string, error) {
	return nil, nil
}

// The summary capability is a pair: a registration carrying one half without
// the other is a wiring mistake, stopped at startup rather than mishandled.
func TestRegistrationEntryPanicsOnHalfSummaryCapability(t *testing.T) {
	registration := ports.AgentRegistration{ID: "half", SummarySource: stubSummarySource{}}
	assert.Panics(t, func() { registrationEntry(registration) })
}

// The workdir declaration and resolver are two sides of the same capability:
// one without the other would either promise a pane capability nothing can
// serve or hide a resolver the registry never declares.
func TestRegistrationEntryPanicsOnMismatchedWorkdirCapability(t *testing.T) {
	assert.Panics(t, func() {
		registrationEntry(ports.AgentRegistration{ID: "declared", Workdir: true})
	})
	assert.Panics(t, func() {
		registrationEntry(ports.AgentRegistration{ID: "implemented", WorkdirResolver: stubWorkdirResolver{}})
	})

	entry := registrationEntry(ports.AgentRegistration{
		ID: "paired", Workdir: true, WorkdirResolver: stubWorkdirResolver{},
	})
	assert.Contains(t, entry.definition.Capabilities, Workdir)
	assert.NotNil(t, entry.driver)
}

// A registration may declare neither process rule nor driver port — a
// name-only entry. Its detection rules stay nil, it gains no capability, and
// the task core receives no driver for it.
func TestRegistrationEntryWithoutRulesOrPorts(t *testing.T) {
	entry := registrationEntry(ports.AgentRegistration{ID: "bare", DisplayName: "Bare"})
	assert.Empty(t, entry.definition.Capabilities)
	assert.Nil(t, entry.definition.Detection.Board)
	assert.Nil(t, entry.definition.Detection.Task)
	assert.Nil(t, entry.driver)
}

// definitionIDs are the IDs of defs, in order: a Definition holds functions,
// which no two values compare equal on.
func definitionIDs(defs []Definition) []ID {
	ids := make([]ID, 0, len(defs))
	for _, d := range defs {
		ids = append(ids, d.ID)
	}
	return ids
}
