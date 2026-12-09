import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { z } from 'zod'
import * as schemas from './index'

// Gate G3(c) in docs/engineering/quality-gates.md — Zod schema round-trips — and issue
// #191's item (c).
//
// index.test.ts, alongside this file, has 103 cases and not one of them sees
// JSON that Go produced: every input is a hand-written TypeScript object. So
// a field renamed on a Go struct, with the Zod schema left alone, keeps BOTH
// suites green and surfaces only when the dashboard fails to parse a live
// response in someone's browser. That is what "no round-trip" actually cost.
//
// Every fixture read here was captured from the router server.New() builds,
// by internal/server/contract_fixture_test.go, which rewrites them on every
// Go test run. The Go suite runs first — `make test`, `make check` and
// ci.yml all order it that way — so a Go-side rename reaches the fixture
// before vitest reads it and *this* file is what goes red.
//
// See ../../../testdata/api-contract/README.md for the capture rules and the
// short list of values normalized out of them.

// Resolved from the vitest root (frontend/) rather than from import.meta.url:
// under the jsdom environment these tests run in, import.meta.url is an http:
// URL, not a file: one.
const fixtureDir = resolve(process.cwd(), '..', 'testdata', 'api-contract')

if (!existsSync(fixtureDir)) {
  throw new Error(
    `no API contract fixtures at ${fixtureDir}. They are written by ` +
      '`make test-go` (internal/server/contract_fixture_test.go); see ' +
      'testdata/api-contract/README.md.'
  )
}

function readFixture(name: string): unknown {
  return JSON.parse(readFileSync(resolve(fixtureDir, `${name}.json`), 'utf8'))
}

interface RoundTrip {
  /** Fixture file name, without .json. */
  fixture: string
  /** The exported schema that owns this response, by name. */
  schemaName: keyof typeof schemas
  /** What to parse the fixture with — the schema itself, or an array of it. */
  schema: z.ZodTypeAny
}

// Every schema the frontend parses a *server response* with, paired with the
// captured response it must accept.
const roundTrips: RoundTrip[] = [
  {
    fixture: 'workspaces',
    schemaName: 'WorkspacesResponseSchema',
    schema: schemas.WorkspacesResponseSchema,
  },
  { fixture: 'display', schemaName: 'DisplayConfigSchema', schema: schemas.DisplayConfigSchema },
  {
    fixture: 'detect-shell',
    schemaName: 'DetectShellResponseSchema',
    schema: schemas.DetectShellResponseSchema,
  },
  {
    fixture: 'ssh-connections',
    schemaName: 'SSHConnectionsResponseSchema',
    schema: schemas.SSHConnectionsResponseSchema,
  },
  {
    fixture: 'config-ssh-connections',
    schemaName: 'SSHConnectionEntriesResponseSchema',
    schema: schemas.SSHConnectionEntriesResponseSchema,
  },
  {
    fixture: 'ssh-config-hosts',
    schemaName: 'SSHConfigHostsResponseSchema',
    schema: schemas.SSHConfigHostsResponseSchema,
  },
  {
    fixture: 'directories',
    schemaName: 'DirectoryBrowserResponseSchema',
    schema: schemas.DirectoryBrowserResponseSchema,
  },
  { fixture: 'sessions', schemaName: 'SessionInfoListSchema', schema: schemas.SessionInfoListSchema },
  { fixture: 'git-info', schemaName: 'GitInfoSchema', schema: schemas.GitInfoSchema },
  { fixture: 'auth-exchange', schemaName: 'AuthExchangeResponseSchema', schema: schemas.AuthExchangeResponseSchema },
  {
    fixture: 'session',
    schemaName: 'SessionResponseSchema',
    schema: schemas.SessionResponseSchema,
  },
  { fixture: 'open-url', schemaName: 'OpenUrlResponseSchema', schema: schemas.OpenUrlResponseSchema },
  { fixture: 'preview', schemaName: 'PreviewResponseSchema', schema: schemas.PreviewResponseSchema },
  { fixture: 'preview-choose', schemaName: 'PreviewResponseSchema', schema: schemas.PreviewResponseSchema },
  { fixture: 'preview-url', schemaName: 'PreviewResponseSchema', schema: schemas.PreviewResponseSchema },
  {
    fixture: 'board-status',
    schemaName: 'BoardStatusResponseSchema',
    schema: schemas.BoardStatusResponseSchema,
  },
  {
    fixture: 'board-messages',
    schemaName: 'BoardMessagesResponseSchema',
    schema: schemas.BoardMessagesResponseSchema,
  },
  {
    fixture: 'board-command-history',
    schemaName: 'BoardCommandHistoryResponseSchema',
    schema: schemas.BoardCommandHistoryResponseSchema,
  },
  { fixture: 'tasks', schemaName: 'TasksResponseSchema', schema: schemas.TasksResponseSchema },
  // Written by the Go suite's panemux_fixture_agent run (issue #377).
  { fixture: 'tasks-fixture-agent', schemaName: 'TasksResponseSchema', schema: schemas.TasksResponseSchema },
  { fixture: 'task-record', schemaName: 'TaskRecordSchema', schema: schemas.TaskRecordSchema },
  { fixture: 'task-launch', schemaName: 'TaskLaunchResponseSchema', schema: schemas.TaskLaunchResponseSchema },
  { fixture: 'task-launch-codex', schemaName: 'TaskLaunchResponseSchema', schema: schemas.TaskLaunchResponseSchema },
  { fixture: 'task-resume', schemaName: 'TaskLaunchedSchema', schema: schemas.TaskLaunchedSchema },
  { fixture: 'task-attach', schemaName: 'TaskAttachSchema', schema: schemas.TaskAttachSchema },
  { fixture: 'host-session-name', schemaName: 'HostSessionNameSchema', schema: schemas.HostSessionNameSchema },
  { fixture: 'host-terminal', schemaName: 'HostTerminalSchema', schema: schemas.HostTerminalSchema },
  { fixture: 'host-agmsg-auto-update', schemaName: 'CodexHookAutoSchema', schema: schemas.CodexHookAutoSchema },
  { fixture: 'host-agmsg', schemaName: 'AgmsgToolSchema', schema: schemas.AgmsgToolSchema },
  { fixture: 'task-codex-hook', schemaName: 'CodexHookSchema', schema: schemas.CodexHookSchema },
  {
    fixture: 'task-codex-hook-auto-update',
    schemaName: 'CodexHookAutoSchema',
    schema: schemas.CodexHookAutoSchema,
  },
  { fixture: 'task-summary', schemaName: 'TaskSummarySchema', schema: schemas.TaskSummarySchema },
  // The two WebSocket fixtures hold one frame per element, in the order the
  // server sent them, so the schema that owns a single frame is wrapped here
  // rather than restated.
  {
    fixture: 'ws-control-frames',
    schemaName: 'WSControlMessageSchema',
    schema: z.array(schemas.WSControlMessageSchema),
  },
  {
    fixture: 'ws-board-command-frames',
    schemaName: 'BoardCommandFrameSchema',
    schema: z.array(schemas.BoardCommandFrameSchema),
  },
  {
    fixture: 'ws-task-events-frames',
    schemaName: 'TaskEventFrameSchema',
    schema: z.array(schemas.TaskEventFrameSchema),
  },
]

// Every other exported schema, with the reason it has no fixture of its own.
// The list is what makes the exhaustiveness check below readable rather than
// merely red: a schema added without a fixture has to be classified here, in
// the diff, and "component of X" is a claim a reviewer can check.
const fixtureless: Record<string, string> = {
  // Broadcast is side-effectful; its live response is checked by the isolated
  // relay/script E2E, while form tests cover 422/502 and malformed responses.
  BoardBroadcastResponseSchema: 'authenticated broadcast response checked by e2e/agent-board-agmsg.spec.ts',
  BoardBroadcastFailureSchema: 'broadcast error variants checked by components/BoardMessageForm.test.tsx',
  // Request bodies. panemux never receives these from the server, so there is
  // no server output to round-trip them against; index.test.ts covers them.
  CreateSessionRequestSchema: 'request body sent to POST /api/sessions',
  WorkspaceTabPositionRequestSchema: 'request body sent to PUT /api/workspaces/tab-position',
  WorkspaceVerticalBarWidthRequestSchema: 'request body sent to PUT /api/workspaces/vertical-bar-width',
  SSHConnectionRequestSchema: 'request body sent to POST and PUT /api/config/ssh-connections',
  WorkspaceVerticalBarWidthSchema: 'the bare number inside WorkspaceVerticalBarWidthRequestSchema',

  // Components. Each is reached, and therefore validated, through a response
  // schema above — naming a fixture for it as well would assert nothing new.
  BoardModeSchema: 'component of global YAML board configuration',
  AgentBoardConfigSchema: 'global YAML settings; no REST config response exposes this object',
  BoardParticipationSchema: 'component of BoardStatusResponseSchema',
  PaneConfigSchema: 'component of LayoutNodeSchema, via workspaces',
  LayoutChildSchema: 'component of LayoutNodeSchema, via workspaces',
  LayoutNodeSchema: 'component of WorkspaceSchema, via workspaces',
  WorkspaceSchema: 'component of WorkspacesResponseSchema',
  TabPositionSchema: 'component of WorkspacesResponseSchema',
  SessionInfoSchema: 'component of SessionInfoListSchema',
  SessionStateSchema: 'component of WSControlMessageSchema',
  WorktreeInfoSchema: 'component of GitInfoSchema',
  SSHConnectionEntrySchema: 'component of SSHConnectionEntriesResponseSchema',
  SSHConfigHostSchema: 'component of SSHConfigHostsResponseSchema',
  DirectoryEntrySchema: 'component of DirectoryBrowserResponseSchema',
  BoardIdentitySchema: 'component of BoardStatusResponseSchema',
  BoardStatusEntrySchema: 'component of BoardStatusResponseSchema',
  BoardMessageSchema: 'component of BoardMessagesResponseSchema',
  BoardCommandHistoryEntrySchema: 'component of BoardCommandHistoryResponseSchema',
  TaskDashboardPrefsSchema: 'browser-only localStorage preferences, tested in utils/taskDashboardPrefs.test.ts',
  TaskGroupModeSchema: 'component of browser-only TaskDashboardPrefsSchema',
  TaskSortSchema: 'component of browser-only TaskDashboardPrefsSchema',
  TaskStateSchema: 'component of TaskSchema, via tasks',
  TaskLocationSchema: 'component of TaskSchema, via tasks',
  TaskGitSchema: 'component of TaskSchema, via tasks',
  TaskIssueLinkSchema: 'component of TaskGitSchema, via tasks',
  TaskAutolinkSchema: 'component of TaskGitSchema, via tasks',
  TaskSchema: 'component of TasksResponseSchema',
  TaskHostSchema: 'component of TasksResponseSchema',
  AvailabilityStatusSchema: 'component of AgentAvailabilitySchema and TaskActionSchema, via tasks',
  AgentAvailabilitySchema: 'component of TaskHostSchema, via tasks',
  AgentInfoSchema: 'component of TasksResponseSchema',
  TaskActionSchema: 'component of TaskActionsSchema, via tasks',
  TaskActionsSchema: 'component of TaskSchema, via tasks',
  TaskUnreadableStateFileSchema: 'component of TaskHostSchema, via tasks',
  TaskEventStateSchema: 'component of TaskEventFrameSchema, via ws-task-events-frames',
  TaskEventTaskSchema: 'component of TaskEventFrameSchema, via ws-task-events-frames',
  TaskEventHostSchema: 'component of TaskEventFrameSchema, via ws-task-events-frames',
  EventTopicSchema: 'component of TaskEventFrameSchema, via ws-task-events-frames',
}

function exportedSchemaNames(): string[] {
  return Object.keys(schemas)
    .filter((name) => name.endsWith('Schema'))
    .sort()
}

describe('API contract fixtures', () => {
  it.each(roundTrips)('$schemaName accepts the captured $fixture response', ({ fixture, schema }) => {
    const captured = readFixture(fixture)

    const result = schema.safeParse(captured)
    expect(
      result.success ? null : JSON.stringify(result.error.issues, null, 2)
    ).toBeNull()
  })

  // Parsing is only half the contract. Zod *strips* keys a schema does not
  // declare, so a field renamed on a Go struct — the exact failure #191
  // describes — sails through safeParse whenever the old name was optional:
  // the old key is simply absent and the new one is silently dropped.
  // Requiring the parsed value to equal the captured one byte for byte is
  // what closes that: anything Zod dropped shows up as a difference.
  it.each(roundTrips)('$schemaName drops nothing from the captured $fixture response', ({ fixture, schema }) => {
    const captured = readFixture(fixture)

    expect(schema.parse(captured)).toEqual(captured)
  })

  // A schema the frontend parses a response with, and that nothing here
  // captures, is a contract nobody is checking. Adding one forces a choice:
  // give it a fixture, or say in `fixtureless` why it does not need one.
  it('keeps exported schemas and their round-trip or fixtureless classification in sync', () => {
    const roundTripped = roundTrips.map((r) => r.schemaName as string)
    const unclassified = exportedSchemaNames().filter(
      (name) => !roundTripped.includes(name) && !(name in fixtureless)
    )

    expect(unclassified).toEqual([])
    // Check both directions together: explanations must not outlive schemas.
    const exported = exportedSchemaNames()
    const stale = Object.keys(fixtureless).filter((name) => !exported.includes(name))

    expect(stale).toEqual([])
  })

  // Every captured file must be claimed by a round-trip above. Without this,
  // renaming a capture on the Go side leaves the old file behind and this
  // suite keeps happily validating a contract that no longer exists.
  // efficacy:exempt bookkeeping — it pairs fixture files with round-trip entries, and the
  // tasks fixture it now expects is written by the Go suite, not by the reverted implementation.
  it('reads every fixture the Go side captured', () => {
    const onDisk = readdirSync(fixtureDir)
      .filter((name) => name.endsWith('.json'))
      .map((name) => name.replace(/\.json$/, ''))
      .sort()

    expect(onDisk).toEqual(roundTrips.map((r) => r.fixture).sort())
  })
})

// ── A third agent, added through registration alone (issue #377) ─────────
//
// The fixture agent exists only in the Go suite's panemux_fixture_agent run,
// which captures tasks-fixture-agent. The same schema reads it as it reads
// Claude Code's and codex's: what the dashboard offers comes from the
// agent's declarations and each task's actions, not from its name.
describe('the fixture agent in the tasks response', () => {
  const tasks = schemas.TasksResponseSchema.parse(readFixture('tasks-fixture-agent'))
  const fixtureAgent = 'panemux-fixture-agent'

  it('lists the agent with what it declares', () => {
    const info = tasks.agents?.find((a) => a.id === fixtureAgent)
    expect(info?.display_name).toBe('Fixture Agent')
    expect(info?.capabilities).toEqual(['detect', 'collect', 'launch', 'summary'])
  })

  it('reports its availability on the host it was probed on', () => {
    const local = tasks.hosts.find((h) => h.name === '')
    const own = local?.availability?.filter((a) => a.agent === fixtureAgent)
    expect(own?.map((a) => [a.capability, a.status])).toEqual([
      ['collect', 'available'],
      ['launch', 'available'],
    ])
  })

  it('offers a summary and no resume for its task, and its summary is ready', () => {
    const own = tasks.tasks.filter((t) => t.agent === fixtureAgent)
    expect(own.length).toBeGreaterThan(0)
    for (const task of own) {
      expect(task.actions?.resume).toBeUndefined()
      expect(task.actions?.summary?.status).toBe('available')
    }
    expect(own.some((t) => t.summary?.state === 'ready')).toBe(true)
  })
})

// ── Optional fields the captures never populate ───────────────────────────
//
// Accepting a capture proves nothing about a field the capture does not
// contain. `OpenUrlResponseSchema.port` is the case that made this necessary:
// every capture of POST /api/sessions/{id}/open-url goes through a *local*
// pane, which always answers `forwarded:false` with no `port`, so renaming
// that field on the Go side changed nothing anywhere and both suites stayed
// green.
//
// This is derived rather than declared. The Go side used to carry a prose note
// per fixture plus a hand-written list of the fixtures carrying one, which
// compared a set against itself: it could catch a declared gap going
// undeclared and nothing else. Optionality is stated in the schemas, so the
// walk below reads it from there.
//
// The rule: for every object the captured data contains, every optional key of
// the schema at that position which is absent from the data is an unexercised
// optional. Walking data-and-schema together rather than enumerating the
// schema alone is what makes it terminate — LayoutChildSchema is z.lazy and
// self-referential, and z.lazy hands back a fresh object on every call, so
// there is no schema identity to break a cycle on. The cost is that an
// optional nested under an absent optional is not reported (GitInfoSchema's
// `worktrees[].branch` is invisible while `worktrees` itself is absent); the
// parent is reported, which is the actionable half.

interface Coverage {
  /** Every optional field path the captures reach at all. */
  seen: Set<string>
  /** Those the captures populate at least once. */
  populated: Set<string>
}

/** Unwraps the modifier and indirection wrappers to the schema underneath. */
function unwrap(schema: z.ZodTypeAny, value: unknown): z.ZodTypeAny {
  if (
    schema instanceof z.ZodOptional ||
    schema instanceof z.ZodNullable ||
    schema instanceof z.ZodDefault ||
    schema instanceof z.ZodLazy
  ) {
    return unwrap(schema.unwrap() as z.ZodTypeAny, value)
  }
  if (schema instanceof z.ZodUnion || schema instanceof z.ZodDiscriminatedUnion) {
    // Pick the member this value actually is; a union whose members disagree
    // about optionality would otherwise be unanswerable.
    const options = schema.options as readonly z.ZodTypeAny[]
    const matched = options.find((option) => option.safeParse(value).success)
    return matched ? unwrap(matched, value) : schema
  }
  return schema
}

// Appends a segment, collapsing a path that has just repeated itself.
//
// Without this the walk cannot terminate usefully on a recursive schema.
// LayoutChildSchema contains an array of itself, so a two-level split produces
// `…children[]` and `…children[].children[]` as *different* paths — and the
// deepest level never populates `direction` or `children`, because something
// has to be the leaf. Adding a level to satisfy it just creates a deeper level
// with the same gap, forever.
//
// So a suffix that equals the block immediately before it is dropped:
// `.children [] .children []` becomes `.children []`, and every depth of the
// layout tree is measured as the one schema it actually is.
function push(path: string[], segment: string): string[] {
  const next = [...path, segment]
  for (let size = 1; size * 2 <= next.length; size++) {
    const tail = next.slice(next.length - size)
    const before = next.slice(next.length - size * 2, next.length - size)
    if (tail.every((seg, i) => seg === before[i])) return next.slice(0, next.length - size)
  }
  return next
}

function collect(schema: z.ZodTypeAny, value: unknown, path: string[], out: Coverage): void {
  const resolved = unwrap(schema, value)

  if (resolved instanceof z.ZodArray && Array.isArray(value)) {
    for (const item of value) collect(resolved.element as z.ZodTypeAny, item, push(path, '[]'), out)
    return
  }
  if (resolved instanceof z.ZodRecord && value !== null && typeof value === 'object') {
    for (const item of Object.values(value)) {
      collect(resolved.valueType as z.ZodTypeAny, item, push(path, '{}'), out)
    }
    return
  }
  if (!(resolved instanceof z.ZodObject) || value === null || typeof value !== 'object') return

  const shape = resolved.shape as Record<string, z.ZodTypeAny>
  const data = value as Record<string, unknown>
  for (const [key, child] of Object.entries(shape)) {
    const childPath = push(path, `.${key}`)
    const joined = childPath.join('')
    if (child.isOptional()) out.seen.add(joined)
    if (!(key in data)) continue
    out.populated.add(joined)
    collect(child, data[key], childPath, out)
  }
}

// Populated *anywhere* in the corpus counts. Array indices collapse to `[]`
// and record keys to `{}`, so one ssh pane carrying `connection` covers the
// key for every sibling that omits it — the question the gate asks is whether
// a renamed Go tag would leave the key missing everywhere, not whether every
// element happens to carry it.
// tasks-fixture-agent is a second capture of the tasks response, made to show
// a third agent (issue #377); the tasks capture is the one that pins its
// optional fields, so this one is left out of their coverage.
const coverageExemptFixtures = new Set(['tasks-fixture-agent'])

function unexercisedOptionalPaths(): string[] {
  const out: Coverage = { seen: new Set(), populated: new Set() }
  for (const { fixture, schema } of roundTrips) {
    if (coverageExemptFixtures.has(fixture)) continue
    collect(schema, readFixture(fixture), [fixture], out)
  }
  return [...out.seen].filter((path) => !out.populated.has(path)).sort()
}

//efficacy:exempt unchanged agmsg round-trip; the adjacent optional-field ledger changes for session Git metadata
it('round-trips the agmsg host-tool response without losing fields', () => {
  const captured = readFixture('host-agmsg')
  expect(schemas.AgmsgToolSchema.parse(captured)).toEqual(captured)
})

// Every optional field no capture populates, with the reason it is not
// captured. A new entry has to be justified here, in the diff — and an entry
// that starts being exercised has to be deleted, so the list cannot rot into a
// set of excuses for coverage that already exists.
const unexercisedOptionals: Record<string, string> = {
  // Only reachable for a pane whose live cwd is a real repository: that needs
  // session.CWDGetter (procfs on Linux, lsof on macOS) and a `gh pr view`
  // lookup, neither of which make check may depend on.
  'sessions[].git_info.branch': 'needs a pane with a live Git repository',
  'sessions[].git_info.repo': 'needs a pane with a live Git repository',
  'sessions[].git_info.repo_url': 'needs a pane with a live Git repository',
  'sessions[].git_info.pr_number': 'needs a live PR lookup',
  'sessions[].git_info.pr_url': 'needs a live PR lookup',
  'sessions[].git_info.worktrees': 'needs a pane with a live Git repository',
  'git-info.branch': 'needs a pane whose live cwd is a real git repository',
  'git-info.repo': 'needs a pane whose live cwd is a real git repository',
  'git-info.repo_url': 'needs a pane whose live cwd is a real git repository',
  'git-info.pr_number': 'needs a `gh pr view` lookup against a real PR',
  'git-info.pr_url': 'needs a `gh pr view` lookup against a real PR',
  'git-info.worktrees': 'needs a pane whose live cwd is a real git repository',

  // forwarded:true with a port needs an *ssh* pane, so panemux has somewhere
  // to forward to — a second host make check cannot assume. A local pane's
  // callback already resolves on this host, so the answer is always
  // forwarded:false with a reason and no port.
  'open-url.port': 'a forward is only opened for an ssh pane, which needs a second host',

  // The capture's only repository is on a fake remote whose branch is left
  // empty on purpose: a branch makes the handler run `gh pr view` on the
  // capturing machine, and the capture must not reach the network. So neither
  // the branch nor a PR can appear.
  'tasks.tasks[].git.branch': 'a branch would make the capture run a real `gh pr view`',
  'tasks.tasks[].git.pr_number': 'needs a `gh pr view` lookup against a real PR',
  'tasks.tasks[].git.pr_url': 'needs a `gh pr view` lookup against a real PR',
  // Issues come from the same `gh pr view`; references from the branch name or
  // the PR title, both of which the capture leaves out for the reason above.
  'tasks.tasks[].git.issues': 'needs a `gh pr view` lookup against a real PR',
  'tasks.tasks[].git.autolinks': 'a reference needs a branch or PR title, which would make the capture run `gh pr view`',
  // Set only when the task record file cannot be read. The capture writes
  // records through the real route instead, so the same response can show
  // them on its tasks; an unreadable file would have left them all off.
  'tasks.records_error': 'needs an unreadable task record file, which would drop the captured records',
  // Set only when the task summary file cannot be read or written; the
  // capture's collector keeps its summaries in memory (issue #352).
  'tasks.summaries_error': 'needs a task summary file that cannot be read or written, and the capture saves none',
  // A summary is outdated only once its log changed after it was made, and
  // fails only when claude or the host does; each capture makes one summary
  // per task from a log that does not change, through a stand-in that answers.
  'tasks.tasks[].summary.outdated': 'needs a log that changes after its summary was made',
  'tasks.tasks[].summary.error': 'needs a summary that fails, which would leave the ready one out of the capture',
  'task-summary.outdated': 'needs a log that changes after its summary was made',
  'task-summary.error': 'needs a summary that fails',
  'tasks.tasks[].summary.unexpected_model': 'needs a summary made by a model other than Haiku',
  'task-summary.unexpected_model': 'needs a summary made by a model other than Haiku',
  // The capture asks for the task whose summary has work remaining, which
  // is the shape that pins remaining; the tasks capture pins done_candidate.
  'task-summary.done_candidate': 'the captured summary has work remaining; tasks pins done_candidate',
  // Set only when the labels could not be recorded after the task started;
  // the capture records them, which is the path worth pinning.
  // Set only once panemux updated a host's hook by itself (issue #402); the
  // capture's hooks.json cannot be read, so there is nothing to update.
  'host-agmsg.auto_updated': 'the captured copy is newer than the pin; automatic success is covered by HostTools.agmsg.test.tsx and hosttools tests',
  'host-agmsg.auto_error': 'the captured copy is newer than the pin; retained automatic failures are covered by HostTools.agmsg.test.tsx and hosttools tests',
  'host-agmsg.error': 'the captured installation has a comparable version and is reachable',
  'task-codex-hook.auto_updated': 'needs a hook updated by itself, and the captured hooks.json cannot be updated',
  'task-codex-hook.auto_error': 'needs an update by itself that fails, and the captured hooks.json cannot be updated',
  'task-codex-hook.auto_settings_error': 'needs a codex hook settings file that cannot be read, and the capture has none',
  'task-launch.records_error': 'needs an unreadable task record file, and the capture records the labels instead',
  // A claude launch records its labels at once; the codex capture pins the
  // held ones (issue #264).
  'task-launch.pending_labels': 'only a codex launch holds its labels; task-launch-codex pins them',
  // A new codex task has no session yet, so no id; and its labels are held,
  // not recorded. task-launch pins those fields.
  'task-launch-codex.id': 'a new codex task has no id until codex has chosen its session ID',
  'task-launch-codex.session_id': 'a new codex task has no session ID until codex has chosen one',
  'task-launch-codex.labels': "a codex task's labels are held (pending_labels), not recorded, at launch",
  'task-launch-codex.records_error': 'nothing is recorded at a codex launch, so nothing can fail to be',
}

describe('optional field coverage', () => {
  it('names every optional field the captures leave unpopulated', () => {
    expect(unexercisedOptionalPaths()).toEqual(Object.keys(unexercisedOptionals).sort())
  })

  // The walker is the only thing standing behind the list above, so it is
  // checked against a schema whose answer is known rather than trusted.
  it('sees through arrays, records, lazy recursion and unions', () => {
    const inner = z.object({ required: z.string(), missing: z.string().optional() })
    const schema = z.object({
      list: z.array(inner),
      map: z.record(z.string(), inner),
      lazy: z.lazy(() => inner),
      union: z.discriminatedUnion('type', [
        z.object({ type: z.literal('a'), onlyOnA: z.string().optional() }),
        z.object({ type: z.literal('b'), onlyOnB: z.string().optional() }),
      ]),
    })
    const data = {
      list: [{ required: 'x' }],
      map: { k: { required: 'x' } },
      lazy: { required: 'x' },
      union: { type: 'a' },
    }

    const out: Coverage = { seen: new Set(), populated: new Set() }
    collect(schema, data, ['root'], out)

    // onlyOnB is absent because the value is the 'a' member, not because the
    // capture failed to populate it — picking the matching member is what
    // keeps a union from reporting every other member's fields as gaps.
    expect([...out.seen].filter((path) => !out.populated.has(path)).sort()).toEqual([
      'root.lazy.missing',
      'root.list[].missing',
      'root.map{}.missing',
      'root.union.onlyOnA',
    ])
  })

  // The rule the layout tree depends on, checked on its own: a self-recursive
  // schema must be measured as one schema however deep the data nests it.
  // Without the collapse, `kids[].kids[].label` is a separate path from
  // `kids[].label` and the deepest level can never populate `kids` — so the
  // gap list would grow by one entry for every level a fixture happens to
  // have, none of them actionable.
  it('measures a self-recursive schema at one depth', () => {
    interface Node {
      label?: string
      kids?: Node[]
    }
    const NodeSchema: z.ZodType<Node> = z.lazy(() =>
      z.object({ label: z.string().optional(), kids: z.array(NodeSchema).optional() })
    )
    // Three levels deep, and deliberately sparse at each: the middle node has
    // no label, the leaf has no kids.
    const data = { label: 'root', kids: [{ kids: [{ label: 'leaf' }] }] }

    const out: Coverage = { seen: new Set(), populated: new Set() }
    collect(NodeSchema, data, ['tree'], out)

    // Four paths, not six: the third level collapses onto the second. The root
    // stays distinct from the nested ones because it genuinely is a different
    // position — the same split the real tree has between LayoutNodeSchema and
    // LayoutChildSchema — but no depth beyond it adds anything, which is the
    // property the layout fixture depends on.
    expect([...out.seen].sort()).toEqual(['tree.kids', 'tree.kids[].kids', 'tree.kids[].label', 'tree.label'])
    // All four are populated somewhere: `label` on the root and the leaf,
    // `kids` on the root and the middle node. Sparseness at one level is not a
    // gap when a sibling occurrence covers it.
    expect([...out.seen].filter((path) => !out.populated.has(path))).toEqual([])
  })
})

// ── Discriminated union variants ──────────────────────────────────────────
//
// "The schema accepts the capture" says nothing about the variants the capture
// never contained. The first version of these cases compared the fixture's own
// variants to a hardcoded array, which cannot see the failure they were
// written for: adding a member no Go code emits leaves the fixture untouched,
// so both cases still passed. The declared set has to come from the schema.

/** The `type` literal of every member of a discriminated union. */
function declaredVariants(schema: z.ZodTypeAny): string[] {
  if (!(schema instanceof z.ZodUnion || schema instanceof z.ZodDiscriminatedUnion)) return []
  return (schema.options as readonly z.ZodTypeAny[])
    .flatMap((option) => {
      if (!(option instanceof z.ZodObject)) return []
      const typeField = (option.shape as Record<string, z.ZodTypeAny>).type
      return typeField instanceof z.ZodLiteral ? [...typeField.values].map(String) : []
    })
    .sort()
}

describe('discriminated union coverage', () => {
  function variantsIn(fixture: string): string[] {
    return [...new Set((readFixture(fixture) as { type: string }[]).map((frame) => frame.type))].sort()
  }

  // 'resize' travels browser -> server, so the server never emits it, and
  // 'error' has no producer in internal/ws at all: ControlMessage carries a
  // Message field, but nothing constructs a frame with one. Both stay in the
  // schema rather than being deleted — useWebSocket parses whatever arrives,
  // and a client that stops accepting a shape the server may later send is its
  // own bug — so they are classified here instead.
  it('classifies every WSControlMessage variant as emitted or accounted for', () => {
    const emitted = variantsIn('ws-control-frames')

    expect(emitted).toEqual(['pause', 'replay', 'resume', 'status'])
    expect(declaredVariants(schemas.WSControlMessageSchema)).toEqual([...emitted, 'error', 'resize'].sort())
  })

  it('emits every BoardCommandFrame variant the schema declares', () => {
    const emitted = variantsIn('ws-board-command-frames')

    expect(emitted).toEqual(['busy', 'done', 'error', 'line'])
    expect(declaredVariants(schemas.BoardCommandFrameSchema).filter((v) => !emitted.includes(v))).toEqual([])
  })

  // The populated fixture must exercise every identity source, not merely an empty map.
  it('captures task priority, supplemental reports, and equal names on different hosts', () => {
    const captured = readFixture('board-status')
    const parsed = schemas.BoardStatusResponseSchema.parse(captured)
    expect(parsed).toEqual(captured)
    const entries = Object.values(parsed.identities)
    expect(new Set(entries.map((e) => e.source))).toEqual(new Set(['task', 'self_report', 'unreported']))
    expect(parsed.identities['worker@local'].host).toBe('local')
    expect(parsed.identities['worker@ssh:build'].host).toBe('ssh:build')
    const task = parsed.identities['pane-editor@local']
    expect(task.state).toBe('wait')
    expect(task.waiting_for).toBe('input needed')
    expect(task.self_report?.state).toBe('working')
    expect(task.pane_id).toBe('pane-editor')
  })
})
