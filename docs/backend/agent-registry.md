---
type: Specification
title: "Agent Registry"
description: "Registered coding agents, identities, session keys, capabilities, adapters, and agent integration steps."
---

# Agent Registry

`internal/agent` is the single place panemux names coding agents. Every recognized agent is a
`Definition` carrying its stable ID, display name, aliases, process detection rules, and declared
capabilities. The definitions are derived from `ports.AgentRegistration` values: each driver
package declares its own registration, the composition package `internal/adapters/drivers` lists
them explicitly in matching order, and the registry consumes the list without importing or
enumerating the vendor packages itself. Design rationale lives in
[Agent Registry decisions](../decisions/agent-registry.md) and the stage-4 sections of
[ideal architecture decisions](../decisions/ideal-architecture.md).

## Registered agents

| ID | Display name | Aliases | Capabilities |
|---|---|---|---|
| `agy` | Antigravity CLI | — | detect, collect, launch, resume, workdir, summary, board |
| `claude` | Claude Code | `claude-code` | detect, collect, launch, resume, workdir, summary, board |
| `codex` | Codex | — | detect, collect, launch, resume, workdir, summary, board |
| `cursor` | Cursor | — | detect, board |
| `devin` | Devin CLI | — | detect, collect, launch, resume, workdir, summary, board |
| `gemini` | Gemini CLI | — | detect, board |
| `grok-build` | Grok Build | — | detect, board |
| `opencode` | opencode | — | detect, board |

Registration order is matching order: the first Board rule matching a process names its type. The
four agents declaring only detect and board belong to Agent Board alone and are not listed on the
task dashboard.

## Identity and session keys

- **ID (`agent.ID`)**: carried by records, task IDs, and APIs. Lowercase, starts with a letter,
  words joined by single hyphens; stored IDs never change. `ID.Valid` validates shape only (a stored
  record may name an agent this build does not register).
- **Aliases**: alternate names for the same agent (such as `claude-code` for npm installations).
  `agent.Resolve` maps an ID or alias to its canonical ID. IDs and aliases share the same shape rule
  and are globally unique across both sets.
- External messaging type names are registration data: a Board rule carries the agent's
  [agmsg type](agent-board/agmsg.md#agent-type-mapping), and the agmsg adapter validates that
  every `board` declaration has a unique, well-formed type.
- **Session keys (`agent.SessionKey{Host, Agent, SessionID}`)**: identify one agent session (`Host`
  is `""` for the panemux host or an `ssh_connections` key). Session IDs are unique only within an
  `(Host, Agent)` pair. A session whose ID is not yet decided has no key and never matches a keyed
  session. Location is not identity: a pane may show none (outside panemux), a PID is not a key
  (shared daemons such as Codex's app-server host multiple sessions, and PIDs are reused across
  restarts), and a tmux session can outlive the agent inside it.

## Capabilities

A capability declares what panemux supports for an agent, not whether it is currently usable on a
host. Per-host `collect`, `launch`, and `resume` status lives in
[agent availability](tasks/collection.md#agent-availability); [`GET /api/tasks`](../api/tasks.md#get-apitasks)
exposes registered `agents`, per-host `availability`, and per-task `actions`.

| Capability | Meaning | Rule checked by registry |
|---|---|---|
| `detect` | Processes are recognized | At least one detection rule |
| `collect` | Sessions and states appear on the task dashboard | Task rule |
| `launch` | Panemux can start a new session | — |
| `resume` | Panemux can reopen a stopped session | — |
| `workdir` | Working directories and conversation logs can be resolved | Task rule |
| `summary` | Sessions can be summarized | — |
| `usage` | Usage limits and spend can be read (declared by no agent yet, #345) | — |
| `board` | Can participate in Agent Board via the message port | Board rule |

A Task rule may be present before `collect` or `workdir` support arrives; declaring either of those
capabilities still requires one. Until then it has no task-dashboard or pane-session consumer.

The entry-side record-store composition derives its policy from `collect` declarations; stored
records for any other agent are preserved untouched ([Done and labels](tasks/lifecycle.md#done-and-labels)). A
running task carries `Task.Key`, PID, working directory, and (for Codex) its rollout so downstream
capabilities do not recollect.

### Formats and versions

The registry carries no per-release versions. Each detection rule records:

- `VerifiedWith`: last verified release/date. Board rules carry `interactive process rules checked
  2026-08`, except agy's Board and Task rules, which carry `interactive process rules checked
  2026-12`; Codex's Task rule carries `codex-cli 0.157.0`, Devin CLI's Task rule carries
  `devin 3000.17.20`, and Claude's Task rule is empty.
- `UnknownArgs`: every registered rule is `accept` (an unknown argument counts as an interactive
  session rather than silently hiding a new interactive mode).

Observed agent versions (`~/.claude/sessions` `version`, Codex `session_meta.cli_version`) are
recorded without comparison. For the agents that record turn state, unparseable files or unknown
status/turn events render as `unknown`, suppress notifications, and mark `collect` `degraded` /
`unknown_format` on that host ([Agent availability](tasks/collection.md#agent-availability)).
Devin CLI records neither a turn state nor a format version.

## Detection rules

Two rule sets exist: Board rules detect interactive agents for Agent Board participation, while Task
rules are the process predicates task collection and pane-header worktree resolution consume. Within
a rule set, agents are tried in registration order and the first matching program decides: a headless
invocation of that agent yields no agent even if a later rule could match.

| Rule | Consumer | Matching semantics |
|---|---|---|
| Board | Agent Board pane detection (`BoardAgents` in the shared host observation) | Program basename against patterns (trailing `*` matches any suffix). A registration with a driver-owned `Interactive` predicate uses that judgment after the program match; otherwise a legacy exclude token anywhere in argv rejects the process |
| Task | Task collection and pane workdirs (`ActiveWorkdirGetter` through the interactive-session matcher composed into `paneagents` for `workdir` agents) | Claude Code: exact lower-case path component `claude` or `claude-code` in the host-reported executable value (or `argv[0]` fallback), or in the first script argument a `node`/`bun`/`deno` executable runs, excluding `-p`/`--print`. Codex: exact lower-case executable basename `codex` whose first positional argument is not a non-interactive subcommand. Devin CLI: case-insensitive basename `devin` with no print/help/version flag (including clustered or attached short forms) or non-interactive subcommand (`list`, `cloud`, `ssh`, `acp`, `daemon`, `connect`, `worker`, and the rest verified in `devin 3000.17.20`) before `--`; Devin recognizes such a subcommand even after a path or where a separate option value would be, while everything after `--` is prompt text. Antigravity CLI: case-sensitive basename `agy` or `agy-*` with no print flag (`-p`, `--print`, `--prompt`, including their `=` forms) before `--`. Value-taking options (`--add-dir`, `--agent`, `--conversation`, `-r`, `--resume`, `--effort`, `--hub-port`, `-i`, `--prompt-interactive`, `--input-format`, `--json-schema`, `--log-file`, `--mode`, `--model`, `--output-format`, `--print-timeout`, `--project`, `--settings`) skip the next argument, and the first positional argument then found must not be a non-interactive subcommand (`acp`, `agent`, `agents`, `changelog`, `conversations`, `help`, `install`, `login`, `logout`, `mcp`, `mic-serve`, `models`, `plugin`, `plugins`, `remote-control`, `server`, `update`, `usage`). Once that first positional argument is accepted, later positional arguments belong to it rather than the root command. `--` ends option parsing rather than starting prompt text: when no positional argument preceded it, the first positional argument after it is still judged and a flag-shaped one fails closed. Unknown arguments still count as interactive |

For agy, the value-taking option table matches the root help verified in agy 1.6.2, and one-dash spellings of those long options canonicalize to the same entries.
Because unknown arguments are accepted, if an option missing from that table takes a separate value before the subcommand, a non-interactive invocation can be counted as interactive.

Board exclude tokens are `-p`/`--print` (Claude), `exec` (Codex), and `-p`, `--print`, `acp`,
`daemon`, `connect`, or `worker` (Devin). agy instead uses the same driver-owned interactive
predicate as its Task rule after the program match, because subcommand names can be option values
or prompt text; none are verified for cursor, gemini, grok-build, or opencode. Codex's
Task rule parses options matching Codex CLI: value-taking flags (`-m`, `-c`, `-p`/`--profile`, `-C`, …) skip their value (so `codex -m x exec`
is headless while `codex -p exec` is interactive), and `-i`/`--image` consumes arguments until the
next option (so `codex -i a.png review` is interactive). Because Claude matches path components,
`/opt/claude/bin/codex` matches Claude Code. Task collection supplies the host-reported executable
value and, on Linux, exact argv. Exact argv is parsed verbatim; otherwise arguments are used only
when the rendered command begins with the whole executable value, spaces included, with the legacy
first-field fallback kept only when no value was reported. A symlinked or otherwise mismatched
spelling leaves the arguments unknown rather than searching for the basename inside directories or
arguments. For Claude run by an interpreter, only argv[1] (or the first whitespace-rendered script
field without exact argv) is the script candidate; the whole command is never searched for a later
`cli.js` argument. Consequently an npm-installed Claude script below a directory containing spaces
is not detected on macOS, where task collection cannot recover exact argv. Pane workdir detection
has no separate executable or exact-argv source and uses the command-only fallback. Only registered
agents with Board rules are detected.

The exact lower-case Claude, Codex, and agy names are deliberate: the macOS desktop applications
have capitalized executable files such as `Claude.app/Contents/MacOS/Claude` and the standalone
`Codex.app/Contents/MacOS/Codex`. A desktop application process normally has no CLI argument that
would mark it non-interactive, so the legacy case-insensitive comparison would list it as an agent
session. Linux executable names are case-sensitive, making an upper-case CLI invocation marginal;
the accepted cost is that manually typing `CODEX` on a case-insensitive macOS installation is not
recognized. agy has no case-insensitive legacy to preserve, so uppercase lookalikes fail closed as
well.

## Capability adapters

Consumers implement declared capabilities and validate their registration maps at startup and in
contract tests—any declaration without an adapter, or adapter without a declaration, fails startup.
Every integrated driver's collection, launch, resume and summary implementations live in its own
package under `internal/adapters/drivers/` behind the `internal/ports` capability interfaces, and
its process-detection predicates live beside them. The task application receives
the ports through `agent.DriverRegistrations()`—registry order, fixtures included—and translates
them into its method contracts; it neither imports nor enumerates the vendor packages. Pane workdir resolution
receives the optional `ports.WorkdirResolver` through the same registrations;
`internal/adapters/paneagents` matches the pane process and dispatches it, while `internal/session`
implements only the vendor-neutral host-reading port and neutral observation snapshot.

- **Collection (`collectAdapters` in `internal/app/task_collect_adapters.go`)**: implements
  `ports.CollectionDriver`, declares `<agent ID>/<name>` collection script sections, converts rows
  into plain sessions and evidence for the application to assemble into tasks, and supplies fixed
  `stateNote` (`state_note`).
- **Launch and resume (`internal/app`'s launch composer)**: separate driver ports so an agent can
  launch without resuming. Launch drivers name new session/tmux IDs (or none when the agent picks
  its own, holding labels until exactly one session appears in that tmux session; see
  [Starting a task](tasks/lifecycle.md#starting-a-task)), supply fixed `notes.launch`, and emit a
  fixed shell fragment taking no request values and refusing only declared codes. Resume drivers
  validate session IDs and name target tmux sessions. The application composes and validates the
  whole script; undeclared agents or hosts with probed `cli_missing` are refused.
- **Working directories (`ports.WorkdirResolver`)**: each driver that declares `workdir` implements
  `Locate` (find the session a PID belongs to) and `Workdirs` (list every session and subagent
  working directory in priority order). `internal/session` supplies the vendor-neutral
  `ports.WorkdirHost` implementation for local and SSH files, process tables, open files,
  home-anchored open-file evidence, cached log reads and SQLite scalars, together with the neutral
  process snapshot; `internal/adapters/paneagents` matches the process through the composed
  interactive-session matcher and dispatches through the registration. Tasks carry the same plain
  session values (#420). Vendor formats
  stay in the driver: Claude reads its state file and transcripts, Codex reads its rollout, and
  Devin CLI finds the session lock recording the interactive process's PID or its `devin acp`
  descendant's before reading the recorded working directory from `sessions.db` with
  `sqlite3 -readonly`. Antigravity CLI finds one unambiguous conversation from exact
  home-anchored presence-lock or per-conversation-database evidence, then reads the
  conversation's and its subagents' `workspace_uris` from `conversation_summaries.db` with
  `sqlite3 -readonly`.
- **Summaries (`summaryAdapters` in `internal/app/task_summary_adapters.go`)**: each adapter provides a
  `summarySource` (session ID rule, fixed log-reading script, excerpt builder) and `summaryRunner`
  (runs the agent's own CLI on the panemux host). Common code owns scheduling, excerpt-hash reuse,
  retries, concurrency, timeouts, persistence orchestration, and `tasks[].actions.summary` without
  branching on agent ID; `internal/adapters/store` owns the persisted file. Each part folds its version into summary identity (`""` adds nothing). A runner reports
  an unexpected answer model or nothing. Registration order is agent matching order, not the legacy
  unqualified summary endpoint's agent: composition marks Claude `DefaultSummary`, and a new summary
  registration does not set that mark.
- **Board participation (`internal/board` ports implemented by `internal/agmsg`)**: session
  detection returns `agent.ID` from Board rules. The same Board registration carries the agent's
  agmsg transport type ([Agent type mapping](agent-board/agmsg.md#agent-type-mapping)); entry
  composition passes the registrations to `internal/agmsg`, which validates their type shape and
  uniqueness and checks host availability without writing to PTYs.

## Adding an agent

An agent is added through registration alone—common pipelines, API schemas, and the dashboard never
branch on agent name:

1. Create the driver's package under `internal/adapters/drivers/<agent>` with its
   `Registration()` returning a `ports.AgentRegistration`: the registry identity, the process
   rules the driver owns, and the capability ports it implements (no `init()` registration; the
   composition is explicit so registration order and build tags stay visible).
2. Add the registration to `shippedRegistrations()` in `internal/adapters/drivers/catalog.go` in
   matching order. Add an `internal/agent/registry.go` ID constant only when consumer code needs a
   stable public constant; a new vendor name otherwise stays inside its driver so vendorlint needs
   no exception.
3. Declare only supported capabilities with required detection rules; a nil port is no capability.
4. Run `internal/agent` tests (`Validate` rejects malformed/duplicate IDs or aliases, collisions,
   unknown/repeated capabilities, and mismatched rules; invalid registrations stop startup).
5. Update `TestRegisteredAgents` in the same change.
6. Add contract test inputs for every declared capability (summary adapters require a contract
   sample). For `board`, set `AgmsgType` on the registration's `ports.BoardProcessRule` (a
   board-only catalog entry passes it to `boardOnly`); no adapter-side mapping or vendorlint
   exception is needed.
7. Match CLI name to agent ID (launch scripts and availability probes currently look up the CLI by
   ID, [#428](https://github.com/tomo-chan/panemux/issues/428)).
8. Add acceptance rows to [docs/scenarios.md](../scenarios.md) and collection details to
   [Task collection](tasks/collection.md).

### Capabilities and where they are checked

| Capability | Consumer interface | Registered in | Contract test | API and dashboard surface |
|---|---|---|---|---|
| `detect` | `Detection` (Task rule, Board `ProcessRule`) in `internal/agent/agent.go` | `Registration()` in the driver's package | `TestRegisteredDefinitionsAreValid` | `agents[].capabilities`; processes recognized |
| `collect` | `ports.CollectionDriver` (`internal/ports`) | the registration's `Collection` port, received by `collectAdapters` | `TestCollectAdapters_MatchTheRegistry`, `TestCollectPrefilter_CoversEveryTaskRule` | Tasks listed; `hosts[].availability` (`collect`); Mark done & labels |
| `launch` | `ports.LaunchDriver`, composed by `internal/app` | the registration's `Launch` port | `TestLaunchAdapters_MatchTheRegistry` | `hosts[].availability` (`launch`); New task dialog; `POST /api/tasks` |
| `resume` | `ports.ResumeDriver`, composed by `internal/app` | the registration's `Resume` port | `TestLaunchAdapters_MatchTheRegistry` | `tasks[].actions.resume`; Resume button; `POST /api/tasks/resume` |
| `summary` | `summarySource` & `summaryRunner` (`internal/app/task_summary_adapters.go`); drivers implement `ports.SummarySource` & `ports.SummaryRunner` | the registration's `SummarySource` and `SummaryRunner` ports, received by `summaryAdapters` | `TestSummaryAdapters_MatchTheRegistry`, `TestSummaryAdapters_Contract` | `tasks[].actions.summary`, `tasks[].summary`; Work & Summarize |
| `workdir` | `ports.WorkdirResolver` (`internal/ports`) | the registration's `WorkdirResolver` port, dispatched by `internal/adapters/paneagents` | `TestWorkdirAdaptersMatchDeclarations` | Pane header working directory and log follow agent session |
| `board` | `MessageClient` / `Participation` (`internal/board`), implemented by `internal/agmsg` | `AgmsgType` in the registration's `Board` rule | `TestBoardAdapters_MatchTheRegistry` | Detected for Agent Board display (detection never joins) |
| `usage` | — (declared by no agent yet, [#345](https://github.com/tomo-chan/panemux/issues/345)) | — | — | — |

An absent capability is absent everywhere (no availability row, no task action, no button, and
server routes refuse it).

### The fixture agent: a minimal adapter set

Built only under the `panemux_fixture_agent` build tag (never shipped; the untagged
`catalog_fixture_off.go` adds no registration), `panemux-fixture-agent`
(`internal/adapters/drivers/fixture`) declares `detect`, `collect`, `launch`, and `summary`
(omitting `resume`, `workdir`, `board`, and `usage`). Collection reads
`~/.panemux-fixture-agent/sessions` and `~/.panemux-fixture-agent/logs`;
launch mints a session ID; summary reads the log and runs `--print` (excluded by its Task rule).
[The fixture agent's tagged build](../engineering/quality-gates.md#the-fixture-agents-tagged-build)
owns its end-to-end verification contract, fixture JSON, and untagged gate scope.

