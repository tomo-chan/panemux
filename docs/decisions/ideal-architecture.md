---
type: Decision
title: "Agent-centered architecture migration decisions"
description: "The staged plan that moves panemux toward one Agent model, one state vocabulary, one event stream and host-side change detection, and the decisions taken along the way."
---

# Agent-centered architecture migration decisions

## Goal and plan (2026-12-09)

Operators run many coding agents across several hosts. The target architecture makes the agent
session (today's task: host, agent and session ID) the one subject of the UI, gives its state one
vocabulary and one delivery path, detects changes on the host instead of polling it, and keeps
vendor-specific parsing in one place. It builds on the decisions in
[SSH throughput and the host-side agent](ssh-performance.md), not on a rewrite.

Each stage is one pull request that can ship on its own and removes something when it lands:

| Stage | Change | Removes |
|---|---|---|
| 1 | Every API and WebSocket requires the token; browsers sign in through one-time login URLs | Unauthenticated routes and the loopback token bootstrap |
| 2 | The six task states are the only state words and colors in the task board, panes and Agent Board | Free-text board states as a second color scale |
| 3 | Stale actions are refused by the current state at action time, already true, so no code change ([decision](#stale-actions-and-the-pane-binding-2026-12-10)); the agent-to-pane binding is not yet one definition | Nothing |
| 4 | The authenticated event stream announces every other change as a `touch` frame, and screens read again on it | The browser's periodic task, board and session reads |
| 5 | The task dashboard gains an Attention queue above its host groups and becomes the fleet view | Nothing (the dashboard is the fleet view) |
| 6 | `panemux-agent` and the local host detect changes from file notifications and in-process process tables, with heartbeats and a shadow comparison against exec | The 5-second collector script on hosts whose shadow comparison agrees |
| 7 | Vendor parsing moves behind one driver boundary, dependency direction is checked by lint, and oversized files are split | Vendor names outside the drivers |

Related issues: requiring the token everywhere (scope B) is stage 1, because it closes an open hole
and later stages add routes. The collector's CPU cost (#595) is reduced by batching the exec
collector's probes ([below](#collector-probe-batching-595-2026-12-27)); stage 6 remains the
change that can remove the 5-second script for the local host and hosts running `panemux-agent`.
Hosts observed only through exec keep the script either way.
The intermittent keepalive test (#599) is unrelated and stays outside this plan.


## Collector probe batching (#595) (2026-12-27)

Issue #595 measured one live collection at 710 ms CPU on a macOS host with about 900 user
processes, 18 `codex` processes and five open rollouts. The stage-6 destination is still change
notification and in-process process tables, but this intermediate change deliberately keeps the
current polling architecture: one fixed script per collection, `sh -s`, the same 5-second cadence,
the same row protocol, and no previous observation passed to `Reduce`.

The measurement harness is synthetic rather than a read of a real home directory. It substitutes a
small compiled `ps`/`lsof`/`uname`/`tmux` stand-in, varies the process-table and open-rollout
counts, and reports child-inclusive CPU plus wrapped external-command counts through
`BenchmarkCollectionHostScript` in `make bench`. The fake `uname` defaults to `Darwin` and can be
overridden for focused compatibility tests, but changing it cannot emulate Linux `/proc`; the
benchmark cases below are therefore macOS-shaped. Linux branches are verified separately by
Linux-only integration tests that use real `/proc` and GNU coreutils. The stand-ins make absolute
CPU values comparative rather than calibrated to the real host, but the launch counts are exact and
the before/after shape is meaningful. Five-run baseline measurements and representative post-fix
rewrite measurements were:

| Synthetic case | Before CPU/op | After CPU/op | Before external launches | After external launches |
|---|---:|---:|---:|---:|
| 10 processes, 5 rollouts | 137 ms | 80 ms | 95 | 46 |
| 10 processes, 20 rollouts | 345 ms | 82 ms | 245 | 46 |
| 100 processes, 5 rollouts | 317 ms | 110 ms | 185 | 46 |
| 900 processes, 5 rollouts, 18 agents | 2288 ms | 439 ms | 1017 | 46 |

Before the rewrite `ps` launches rose one-for-one with filler processes (18, 108 and 908 in the 10-,
100- and 900-process cases), while `sqlite3`, `stat`, `tail`, `head` and `grep` launches rose with
open rollouts. After batching those counts are constant: 22 `awk`, seven `ps`, one `stat` probe
plus one batched rollout `stat`, one `sqlite3`, one `tail`, one `head`, and no `grep` in the
five-rollout case. Ordinal framing of the batched rollout scan accounts for one constant `awk`;
it does not add process- or rollout-proportional launches. The remaining CPU slope comes from
reading and filtering larger process tables, not from launching more commands.

The evidence-based target was therefore **at most 600 ms CPU/op in the 900-process/5-rollout
synthetic case** and, by applying the same proportional reduction to the issue's real 710 ms host,
**under 200 ms CPU per live collection there**. The rewrite meets the synthetic target at 439 ms
(80.8% below the 2288 ms baseline); the same ratio projects to about 136 ms on the issue host. The
projection is not claimed as a real-host measurement because this change's measurements are required
to use synthetic process tables and rollouts.

The issue's unmatched 400 ms section sum versus 710 ms whole-script CPU was primarily a measurement
boundary problem, not evidence of another hidden probe. The published section list omitted common
sections, notably `exe`; removing only baseline `exe` in the 900-process synthetic run cost about
373 ms, the same order as the 310 ms gap. The rest is shell structure the per-section table could
not expose: the baseline process scan paid shell command-substitution and pipeline costs in addition
to the named utility. A local probe of 1000 iterations measured `$(:)` at 0.388 ms/iteration,
`$(/usr/bin/true)` at 1.080 ms/iteration and `$(ps -p $$ -o comm=)` at 1.482 ms/iteration, so a
per-PID shell loop is expensive even before its output is filtered.

The batching keeps output bytes and degradation semantics fixed rather than redesigning collection:
Codex joins one process-table scan with one executable scan, then reads all open rollout paths with
one multi-file `stat`, `tail`, `head` and a single SQLite `IN` query over validated session IDs.
Only `stat`-confirmed paths enter the scan. Every scanned file is followed by `/dev/null`, whose
exact multi-file header terminates that file's frame; the rollout header itself is not path text
because GNU coreutils shell-quotes it. An unreadable file therefore degrades only its own frame, while
an inconsistent sentinel count fails closed. Linux resolves open-fd targets with one multi-file
`readlink -z` plus `od`/`awk` checking and byte-exact reconstruction where supported, keeping the exact
per-fd probe as the capability fallback. Linux uses procps `ps -o exe` where available, rereading any
spelling containing `?` through the raw per-PID probe because procps also uses `?` for control or
invalid bytes; hosts without that column keep the exact fallback. Linux cwd, exact argv, and
environment bytes remain per candidate agent. Batch `lsof` escapes non-ASCII cwd bytes rather than
carrying the raw path, and the portable shell tools used by the fixed script cannot concatenate raw or
NUL-framed file contents while preserving their filename boundaries.

The user decided to accept the remaining plaintext-framing collision rather than redesign the reader:
a rollout content line exactly equal to `==> /dev/null <==` is indistinguishable from the sentinel and
withholds scan metadata for every rollout on that host. Codex itself writes JSON lines, so this input
means a corrupt rollout or one changed by another writer with filesystem access; fail-closed behavior
reduces evidence rather than emitting a wrong state. To keep the loss visible, the script emits a fixed
count-only diagnostic row and Go logs only the onset and recovery, with the host and scan-input count
but no rollout path or content.

The constant-launch conclusion for Linux rollout fd resolution covers hosts whose `readlink` supports
multiple `-z` operands (GNU coreutils). BusyBox and other minimal Linux userlands do not provide that interface. Their exact
per-fd fallback still produces correct rows, but fd resolution there launches one `readlink` per open
fd/rollout, so the launch count remains rollout-proportional on those hosts. No host documentation claims
BusyBox support for the constant-launch target; this fallback is an explicit compatibility boundary rather
than hidden constant-cost evidence.

## Every route authenticated, one-time login URLs (2026-12-09)

The loopback Host restriction stops DNS rebinding only on loopback binds and stops nothing from
another local user or process; the terminal routes were unauthenticated. Now every `/api` and `/ws`
path requires the token, enforced once on the root router so a route added later cannot be missed
([authentication](../security/auth.md#every-api-and-websocket-requires-the-token)).

- **A login URL, not a bootstrap route.** The former `GET /api/session-token` handed the token to
  any loopback caller, including another OS user on the same machine. A browser now receives the
  token through a 60-second, single-use code in the URL fragment, minted in-process by `--open` or
  by `panemux login-url`, which must already hold the token to ask for a code. The fragment never
  reaches a server or proxy log. `--open` prints that URL rather than handing it to the browser
  launcher: a command line is readable by every local user, who could trade the code first.
- **`localStorage`, not a cookie.** Cookies ignore ports, so a cookie would reach every development
  server an agent starts on the same host. Origin storage keeps the token to panemux's own origin.
  The cost is one sign-in per address name (`127.0.0.1` and `localhost` are separate origins).
- **Rejected: redirecting other loopback names to one canonical name**, and a configurable list of
  extra allowed Host names. With the token required everywhere neither adds protection; the login
  URL already names the address to use.
- **Token characters are validated** because the browser carries the token as a WebSocket
  subprotocol; a token outside RFC 7230 `tchar` would sign in and then fail every terminal.

## One state vocabulary (2026-12-09)

The task board, the Agent Board and workspace attention each carried their own colors: the board
colored free-text self-reports (`working`, `waiting`) on a second scale, and `idle` and `run`
shared one color on the task board. One table now gives each of the six task states a glyph, a label
and a color ([agent state vocabulary](../ui/tasks.md#agent-state-vocabulary)), and every surface
writes a state from it.

- **Self-reports are notes, not states.** A report is what an agent says about itself and can lag
  or disagree with what panemux observes; coloring it as a state put two answers on screen.
- **The stylesheet stays CSS** and a unit test compares its state variables with the table, instead
  of generating CSS or moving every rule into inline styles.
- **The wire enum keeps its values** (`busy`, `wait`, …). Renaming them would change the task API,
  the event stream, the stored records and the contract fixtures for no gain to a person, who only
  ever sees the labels.

## Stale actions and the pane binding (2026-12-10)

The target design proposed a version number on each agent, sent with every state-dependent action
and checked by the server (`409` on mismatch), and moving task-to-pane matching to the server.
Neither was built, because the code already meets both goals in a stronger form:

- **State-dependent actions check the current state, not a counter.** Resume collects the host
  under a per-session lock and answers `409` unless the session is stopped; Type in pane collects
  again and answers `409` unless the task runs in tmux; Input given names the wait by its signature,
  so a stale screen can only answer the wait it showed. A version number would only approximate
  these checks and would add a field to every task view, event and request.
- **Task-to-pane matching is not yet one definition.** The browser's `findTaskPane` serves the task
  board, attention and notifications; the Agent Board matches on the server
  (`internal/api/board_identities.go`) with the same location predicate but binds a task only when
  exactly one pane matches, where `findTaskPane` takes the first. When two panes show the same tmux
  session, the task board opens the first while the Agent Board leaves the task unbound. Making one
  of them authoritative is open work; moving `findTaskPane` to the server would also need the
  event stream to republish on every layout change.

## One event stream, no browser timers (2026-12-10)

The browser read the task list every 10 seconds, the Agent Board every 5 and the sessions overview
every 10, each on its own timer, while the task event stream already reached every tab. The stream
now also carries `touch` frames that name what changed outside task observation (`tasks`,
`sessions`), and each screen reads its REST resource again when its topic is touched
([touch frames](../backend/tasks/events.md#touch-frames)).

- **Announce, then read; do not copy every payload into the stream.** Records, summaries and Git
  context keep their REST shapes, schemas and contract fixtures. Moving each into
  the stream would duplicate those contracts for no fresher data, since a touch arrives as soon as
  the change does.
- **Mutations are announced by one middleware on the route table**, from an explicit list of request
  paths, after a successful response. The list is explicit rather than "every change", because a
  task-list touch makes every tab collect from every host; opening a terminal or a preview must not.
- **Background results announce themselves**: a finished summary, a finished availability probe,
  and a pane's Git context computed after the read that asked for it. Without the browser timers,
  anything computed after a read would otherwise stay invisible.
- **Only a state change re-reads the task list.** The dashboard already overlays live state from the
  stream, and a list read asks every host for a full collection, so a change within one state is
  only overlaid. A state change still re-reads it: the list read starts automatic summaries and
  answers which actions the new state allows.
- **No `board` topic**: this change was planned with one for the Agent Board panel, which was
  removed before it landed ([below](#removing-the-unused-agent-board-surfaces-2026-12-12)); with no
  reader left, the stream names only `tasks` and `sessions`.
- **Touches are gathered per topic for `100 ms`** so a burst cannot close subscribers.
- **Pane session state is compared in memory once a second** on the server. Sessions report state
  only when asked, and adding a change callback to every session type would touch all four
  implementations for the same result. Nothing runs on a host.
- **The stream keeps its path** `/ws/tasks/events`. Renaming it to `/ws/events` would change the
  route table, the API, the frontend and every document for a name.
- **Diagnostics move to stage 6.** Before host-side change detection there is little to report
  beyond what the host status already shows; the propagation timings and shadow comparison are what
  `/api/diagnostics` is for.

## The Attention queue on the existing dashboard (2026-12-10)

The target design drew a new Fleet screen with an Attention queue on top and moved every task
dashboard feature into it. The task dashboard already is that screen below the queue: one group per
host with filters, grouping, cards and table, labels, done, resume and summaries. So the queue is
added to the dashboard instead of rebuilding the dashboard under a new name.

- **No rename to Fleet.** Renaming the layer, its button, its shortcut, its documents and its tests
  changes a word, not what a person can do.
- **The queue ignores the filters.** It answers "what waits for me"; hiding a wait because a label
  filter is on would defeat it.
- **The queue opens; it does not answer.** Approving from a row would send keys without the prompt
  in view, and the prompt text never travels in events.
- **Its height is capped** so many waits never hide the board.
- **Not measured:** drawing 200 agents within one frame. The queue and the board render from the
  same task list as before; a benchmark belongs with the observation changes of stage 6.

## Removing the unused Agent Board surfaces (2026-12-12)

The Agent Board's panel, its REST routes, the Command Center and the Board MCP server are removed;
the relay that forwards agmsg messages between hosts stays. The operator uses agmsg directly, so
the surfaces were not used, and they carried about a fifth of the test code (Go tests fell from
70,538 to 65,072 lines) and the slowest contract fixture.

- **Kept**: the relay, its cursors, the own-send ledger and its model check, the agmsg adapter, and
  the host menu's agmsg Install / Update. `GET /api/session` stays and now reports only
  `agent_board_enabled`, which gates that host tool. `BoardCache`'s readers and `Relay.Broadcast`
  stay without a production caller, because the planned cross-host send and subscribe API is their
  consumer; deleting and rewriting them would lose their tests. Both halves of this decision are
  superseded by [UI-less cross-host messaging](#ui-less-cross-host-messaging-2026-12-28).
- **The host observation generations**, which drop a collection result older than the host's last
  accepted one or from a replaced connection, stay as `internal/api/host_observation.go`: the relay's
  bootstrap watcher still receives each host's result through them. This is superseded by
  [UI-less cross-host messaging](#ui-less-cross-host-messaging-2026-12-28), which removes the watcher
  and its consumer.
- **The Claude summarizer** owned no tool list of its own and borrowed the Command Center's; it now
  keeps its own (`summaryDisallowedTools`).
- **Freed shortcuts**: `Cmd/Ctrl+Shift+K` and `B` are no longer reserved, so
  `display.task_dashboard_shortcut` accepts them.
- **Old configuration**: a `command_center` block is ignored on load and dropped on the next save,
  like any unknown key; it does not fail startup, because nothing it set has an effect any more.
- **The task-to-pane matching** recorded under
  [Stale actions and the pane binding](#stale-actions-and-the-pane-binding-2026-12-10) now has one
  definition, the browser's `findTaskPane`, since the server-side Agent Board matching went with
  its route.

## Characterization tests before the rebuild (2026-12-12)

The task core (`internal/tasks`, `internal/taskevents` and the `/api` handlers) is rebuilt rather
than moved, so its current behavior is pinned first by tests that see it from outside. Each lives
in an external test package (`tasks_test`, `taskevents_test`, `api_test`) and so can use only the
exported API: a test that names an unexported function cannot outlive the rebuild, and the compiler
now enforces that these do not.

- **The boundaries pinned** are the inputs that stay when the code behind them changes: the text a
  host's collection script prints (answered by a stand-in `RunLocal` that reads the section names
  from the script it is given), the sequence of host observations a `taskevents.Source` returns,
  and HTTP requests to the router `Mount` builds.
- **What is pinned** is the current behavior, including statuses that look arbitrary (`422` for an
  out-of-range tab position, `404` from the agmsg routes while `agent_board` is disabled). A
  rebuild that changes one changes the test in the same pull request, on purpose.
- **What is not sent**: requests that would start a process or write the configuration file are
  sent only in forms the handler refuses first; `POST /api/workspaces`, which takes no body and
  starts a shell, is not sent at all. `GET /api/tasks` and a host reconnect do try to connect to
  the configured host, through a `Dial` stub that fails without reaching the network.
- **Every route has a row**: the API table is checked against the routes `Mount` registers
  (`chi.Walk`), with `POST /api/workspaces` the one named exception, and each row names the route
  pattern its request must reach, so a pinned `404` cannot come from a route that is gone or from
  another route that happens to match. A cross-site request is sent to every other `/api` route,
  with a body no handler can decode, so a lost refusal still writes nothing; the home and cache
  directories and `HOME` point at the test's own.
- **Next**, tests bound to internal names whose behavior these tables cover are deleted, with a
  table of which characterization test takes over each, rather than rewritten when their code
  moves.

## Deleting tests the characterization tables cover (2026-12-13)

- **Only full overlap is deleted**: a test goes when a characterization test asserts everything it
  asserts, through the public API. Five did: the service's dismissal of a codex permission wait and
  its refusal of an empty signature, the event model's stopped task that is never published (a
  stopped task later seen busy is `added`, so it was never kept), `Input given` over HTTP, and the
  host reconnect's `204` and `404`.
- **Most internal-bound tests stay**: the tests classified for rewriting cover what the tables do
  not reach (host agents, summaries, git and VS Code lookups, terminal forwarding, the Agent Board
  wiring in `main`), and the internal derivation and event-model tests also check fields the
  tables leave out (process IDs, start and status times, working directories, multiple hosts, the
  documented `e1-<epoch>-<seq>` wait ID). They are rewritten when their code moves, as planned.

## A shorter E2E step (2026-12-13)

- **The time was in starting servers**: Playwright starts the fixture servers one after another,
  and each built the frontend and ran `go run` with a cold build cache; the tests themselves took
  about 40 of the step's 110 seconds. CI now builds both binaries once and each server starts one.
  Playwright keeps its default two workers: four shortened the tests by about 5 seconds (27
  against 32) but ran more specs at once against the server several of them change.
- **No E2E test is deleted or merged**: no spec repeats another's flow closely enough to merge
  without losing what it checks; with the servers no longer building, the 46 tests are what is
  left of the step.
- **The Makefile is not changed**: a change to it makes the pre-push hook run the whole suite, so
  the build lives in a script CI calls.

## One reducer decides every state (2026-12-13)

Each agent's collection code used to return a state of its own (`claude.go`, `codex.go` and
`fixture_agent.go` each mapped statuses to `busy`, `wait` and `idle`, and the order between a
Codex turn and its permission hook lived in one `switch`). Now the vendor code reads its files into
`Evidence` and `Reduce` in `internal/domain/agent` alone decides the state
([How a state is decided](../backend/tasks/collection.md#how-a-state-is-decided)).

- **Three sources, one order of trust**: process (decides `stop` only), state file (decides the
  state), hook (only turns `busy` into its wait). Interpreting a vendor's format stays with the
  vendor: a Codex turn left over from before its process started is read as an idle state file,
  and whether a permission request belongs to the turn in progress is the Codex code's to say.
- **One observation decides, with no previous agent**: `Reduce(obs)` takes no earlier agent,
  although the plan wrote `Reduce(prev, obs)`. Within an observation the evidence of each source
  observed last holds (a process seen running and exited at one time has exited; other ties are
  broken field by field), so the order evidence is listed in, and repeats, do not change the
  agent (a property test checks this). Folding a later observation into an earlier agent would
  need evidence to be taken back (a Codex permission wait would come back with the next turn's
  `busy` state file), and every collection today decides each session from one observation, so
  the previous agent becomes an argument together with those retraction rules in stage 7, the
  first caller that folds.
- **The wait signature moved with it**, unchanged byte for byte (a test pins one value), because
  it is made from the evidence that decided the wait.
- **No self-report source yet**: the plan named self-reports as annotations that never change the
  state. At the time `internal/board` still decoded status self-reports for its relay, but since the
  Agent Board's panel was removed none reached a task, so the source was deferred to its first
  consumer. [UI-less cross-host messaging](#ui-less-cross-host-messaging-2026-12-28) later removed
  that unused decoding as well.
- **`tasks.State` stays as an alias** of the domain type, with its constants, so the API, the event
  model and the characterization tests keep their names until the task core is replaced.
- **A type-checked test, not a grep, keeps states in one place**: outside `internal/domain/agent`,
  non-test Go code may use a value of type `State` it did not read from elsewhere only to compare
  with it; `internal/tasks/derive.go` alone may declare constants re-exporting the states. The
  test type-checks every package (with and without the fixture agent's build tag) from
  `go list -export` data with the standard library's `go/types`, so a string literal assigned to a
  state, a conversion to `State` and a constant renaming a state are all seen; a grep or a
  syntax-only check misses each of them. The empty string, the zero value, is not a state. The
  command package is left out: it is `main`, which wires the packages and names no state, and the
  embed-only frontend package is left out with it, because compiling either needs `frontend/dist`,
  which a change to another package does not build before the pre-push hook runs this test. Checking
  that the package imports only the standard library with `depguard` is added with the next
  stage-2 change, together with the other shared lint settings, because a `.golangci.yml` change
  makes the pre-push hook run the whole suite.

## The rest of the agent rules in the domain (2026-12-13)

The second stage-2 change moves the remaining agent rules into `internal/domain/agent` and makes
the package's boundary a lint rule.

- **`Input given` is an input to `Reduce`, not an edit of the host's output**: the collection used
  to delete answered Codex permission records from what the host printed before deciding. Now the
  answered wait IDs travel in `Observation.Answered`, and `Reduce` ignores a hook's wait among them.
  Only a hook's wait can be answered this way, because a hook leaves its record after the request
  is answered, while a state file reports the end of its own wait. The set of answered waits stays
  in `internal/tasks`, in memory, as before.
- **Pending labels split into a rule and a store**: `ClaimLabels` decides, from the sessions one
  collection found, whether labels held for a task started without a session ID are recorded,
  keep waiting, are ambiguous or expired. `internal/tasks` keeps holding them, writing the record
  and logging; a host that was not collected, or is gone, is still handled there, because it is a
  fact about the collection rather than about an agent.
- **The session ID format moved, `agent.SessionKey` did not**: `Key.ID` and `HostIDPrefix` give
  the `local:` / `ssh:<host>:` IDs the API carries. The registry's `agent.SessionKey` stays where it
  is: `internal/session` uses it for working directories, and the registry must not depend on the
  domain's evolution. The two keys hold the same three fields.
- **`depguard` keeps the domain to the standard library**: a rule on `internal/domain/**`, test
  files excepted (they use testify), allows only `$gostd`.

## One pane binding, only for exactly one pane (2026-12-13)

The plan's stage 3 was to give task-to-pane matching one definition, binding a task only when
exactly one pane matches, with a Go function exporting the table as a contract fixture that the
browser's `findTaskPane` would also pass, and an E2E test that the task board and the Agent Board
agree when two panes show one tmux session.

- **The rule changed in the browser, the only definition left**: the Agent Board's server-side
  matcher (`internal/api/board_identities.go`) was removed with its route in #615, so
  `frontend/src/utils/taskBoard.ts` is now the one place that matches a task to panes, and every
  view asks it. `findTaskPanes` lists every pane showing a task; `findTaskPane`, which took the
  first match, now returns a pane only when exactly one shows the task.
- **Only going to a pane needs one pane**: workspace attention, a pane's approval notice and the
  check whether a wait is on screen use every pane showing the task, since marking or watching two
  panes is not ambiguous. `Go to pane` and a notification click must pick one, which cannot be told
  when two panes show one tmux session: the card then says `in <n> panes` and offers neither
  `Go to pane` nor `Open` (which would add a third), the details and the Type in pane popup say
  why, and a notification click reveals the task on the dashboard.
- **No Go function, no contract fixture, no E2E for two views**: no server code binds tasks to
  panes, so a Go matcher would exist only to write a fixture, and the two views the E2E test was
  to compare are one function now. The rule is checked by table tests of `findTaskPanes`,
  `findTaskPane`, `taskOpenAction` and `isWaitVisible`, and by dashboard, popup and `App` tests
  with two panes on one tmux session.

## Collection speaks in ports before the drivers move (2026-12-19)

The first stage-4 change creates `internal/ports` and makes collection cross that boundary in
plain values, without moving the vendor files out of `internal/tasks` yet. It is the seam the
later per-vendor moves use, not the final `AgentDriver`: launch, resume and summary already
accept strings, readers and log versions, so only collection needed a new interface.

- **A driver receives one `HostObservation`**: the host name and clock, the process list and
  its PID index, and each process's working directory. Locations are deliberately not part of
  that input: the location walk stays in the core because it reads panemux's own tmux and
  pane-ID observation rather than a vendor format, and the core resolves a process lazily only
  when a returned session, diagnostic or board agent uses it. An ordinary deep process tree
  therefore never pays for the walk. The vendor process-classification helpers also stay in
  `internal/tasks` for now; moving them with their vendor is part of the later driver moves,
  and widening this pull request to move them would mix the seam with the move.
- **A driver returns `Session` values, not tasks**: a session carries the identity material
  (session ID and PID), working directory, start time on the host's clock, log version, and
  `internal/domain/agent` evidence. Its location is zero for an ordinary process-bound session;
  the core resolves that lazily, while a driver can still name a vendor-specific arrangement
  such as codex's daemon. The task core still owns the public ID, the host-to-local clock
  conversion, ordering, the stopped-session cap, and `Reduce`. This keeps API identity and time
  semantics in one place while leaving each vendor the reading of its own files.
- **Stopped sessions are narrower than live ones**: a driver returns each resumable log as a
  `StoppedSession` (session ID, working directory and log modification time). The core owns
  merging vendors by time and constructing the single exited-process evidence of a stopped
  task, because those are cross-vendor collection rules rather than vendor knowledge.
- **`Location` and `LogVersion` moved by alias**: `internal/tasks` re-exports the ports types
  as aliases so the API, summaries and launch/resume code keep their names and values
  unchanged. The alias is deliberate compatibility scaffolding, not a second representation.
- **Diagnostics are optional capabilities**: `StateFileDiagnostics` reports unreadable vendor
  files and `FormatDiagnostics` reports unknown statuses, events, malformed rows and observed
  versions as plain facts. The task core bounds untrusted text, counts the facts and attaches
  process locations, so the security treatment stays outside vendor code. They are optional
  because not every agent has state-file diagnostics or a format report.
- **Behavior is pinned, not redesigned**: the characterization tests are unchanged. Tests that
  were bound to the old unexported method names were updated only for the renamed signatures;
  the sections, scripts, evidence, ordering and public values are the same.

## Stage 4, second PR: Claude's driver moves behind ports (2026-12-19)

The second stage-4 change moves Claude Code's collection, launch, resume and summary
implementations from `internal/tasks` to `internal/adapters/drivers/claude`. The task core still
owns composition, execution, scheduling, task assembly, API identity and persistence; the driver
owns only Claude's formats and command fragments.

- **`ports.AgentDriver` is a composition, not a new method set**: the port now names the complete
  driver contract by embedding `CollectionDriver`, `LaunchDriver`, `ResumeDriver`, `SummarySource`
  and `SummaryRunner`. The composition roots still consume the narrower interfaces because
  collection, launch, resume and summary are separate pipelines today. This keeps the stage-4 end
  state visible without forcing a large registry rewrite before the other vendors move.
- **Small translation adapters stay at the composition root**: the existing task-core contracts use
  unexported method names, which a type in another package cannot implement. `internal/tasks`
  therefore wraps the driver in method-only adapters for launch, resume and summary. They contain no
  vendor logic or validation; command composition, refusal handling, host execution, scheduling and
  persistence stay in the core. Collection needs no wrapper because `CollectionDriver` was already
  exported in the first stage-4 change.
- **The summary and transcript contract is panemux's, so its plain values and pure codecs live in
  ports**: the prompt, answer schema, output bounds, byte framing, excerpt budgets and excerpt
  formatting are shared cross-agent rules rather than Claude behavior. Moving only the types would
  have made the Claude driver duplicate the same security-sensitive framing or import
  `internal/tasks`. The pure helpers in `internal/ports` operate only on their arguments and keep
  the package free of imports beyond the standard library and `internal/domain/agent`; each driver
  still owns which vendor records it treats as conversation messages and how its own CLI is run.
- **Codex no longer derives its transcript script by editing Claude's**: that string replacement was
  safe only while both templates lived in one package. Codex now has its own template with the same
  byte framing and its own paths and ordering. This is a behavior-preserving rewrite required by the
  move, not a change to the codex driver, which moves in the next stage-4 PR.
- **The state-file parser stays in `internal/session` for now**: it is the one parser shared with
  pane working-directory resolution, and `internal/session` must not depend on an adapter. Claude's
  driver imports that existing parser, just as the old task adapter did, and maps its problems onto
  the collection port's diagnostic vocabulary. Moving the parser itself belongs with the later
  working-directory/session boundary work; it was not Claude-specific code left in `internal/tasks`.
  The fifth PR superseded this placement by moving the parser into Claude's driver, and the sixth
  superseded the direct workdir import with the registration's parser port.
- **Process recognition remains registry data**: the driver uses the registered Claude process rules
  in `internal/agent` instead of copying command-line matching into the driver. The registry already
  owns vendor detection rules for tasks and panes; duplicating them would create two rules that could
  drift.
- **Compatibility aliases in `internal/tasks` are temporary**: codex, devin and the fixture agent
  still use the core's existing summary and transcript names, so those names remain aliases or thin
  delegations to `internal/ports` until their own driver moves. They are not new behavior and are
  removed with the remaining stage-4 moves.
- **The security scope moves with the fragment**: the common launch script and its heredoc handling
  remain in `internal/tasks/launch.go`, while Claude's agent command fragments are in the driver's
  `launch.go`; both stay in the mutation scope. The new driver package is added to the coverage
  scope. Characterization tests and externally visible behavior are unchanged.

## Stage 4, third PR: Codex's driver moves behind ports (2026-12-20)

The third stage-4 change moves Codex's collection, launch, resume and summary implementations from
`internal/tasks` to `internal/adapters/drivers/codex`. As with Claude, the task core keeps
composition, execution, scheduling, task assembly, API identity and persistence; the driver owns
Codex's rollout formats, permission records, command fragments, transcript reader and summary CLI.

- **No port changed**: the launch, resume, summary and composed `AgentDriver` contracts added for
  Claude already carry the values Codex needs. Codex's driver is stateless and implements the same
  composed port, so the two moved drivers have the same shape and no vendor-independent contract was
  widened for this move.
- **The composition roots translate methods only**: collection registers `codexdriver.Driver{}`
  directly because `ports.CollectionDriver` is exported. Launch, resume and summary use the same
  method-only adapters as Claude because the task-core contracts still use unexported method names.
  Validation of requests, composition of the fixed launch script, host execution, summary scheduling
  and persistence remain in `internal/tasks`.
- **Vendor session rules stay in the driver**: Codex's UUID check, its last-eight-characters tmux
  resume name, the random tmux name of a new session, the `--no-daemon` startup probe and the
  `codex-too-old` refusal moved with the command fragments. The core still owns the generic
  `no-codex` refusal because it is generated for every registered launch agent; the exported
  Codex-specific refusal constant in the core was removed rather than left as a second owner of the
  driver's wire code.
- **Process recognition remains registry data**: the driver uses `internal/agent`'s Codex task rule
  for interactive processes, all Codex processes and the `app-server` subcommand. It does not copy
  command-line matching, so pane detection and task collection cannot drift apart.
- **The collection record is exported, evidence construction is not**: `Collected`, `Rollout`,
  `OpenRollout`, `Turn` and `Permission` are plain driver data so collection fixtures and tests can
  hold the driver's part of a snapshot across the package boundary. The evidence reduction inputs
  still go only through `internal/ports`, and `internal/domain/agent` remains the one place states
  are decided.
- **The summary boundary is unchanged**: the shared prompt, schema, excerpt limits and transcript
  framing stay in `internal/ports`; Codex's rollout selection, session-meta check, message filtering
  and CLI invocation stay in the driver. Its summarizer version string is byte-for-byte the old one,
  so saved summaries do not become outdated. The fixed missing-CLI error text is reproduced in the
  driver because the runner executes there and the driver must not import the task core.
- **Tests move with ownership**: row parsers, rollout and permission evidence, transcript
  extraction, summarizer execution and command fragments are tested in the driver package. The
  end-to-end collection script, launch-script composition, task assembly, scheduling, persistence
  and characterization tests stay in `internal/tasks` because those behaviors are still owned there.
- **The security scope moves with the fragment**: Codex's `launch.go` joins Claude's in the
  mutation scope beside the core launch script, and the driver package joins the coverage scope.
  Characterization tests and externally visible behavior are unchanged.

## Stage 4, fourth PR: Devin CLI's driver moves behind ports (2026-12-20)

The fourth stage-4 change moves Devin CLI's collection, launch, resume and summary implementations
from `internal/tasks` to `internal/adapters/drivers/devin`. The task core keeps composition,
execution, scheduling, task assembly, API identity and persistence; the driver owns Devin's lock
and database formats, command fragments, transcript reader and summary CLI.

- **No port changed**: the composed `AgentDriver` contract and its narrower capability interfaces
  already carry every value Devin needs. The driver is stateless, like Claude's and Codex's, and no
  vendor-independent type or method was widened for this move.
- **The composition roots translate methods only**: collection registers `devindriver.Driver{}`
  directly because `ports.CollectionDriver` is exported. Launch, resume and summary use the same
  method-only adapters as Claude and Codex because the task-core contracts still use unexported
  method names. Request validation, launch-script composition, host execution, summary scheduling
  and persistence remain in `internal/tasks`.
- **Vendor session rules stay in the driver**: Devin's slug validation, lock and `sessions.db` row
  parsing, process-descendant lock matching, transcript version counters, random tmux name for a
  new session, deterministic SHA-256 tmux name for a resume, `--` prompt handover and
  `--resume=<id>` form moved with the implementation. The generic `no-devin` refusal remains core
  wire vocabulary because the core generates it for a registered launch agent whose CLI is missing.
- **Process recognition remains registry data**: the driver uses `internal/agent`'s Devin task rule
  instead of copying command-line matching, as the Claude and Codex drivers do.
- **The collection record is exported, evidence construction is not**: `Collected`, `Lock` and
  `Session` are plain driver data so collection fixtures can hold the driver's part of a snapshot
  across the package boundary. Sessions and evidence still cross only as `internal/ports` values,
  and `internal/domain/agent` remains the one place states are decided.
- **The summary boundary is unchanged**: the shared prompt, schema, excerpt limits and transcript
  framing stay in `internal/ports`; Devin's recursive main-chain query, message filtering, prompt
  file, private working directory and print-mode invocation live in the driver. Its summarizer
  version string is byte-for-byte the old one, so saved summaries do not become outdated. The fixed
  missing-CLI error text is reproduced in the driver because the runner executes there and the
  driver must not import the task core.
- **Tests move with ownership**: row parsers, collection fragments, transcript-chain extraction,
  summarizer execution, command fragments and the package boundary are tested in the driver
  package. End-to-end collection composition, launch-script composition, task assembly, summary
  scheduling, persistence and characterization tests stay in `internal/tasks` because those
  behaviors are still owned there.
- **The security scope moves with the fragment**: Devin CLI's `launch.go` joins the other driver
  launch fragments in the mutation scope beside the core launch script, and the driver package
  joins the coverage scope. Characterization tests and externally visible behavior are unchanged.
- **Working-directory resolution is outside this move**: the per-pane workdir capability still
  lives in `internal/session`, for Devin as for the other agents. It is not part of the stage-4
  `AgentDriver` composition moved here and remains later boundary work.

## Stage 4, fifth PR: the fixture driver and the registry rewiring (2026-12-21)

The fifth stage-4 change finishes the driver extraction's wiring: the fixture agent moves to
`internal/adapters/drivers/fixture`, and the registry stops enumerating vendor driver packages.
`internal/agent` and `internal/tasks` now receive everything through `internal/ports` values, so
no vendor name or vendor-specific processing remains in either package's production code beyond
the public ID constants and wire vocabulary the lint change (the next stage-4 PR) will allowlist.

- **Explicit composition, not init-time self-registration**: each driver package exposes
  `Registration()` returning a `ports.AgentRegistration`, and the new composition package
  `internal/adapters/drivers` lists the registrations in matching order (`shippedRegistrations`,
  with `fixtureRegistrations` added by the build tag). Init-time self-registration was rejected
  because registration order — which decides agent matching — and the fixture build tag's effect
  would both hide in the program's import link order rather than sit visibly at one composition
  point.
- **`ports.AgentRegistration` is the one declaration**: it carries the registry identity (ID,
  display name, aliases), the process rules (`Board`, `Task`) and the capability ports
  (`Collection`, `Launch`, `Resume`, `SummarySource`, `SummaryRunner`). A nil port is no
  capability: the registry derives `Definition.Capabilities` from the ports present, so a
  capability can neither be declared without its port nor implemented but undeclared. The summary
  source and runner must appear together. `Workdir` stays a bare declaration because pane
  working-directory resolution is still owned outside the stage-4 driver composition.
- **Process recognition moves into the drivers**: `IsClaudeProcess`, `IsCodexProgram`,
  `IsDevinProgram` and the interactive predicates moved from `internal/agent` to their drivers,
  with the shared invocation parsing (`ports.SplitInvocation`) in `internal/ports`. A detection
  rule is vendor knowledge — the same kind as the session file formats the earlier moves
  transferred — so the registry now carries the rule as driver-supplied data instead of owning
  the predicates itself. The earlier per-driver sections' note that "process recognition remains
  registry data" is superseded by this move.
- **Claude's session-state parser moves with it**: `ParseClaudeState` and its diagnostics moved
  from `internal/session` to Claude's driver, because the driver collecting `~/.claude/sessions`
  is the format's owner. At this point the workdir adapter in `internal/session` still imports the
  parser from the driver; this direction also breaks the import cycle the wiring would otherwise
  create (`internal/session` → `internal/agent` → drivers → `internal/session`). The sixth PR
  supersedes that direct import by carrying the parser as a `ports` value in the registration.
  Moving workdir resolution itself remains later boundary work, as the fourth change already noted.
- **The task core receives ports, it does not enumerate packages**: `collectAdapters`,
  `launchAdapters`, `resumeAdapters` and `summaryAdapters` iterate `agent.DriverRegistrations()`
  and translate the ports into the core's method contracts, replacing the per-vendor import
  lists. Startup validation and the registry-matching contract tests are unchanged, and the
  fixture agent's adapters now arrive through the same path as every shipped agent's instead of
  build-tagged append hooks in the core.
- **Driver-declared prefilter path fragments replace the hardcoded script special case**: the
  collection prefilter's awk carried one literal vendor string, the npm suffix
  `/@anthropic-ai/claude-code/cli.js`, so a Claude script below a directory with spaces still
  reached the per-process probes. Each collection driver now declares its process hints, and a
  hint leading with `/` is a slash-led command path fragment matched literally up to a
  whitespace-or-end boundary, beside the existing path-component hints. The fragment shape
  (`/[A-Za-z0-9@/._-]+`) is validated like the component shape and regex-escaped before it
  enters the awk alternation, so the security invariant of fixed, injection-free scripts is
  unchanged; [task dashboard security](../security/tasks.md) records the two shapes. The
  prefilter only widens probing — detection still fails closed in Go without exact argv — so
  observable behavior is unchanged.
- **Tests move with ownership**: the process-rule unit tests moved from `internal/agent` to the
  driver packages, leaving the registry tests to registry behavior. Collection fixtures in
  `internal/tasks` and the API/server contract tests keep covering composition end to end,
  including the tagged fixture sections.
- **The lint boundary is the next PR**: forbidigo/depguard rules and the allowlist for the
  remaining vendor vocabulary (public ID constants, `no-<agent>` wire tokens, the
  capability-derivation comments) are deliberately not part of this change.

## Stage 4, sixth PR: the vendor-name boundary is linted (2026-12-22)

The sixth stage-4 change adds the enforcement that completes the driver extraction: production Go
identifiers whose camelCase, underscore, or letter/digit transition-separated words are
`claude`, `codex`, or `devin`, case-insensitively, are rejected outside
`internal/adapters/drivers` and the generated exception inventory in
`scripts/vendorlint/allowlist.txt`. It also removes the one direct driver import that had remained
outside the driver tree. Pane working-directory resolution now receives Claude's state-file parser
as a vendor-neutral `ports` value carried by the driver registration, rather than importing
Claude's driver. The driver still owns the `~/.claude/sessions` format; `internal/session` still
owns host fetching, process matching, transcript lookup, and the rest of working-directory
resolution. Observable behavior is unchanged.

- **A repository-local AST checker was chosen over forbidigo**: `scripts/vendorlint` parses Go
  syntax with the standard library, so comments and string literals cannot participate. It also
  validates the inventory itself: each entry names one existing production file and symbol, carries
  an exact occurrence count and a reason, is not duplicated, and fails when it becomes stale.
  forbidigo can match identifier-shaped text, but golangci-lint exclusions are linter- or path-wide
  configuration rather than a small audited inventory with one reason per symbol, so the checker
  records this boundary more directly without adding a dependency or changing the pinned
  golangci-lint version.
- **Matching is word-aware rather than a substring match**: identifiers are split at camelCase,
  underscore, and letter/digit transition boundaries, and a split word must equal a vendor name.
  `Claude`, `CODEX`, `devinSession`, `agent_claude`, `claude2Session`, and `codex3Runner` are
  therefore in scope, while unrelated names such as `decodex` and `devInfo` are not. Package
  clauses remain package identity rather than the type,
  function, variable, constant, field, and import-alias names this rule owns. Declarations and uses
  are both in scope: even when a declaration stays in a compatibility file or a driver, copying
  that vendor-specific name into unrelated production code spreads the coupling this stage is meant
  to contain.
- **Driver imports are an exceptionless path rule**: a production file outside
  `internal/adapters/drivers` may not import `internal/adapters/drivers/claude`, `codex`, or
  `devin` (including their subpackages), whether the import is unaliased, renamed, a dot import, or
  a blank import. Inside the driver tree a vendor driver may import its own vendor's driver
  packages and common non-driver packages, but importing another vendor's driver is a hard failure.
  The catalog composition files in `internal/adapters/drivers` are the one place allowed to import
  every vendor's driver. The checker decides every one of these cases from the import path alone;
  because no outside import is legal, it has no reason to decide whether a qualifier still denotes
  the imported package.
- **The workdir exception was removed instead of made more precise**: Claude's registration now
  carries an optional workdir state parser port. Its result carries only the session ID, working
  directory, PID, generic unreadable-file reason, and wrong-type marker that pane resolution needs.
  This is intentionally smaller than moving all vendor-specific working-directory resolution behind
  drivers: host access and transcript expansion remain in `internal/session`, while the state file
  format stays with the driver that already parses it for collection. Codex's and Devin CLI's
  workdir resolution does not use that optional port. The dependency chain (`internal/session` →
  `internal/agent` → the driver catalog → `internal/ports`) is acyclic because `internal/ports`
  never imports session or driver packages.
- **Name resolution had already failed one syntax-only correction after another**: matching only the
  package's canonical spelling missed aliases; resolving the import's local spelling still treated
  every same-spelled selector as driver API; using parser object resolution for local shadowing
  then missed the type-switch shape `switch driver := x.(type) { case driver.Driver: ... }`. In that shape the
  guard variable does not shadow the package qualifier in the case type, yet `go/parser` can attach
  the guard variable's object to that identifier. Each correction handled the example already seen
  while leaving another parser-resolution special case for the next one.
- **The deprecated `ast.Ident.Obj` shortcut was not reliable enough to keep**: Go deprecates parser
  object resolution because type information is sometimes required to associate an identifier with
  the right declaration — `K` in `T{K: 0}` is a field or a value depending on `T` — and recommends
  `parser.SkipObjectResolution` with `types.Info.Defs`/`Uses`. The type-switch guard variable showed
  the same problem in the exact position this checker needed, not only in a theoretical composite
  literal. A shortcut that misclassifies compiling code in both directions is worse than having no
  qualifier rule at all.
- **Three alternatives traded correctness against cost**: keeping `Obj` was only a few lines but
  would continue to fail for parser-resolution special cases. Resolving references with `go/types`
  would be accurate, but would require package-level type checking, imported-package type data or
  source type-checking, build-constraint handling, more execution time and code, and either careful
  standard-library orchestration or a new `golang.org/x/tools/go/packages` dependency. Removing the
  one outside driver import required a small production refactor, but made the check smaller and
  exact and advanced the stage's purpose of keeping vendor-specific processing out of non-driver
  packages. The third alternative was chosen.
- **Comments, strings, tests, `testdata`, and symlinked directories are outside the rule**: prose,
  wire values, transcript fixtures, and test-only vocabulary do not themselves create production
  coupling. Test files often quote vendor CLI output, wire tokens, or fixture paths, and production
  behavior cannot depend on a test identifier. `testdata` trees and symlinked directories remain
  deliberately unscanned: using them to hide production coupling would be an intentional evasion of
  the check rather than the accidental regression this lint exists to stop. The AST check still
  sees real syntax rather than matching those strings by accident.
- **The inventory is symbol- and count-granular, not file-granular**: a package such as
  `internal/session` or `internal/api` contains both boundary exceptions and unrelated production
  code, while a file-level exception would let an audited file accumulate new vendor coupling
  unnoticed. Each line therefore records one file, one exact identifier spelling, its exact number
  of AST occurrences, and its reason. A new identifier, an added or removed occurrence, or a row
  whose symbol has disappeared all fail. The inventory freezes the exceptions present at the end of
  stage 4: public registry ID constants, legacy aliases and refusal wire vocabulary, the separate
  Codex hook and agmsg features, and the vendor-specific working-directory resolution still owned
  by `internal/session`.
- **The inventory is regenerated, not handwritten**: `go run ./scripts/vendorlint
  -write-allowlist` rebuilds it from the current tree, preserving the reason already attached to
  each unchanged file-and-symbol pair. Newly observed exceptions receive a generated `TODO` reason,
  which the checker rejects until the reviewer replaces it with the architectural reason. This
  keeps mechanical counts and sorting out of hand-editing while leaving the decision to admit a new
  exception visible in review.
- **Enforcement uses the existing gates**: `make lint-go` runs `go run ./scripts/vendorlint`, so
  the repository-wide check runs locally and in CI's lint job. The selective pre-push hook runs
  the same fast checker for production Go changes and for edits to the inventory. Its efficacy is
  tested by temporary fixtures in `scripts/vendorlint/main_test.go`: adding a vendor-named
  identifier outside the inventory makes the checker fail, replacing it with a neutral identifier
  makes the same fixture pass, digit-terminated vendor words are caught while `decodex` and
  `devInfo` remain neutral, unaliased, renamed, dot, and blank imports of drivers outside the
  driver tree are rejected, a cross-vendor import inside a driver fails while the
  catalog composition files may combine vendors, and malformed entries fail closed.
- **No hidden leak was found**: the inventory consists only of the compatibility and feature
  exceptions present at the end of stage 4 plus the vendor-specific working-directory resolution
  still owned by `internal/session`; it contains no direct driver import. Moving the rest of that
  resolution behind driver ports remains later boundary work, frozen by the identifier inventory
  rather than silently expanded.

## Stage 5, first PR: task record and summary storage moves behind ports (2026-12-22)

The first stage-5 PR moves the two files the task dashboard owns — done/label records and saved
summaries — behind `internal/ports`, with their file implementations in `internal/adapters/store`.
This PR does not split observation, application services, or the API; those remain later stage-5
work. The file locations, JSON shapes, permissions, validation, symlink behavior, retention,
manual-edit handling, and treatment of entries the current build cannot serve are unchanged.

- **The record port is deliberately small**: `TaskRecordStore` reads all serveable records and puts
  one whole record. `TaskRecord`, `TaskRecordKey`, label normalization, and the invalid-record error
  live in `internal/ports` because the launch API, pending-label handoff, HTTP record endpoint, and
  file adapter all share exactly those rules. The store does not expose partial updates: adding or
  removing labels is an application operation that reads, merges, validates, and writes one complete
  record. Keeping the port at whole-record granularity avoids making persistence know dashboard
  merge rules.
- **Agent policy is injected rather than imported**: a record file is not only a bag of values. An
  agent that is unknown or lists no tasks is refused for new writes, while its existing records are
  validated, preserved byte-for-byte with unknown fields, and omitted from the serveable map. That
  policy depends on the registry, but the store must not import `internal/agent` and thereby pull
  the driver catalog into persistence. The adapter therefore receives a small policy callback at
  composition time. Entry-side API composition answers it from the registry's `collect`
  declarations. This keeps the current composition visible until the planned application layer
  exists, without moving registry knowledge into either `internal/tasks` or the adapter.
- **The summary port keeps ordering in the core's hands**: `TaskSummaryStore` loads entries, saves a
  generation of entries, and reports the persistent error. Save generations remain part of the port
  because summary scheduling is concurrent: an older save that finishes after a newer one must not
  replace it. The adapter owns only file mechanics and generic stored-value validation; it does not
  decide which summary is current, when last-seen timestamps change, or what is retained. Those are
  task-core scheduling decisions.
- **Agent-specific session validation is a callback, not a registry dependency**: loading a summary
  file needs three answers for each entry's session ID shape: valid, invalid, or unknown because the
  agent has no summary source. That answer belongs to the task core's summary plan and its driver
  ports, not to the registry alone. `Load` therefore accepts a validator callback. The adapter still
  owns the generic string shape and bounds before consulting it. An unknown-source entry is kept and
  written back unserved; an invalid entry makes the file unusable, exactly as before.
- **The store owns the files, not their meanings**: `internal/adapters/store` owns default paths,
  canonical JSON writing, atomic symlink-following writes, mtime-and-size reloading, corrupt-file
  quarantine, and preservation of incompatible entries. It imports `internal/ports`,
  `internal/homedir`, `internal/fileops`, and the standard library only. It imports neither
  `internal/tasks` nor `internal/agent`; a boundary test pins both rules, and vendorlint
  keeps the boundary free of driver names.
- **The shared agent-ID shape is a port value**: record validation and registry validation use the
  same agent-ID shape. The registry delegates `ID.Valid` to `ports.ValidAgentID` rather than keeping
  a second copy that could drift from the persisted-record rule. This does not make the port know
  which agents are registered; shape and registration remain separate questions.
- **Temporary compatibility aliases remain in `internal/tasks`**: existing tests and nearby code
  still use `tasks.Record`, `tasks.RecordKey`, and `tasks.NormalizeLabels`. They are aliases or thin
  forwarding declarations only. They are not the ownership boundary and are expected to disappear
  with the later task-core split. New production code uses the ports names directly.
- **Format compatibility is pinned where the format is owned**: adapter tests write and inspect the
  current JSON forms, including preservation of unknown fields in records the current build cannot
  serve. The service-level persistence tests continue to restart services over the same file and
  verify restoration, retention, quarantine, save failures, and summarizer reuse. The
  characterization tests are unchanged.
- **A larger port was rejected**: exposing filtered queries, per-entry summary mutation, or file-format
  details would make callers depend on persistence mechanics and would spread retention or ordering
  decisions across packages. Conversely, letting the adapter import the registry or the summary plan
  would recreate the inward dependency this stage is removing. The injected policy and validation
  callbacks keep those decisions at their owners while the adapter remains replaceable.

## Stage 5, second PR: host observation moves behind ports (2026-12-22)

The second stage-5 PR moves host collection and agent-CLI probing out of `internal/tasks` into
`internal/adapters/hostlink`. The fixed scripts, line protocol, timeouts, probe TTL, cache scope,
and host-visible commands are unchanged; script hashes pin the pre-move bytes both with and without
the fixture-agent build tag. This PR does not split task launching, summaries, application services,
or the API.

- **The observation port is behavioral, not a script-composition API**: `ports.HostObserver`
  exposes collection, probe triggers and results, host retention, and probe cancellation and
  waiting. It does not expose script text, section plans, or parsers. Composition and protocol
  tests live in `hostlink`; task tests use a recording host through the public observer behavior
  when they need exact fixtures.
- **Port values use plain registration IDs**: hostlink must not import `internal/agent`, because the
  registry imports the driver catalog and would pull composition back into the adapter. `internal/tasks`
  converts those plain IDs back to registry IDs at its boundary. This mirrors the driver-port rule
  that registration shape and registered identity are separate questions.
- **Collection remains driver-extensible**: each driver still owns only its sections, process hints,
  and typed collection parser. `hostlink` composes those fragments and owns the common sections and
  wire protocol, so vendor-specific parsing stays in drivers while host execution is shared.
- **Probe state belongs to the observation adapter**: the asynchronous probe cache, connection
  identity, stale-result behavior, TTL, close cancellation, and host retention are observation
  mechanics rather than task meanings. `internal/tasks` reads only the current probe result when it
  derives availability and actions.
- **The shared execution pool is not owned by the observer**: entry-side composition creates one
  pool for all host consumers and injects it into hostlink. Probe cancellation and joining are
  separate port operations so the service can cancel probes, close only a transitional pool it
  created itself, and then join probe goroutines. Neither operation closes connections other
  consumers still use; an injected shared pool remains its caller's responsibility.
- **Production composition is explicit**: the API and host-agent entry points construct hostlink
  and inject it into `tasks.Service`. The service's nil-observer fallback remains only as a
  transitional test assembly because many task, API, server, hostagent, and command tests construct
  services without an execution pool; removing it in this PR would require a broad mechanical test
  migration unrelated to observation behavior. It is expected to disappear with the stage-5
  application-layer split. `internal/hostagent`'s use of `tasks.LocalObservation` is likewise left
  for stage 5-3 because its protocol and rendering types are still task-core types.
- **Test ownership follows the boundary**: exact script composition, prefilter escaping, line-protocol
  parsing, probe parsing, and probe-cache lifecycle tests are in `hostlink`. Registry-wide contract
  tests and task-state/service integration tests remain in `internal/tasks` because they exercise
  task meaning across the public boundary rather than hostlink internals.

## Stage 5, third PR: task launch and resume move into application use cases (2026-12-22)

The third stage-5 PR creates `internal/app` and moves the task launch and resume use cases there:
request validation, session and tmux-name validation, fixed-script composition, launch refusal
semantics, resume serialization, CLI-probe refusal, observation invalidation, and the deferred-label
handoff. `internal/tasks` keeps task-state derivation, availability, actions, summaries, and the
transitional compatibility facade. Host-visible tmux and agent command strings, tmux session names,
prompt transport, refusal codes and messages, resume preconditions, and error handling are unchanged.
Exact-script hashes pin the pre-move bytes for every integrated launch and resume, both in ordinary
builds and in the fixture-agent build.

- **Application composition owns the whole security boundary**: `LaunchComposer` validates the
  registered driver fragments once, composes one fixed script in registration order, validates every
  placeholder each time it fills that script, and reads only the script's fixed answer. The task
  core no longer owns a package-global launch plan or adapter translation layer. Because registry
  capabilities are already derived from the presence of driver ports, the composer validates the
  registrations themselves rather than comparing a second declaration list that cannot disagree.
- **Driver ports stay vendor-shaped and small**: `ports.LaunchDriver` and `ports.ResumeDriver`
  continue to own only agent-specific identity rules and fixed shell fragments. They do not know
  host execution, HTTP requests, tmux occupation, labels, or collection. This keeps vendor-specific
  command text in `internal/adapters/drivers` while `internal/app` remains vendor-neutral; vendorlint
  and the new depguard rule enforce both sides of that boundary.
- **Execution receives an opaque script**: `ports.LaunchExecutor` accepts the composed script and
  host name rather than structured launch parameters. Script construction is the application's
  security invariant; the adapter's narrower job is transport, timeout, fixed `sh -s` invocation,
  and transport error shape. `internal/adapters/hostlink` implements that port over the shared
  `internal/hostexec` pool without inspecting or altering script bytes.
- **Host membership is a port, not config knowledge**: `ports.HostCatalog` exposes only
  `ValidateHost`. `hostexec.Pool` implements it from the same membership callback used for command
  connections, so the use case does not import SSH configuration or learn how hosts are dialed.
  Reading membership at request time preserves the existing behavior of picking up configuration
  edits without caching a second host list in the application.
- **Resume state uses a deliberately narrow read**: `ports.TaskResumeLookup` returns only the
  stopped task's working directory and whether the target tmux session is occupied. The application
  must recollect fresh state before trusting a session ID, but general task-state derivation has not
  moved yet. Widening the port to `tasks.Task` or `tasks.Snapshot` would couple the new application
  layer to the legacy core it is meant to replace; narrowing it makes the remaining dependency
  explicit and small enough to move in the next stage-5 PR.
- **Observation mutation is separate from observation reads**: a successful launch invalidates the
  host's previously published observation through `ports.ObservationInvalidator`. The application
  does not manipulate revision counters or the event publisher. The probe result and reprobe trigger
  stay in `ports.HostObserver`, preserving the rule that only a current, error-free probe that
  answered `missing` refuses locally; failed or stale probes remain optimistic and leave the host's
  own script to decide.
- **The temporary circular seam is composition-only**: production wiring constructs the task core
  and launcher at the API entry and connects them through a small link because the unmoved state
  derivation still lives in the core while the core's compatibility facade delegates launch back to
  the application. The link is filled before requests are served and carries only the two narrow
  ports. It is not a new runtime dependency of `internal/app` on `internal/tasks`; the application
  still sees only `internal/ports` interfaces.
- **Launch errors carry messages with their composer**: refusal messages are fixed per code, but
  they are now read from the composing instance instead of a package-global plan. This keeps the
  use case instance-scoped and testable with independent driver sets while preserving the exact
  operator-visible messages. Unknown host output still cannot become an error message.
- **Pending labels consume a narrow snapshot**: `app.PendingLabels` receives host collection status
  and `domain/agent.Placement` values rather than `tasks.Snapshot` and `tasks.Task`. The domain's
  `ClaimLabels` remains the sole claiming rule; the API translates the legacy snapshot at the
  boundary until state derivation moves. This keeps label lifecycle ownership in the application
  without importing the task core or duplicating vendor-specific session rules.
- **The import direction is linted**: depguard now restricts non-test `internal/ports` files to the
  standard library and `internal/domain`, and non-test `internal/app` files to those plus
  `internal/ports`. The rule is broader than this PR's immediate import graph but states the stage-5
  invariant directly, so a later use case cannot accidentally depend on adapters, the registry,
  `internal/tasks`, or the API.
- **A larger extraction was rejected**: moving resume-state derivation or the event publisher in the
  same PR would remove the temporary lookup and invalidation ports, but it would combine two
  behavior-critical ownership moves and exceed the reviewable size of this one. Keeping those ports
  narrow records the intended end state while leaving the next move small.

## Stage 5, fourth PR: the remaining task use cases move into the application (2026-12-22)

The fourth stage-5 PR moves the rest of the task-board use cases out of `internal/tasks`:
host-collection coordination, task identity/state/location derivation, unreadable-state
diagnostics, availability and per-task actions, `Input given` dismissal, task lookup, summary
planning/scheduling and persistence orchestration, and the host-agent observation rendering.
`internal/tasks` is now only the API-facing compatibility shell. Host-visible collection,
launch/resume, summary-log and tmux command strings are unchanged; the launch hashes from the
previous PR remain pinned, and summary log scripts now have pre-move hashes of their own, with
and without the fixture agent.

- **Values are domain, orchestration is application**: agent identity (`ID`, capabilities and
  `SessionKey`) and the observation values several consumers exchange (`Task`, `Location`,
  `LogVersion`, availability, unreadable-state diagnostics, host results, snapshots and the
  host-agent `Observation`) live in `internal/domain/agent`. They are the meanings and wire
  values of the model, not a workflow. The reducer's per-session input is renamed
  `SessionObservation` so `Observation` can name the immutable host-side observation the agent
  protocol carries. `Reduce`, the wait signature and label claiming were already pure domain
  rules and stay there. The task-list derivation stays in `internal/app`
  because it interprets a set of `ports.AgentRegistration` collection ports, resolves locations
  from panemux's own process observation, converts host timestamps at collection time, and
  applies cross-agent ordering and caps. Moving that assembly into the domain would make the
  domain know registrations and port-shaped vendor evidence; moving the reducer out of the
  domain would duplicate the one state-deciding rule. The boundary therefore follows the data
  flow: drivers read vendor formats into ports values, the domain decides agent meaning, and
  the application assembles one host's tasks.
- **Host execution is one behavioral port**: `ports.HostExecution` exposes running a fixed
  script, validating host membership, reconnecting, forgetting or retaining hosts, and closing.
  It does not expose connections, script composition, SSH configuration or host types.
  `internal/adapters/hostlink` adapts the shared `hostexec.Pool` to it, translating only the
  host-name representation. The port also carries the shared connecting/unknown-host and
  timed-run error shapes so the application does not import `hostexec`. Launch execution remains
  the narrower opaque-script port from the previous PR; summary transcript reads use the same
  generic host execution port as other fixed scripts rather than growing a summary-specific
  transport interface.
- **Registration matching is a ports helper only where it is consumed**: `ports.MatchBoard`
  decides Board process identity from registration values, preserving first-match and
  exclude-token semantics without importing the registry. A corresponding task matcher was
  deliberately dropped: vendor collection drivers already own interactive-process
  classification, so the extra helper had no production consumer and would have been a second
  place for vendor task rules.
- **Summary ownership is split the same way as collection**: each driver still owns its session
  ID rule, fixed log-reading script, excerpt builder, runner argv and versions behind
  `ports.SummarySource` and `ports.SummaryRunner`. The application owns registration matching,
  scheduling, cache keys, excerpt-hash reuse, concurrency, timeouts, persistence generations,
  retention and `tasks[].actions.summary`; `internal/adapters/store` continues to own only file
  mechanics. No host-visible script or summarizer version changed, so persisted summaries keep
  their prior identity.
- **`Input given` remains application state, not evidence mutation**: the application remembers
  answered wait signatures in memory and passes them as `Observation.Answered` to the domain
  reducer. It does not edit the host's collected permission records. Dismissal invalidates only
  the host the request names, with the legacy all-host invalidation retained when no host is
  supplied, because the event stream rather than the reducer owns publication.
- **The host agent consumes domain observations**: `internal/hostagent` no longer renders or
  encodes `tasks.LocalObservation`. Its server protocol carries `domain/agent` observations, and
  entry composition supplies a collector function. `app.LocalObservation` is only the immutable
  result of collecting once and rendering host-qualified snapshots without repeating shell
  execution; it retains the collection timestamp so the host-agent protocol reports truthful
  freshness. The resident agent still composes the same application service shape as the server,
  including a launcher it does not serve, rather than growing a second partial application
  assembly.
- **Composition is explicit and the fallback is gone**: `tasks.New` now requires the execution
  pool, host observer, launch use case and registrations, and panics on missing composition
  rather than constructing hidden adapters. Production composition lives at the API entry.
  Tests compose recording or real ports through small helpers in the package that owns the
  contract being tested; the broad mechanical test rewrite is separate from the behavior-preserving
  move. `internal/hostagent`, API and server tests no longer rely on the old nil fallback. The
  launch/service composition link remains explicit because a resume must read the service's fresh
  derivation while the service delegates launch and resume; it is a construction-time cycle inside
  the application composition, not an import cycle or a hidden fallback.
- **The compatibility shell is deliberately thin but not yet deleted**: it re-exports the domain
  observation names and application errors the API still uses, embeds `*app.Service` so the use
  cases delegate transparently, keeps record-type aliases, adapts the launch response's wire
  field names, and retains only `InspectGitContext` because that method still needs the shared
  execution pool's current connection. The unused `Task.WorkdirSession` convenience method did
  not move: the domain cannot import `internal/session`, while the key, PID and working directory
  it assembled remain unchanged on `Task`. Removing the shell's names and splitting the API
  handlers is the next stage-5 PR; deleting the shell now would mix that API migration with
  this use-case move.
- **A wider domain extraction was rejected**: task-list derivation, availability and summary
  scheduling could be forced into domain-shaped pure functions only by passing large parts of
  the registration and observer interfaces through new parameter types. That would move type
  noise rather than vendor knowledge and would make the domain depend on port orchestration in
  all but name. The smaller boundary keeps pure agent meaning in the domain and leaves the
  application replaceable through the existing ports.

## Stage 5, fifth PR: the API splits and the compatibility shell is deleted (2026-12-22)

The fifth and final stage-5 PR removes `internal/tasks` entirely and splits the API handler
file by resource. Stage 5's completion criteria are now met: the package is gone rather than
thinned, and the API reaches the layers below it only through the application, with `depguard`
enforcing the boundary.

- **The shell is deleted, not kept**: everything the shell still carried found a home that
  matches its responsibility. The re-exported names were already aliases, so the API and the
  host agent now use `internal/app`, `internal/ports` and `internal/domain/agent` directly.
  The record-type aliases moved with their consumers, and the launch response's wire field
  names (`id` where the application reports `task_id`) are translated in the API's launch
  handler, because the wire contract is a transport concern. The characterization tables moved
  verbatim into `internal/app`'s public test, so the behavior they pin is unchanged.
- **`InspectGitContext` is an injected port, not a relocated method**: reading Git metadata over
  a host's already-open collection connection needs the shared execution pool, an adapter-side
  concern the application must not know. The API declares the narrow `GitContextInspector`
  interface it consumes; `internal/adapters/hostlink` implements it, and composition injects
  it. The API's `TaskApplication` type is the transport entry's boundary — the embedded
  application service plus that one transport-specific capability — not a new use-case layer.
- **Composition moved from the API entry to the server**: `internal/server`'s task composition
  file wires the shared host execution pool, the hostlink observer and Git inspector, the
  launcher, the record and summary stores, and the registrations, and hands the assembled
  application to the API. The circular resume/invalidation link documented in the third PR is
  now tied there. The API no longer constructs the objects it serves, which is what makes the
  depguard boundary meaningful: a transport that cannot import adapters cannot assemble them.
- **The API depguard rule names what is not yet separated**: the API may import the
  application, the domain, the ports, and the HTTP-adjacent packages it still owns composition
  for (`session`, `config`, `hostexec` and the others listed in `.golangci.yml`); adapters,
  the registry catalog and any revived `internal/tasks` are forbidden. The list is deliberately
  permissive about the unseparated packages and strict about the layering that stage 5
  established; narrowing it further is later-stage work.
- **The handler split is a move, not a redesign**: the monolithic handler file became
  per-resource files (`sessions`, `ssh_config`, `ssh_connections`, `preview`, `tasks` and its
  launch/input/records/summary/attach satellites, `workspaces`, `auth` and the rest), with the
  route table naming the same routes. No route, response shape, status code, error body or
  request-guard behavior changed; the API contract fixtures and the characterization tests pass
  unmodified. Splitting and migrating were deliberately separate commits so the behavioral diff
  never hides inside the file move.

## Pane working-directory resolution moves behind driver ports (2026-12-22)

After stage 5, pane working-directory resolution was the remaining vendor-specific pipeline in
`internal/session`: the package knew Claude's state files and transcript layout, Codex's rollout
records, and Devin CLI's lock/database lookup, with vendorlint inventorying those names as
exceptions. That shape also assumed the evidence looked like one of those three vendors. A driver
whose session identity is found through open files and whose working directory lives in a different
database could not fit without adding another vendor branch to `internal/session`.

Resolution now follows the same registration boundary as collection, launch, resume and summary.
A driver that declares `workdir` registers a `ports.WorkdirResolver`: `Locate` finds the session a
PID belongs to, and `Workdirs` returns the session's working directories in the driver's priority
order. `internal/session` keeps only host access and dispatch. It implements `ports.WorkdirHost`
for local and SSH hosts and passes that port to the resolver; the registration carries plain host
and agent identity strings so neither side imports the registry.

- **The host port is generic, not vendor-shaped**: it reads process-state files, lists files,
  scans lazily for a file one level below a home-relative root, reads cached logs through a
  fingerprint, lists open files and process edges, reads single files, checks existence, and runs
  a read-only SQLite scalar. It does not know what an agent, transcript, rollout, lock, session ID,
  or working directory is. Drivers own all byte formats and path meanings. This is the narrowest
  boundary that supports the existing three drivers while leaving room for an agent whose evidence
  is held in a different file or database shape. Review of the agy driver added one generic
  operation, `OpenHomeFiles`: hosts return root-relative open-file evidence only after canonical
  home anchoring, with startup-synchronized NUL-framed remote records, lsof printable escapes
  decoded, and control-bearing paths discarded, because raw newline output made home-shaped paths
  forgeable.
- **Paths are opaque values**: `ports.WorkdirPath` is absolute or home-relative and offers only
  slash-semantics joining. The host implementation owns local path joining and remote shell
  quoting. Drivers therefore cannot accidentally concatenate unquoted remote paths, while the port
  still avoids exposing home-directory expansion or transport details.
- **Caching stays with the host**: log fingerprinting and positive/negative remote probe caching
  are properties of the transport and filesystem, not of a vendor parser. `ports.WorkdirLogRead`
  carries a driver-owned parse function and cache namespace; parse code never becomes executable
  text sent to a host. Keeping cache keys beneath the generic host implementation preserves the
  previous cache behavior without letting one driver's entries collide with another's.
- **The home-subdirectory scan is lazy**: Claude's missing-transcript fallback may require an
  expensive scan or remote probe, but a driver must be able to try the derived directory first.
  `HomeSubdirFileDirs` therefore yields candidates rather than returning a precomputed list. The
  host can avoid the probe when the first candidate answers, preserving both the old scan order and
  the negative-answer cache.
- **SQLite is a scalar read, not a database schema port**: `SQLiteScalar` is enough for the local
  Devin lookup and remains small enough for another fixed read-only lookup. The query is fixed
  driver-owned SQL passed as one argument, never a shell fragment composed by the host. The port
  does not expose general SQL execution or rows, because pane metadata needs one scalar and a wider
  database interface would invite arbitrary queries.
- **One escape hatch is deliberate**: the remote Devin lookup walks the process tree, scans lock
  files, reads the matching lock, and queries SQLite in one fixed script. Decomposing it into the
  generic operations would multiply SSH round trips, change the host-visible command, and make the
  answer less atomic. `ports.WorkdirScriptRunner` is therefore separate from `WorkdirHost` and is
  implemented only by the remote host. Drivers may pass only fixed read-only scripts after reducing
  variable input to validated or numeric values. The local host does not implement it, so portable
  resolution still uses the decomposed generic operations there.
- **Registrations are the compatibility contract**: `ports.AgentRegistration` carries both the
  `workdir` declaration and the optional resolver. Registry construction panics when one exists
  without the other, and the fixture-agent contract test keeps the declaration in step with every
  shipped driver. `internal/session` no longer contains vendor identifiers, so the session entries
  left the vendorlint inventory instead of gaining a more precise exception.
- **A broad host-execution port was rejected**: exposing arbitrary file paths plus arbitrary shell
  execution as the primary interface would have made every driver a remote-command author and moved
  shell-injection review into every vendor package. The generic operations keep command construction
  in `internal/session`, where the existing path validation and quoting are already owned.
- **A Claude-shaped parser port was rejected as insufficient**: the prior optional state parser
  helped only when the first step was parsing `~/.claude/sessions`. It could not express Codex's
  open-file lookup, Devin CLI's process-descendant lock matching, or a future database-first agent
  without extra vendor branches. Moving the whole resolver behind the driver boundary is larger,
  but it is the smallest shape that does not encode one vendor's evidence model in the port.
- **Host-visible behavior is pinned rather than redesigned**: remote command templates, their
  quoting, scan order, cache lifetimes, error propagation, local SQLite argv, and result ordering
  remain the same. Tests compare the command strings before and after the move and exercise real
  driver resolvers against a generic fake host; the refactor is a relocation of ownership, not a
  change to pane metadata behavior.

## Agent Board transport types move into registrations (2026-12-23)

Agent Board's agmsg transport type is now part of the driver's Board registration instead of a
parallel adapter-side list. `ports.BoardProcessRule.AgmsgType` carries the value beside the process
patterns; Claude carries `claude-code`, and the other current board agents carry the same type names
they had before. This lets a new agent be added without an exception in the adapter or vendorlint.

- **The type belongs to the Board rule, not the whole registration**: only an agent detectable by Agent Board needs one. The fixture agent still declares no Board rule and therefore has no transport
  type. The value does not participate in process matching, so changing it cannot change which
  process is detected.
- **Composition passes registrations to the adapter**: `cmd/panemux` passes
  `agent.Registrations()` to `internal/agmsg`'s validation. The adapter does not import
  `internal/agent`, because the registry imports the driver catalog and would pull composition back
  into the adapter — the same boundary hostlink already follows. `internal/ports` remains limited to
  the standard library and domain values, and the type-shape check uses `ports.ValidAgentID`.
- **Keeping `agent.All()` was rejected**: a registry `Definition` is public detection and capability
  data, not the driver registration itself. Either extending it with a transport-only field or
  keeping a second adapter list would preserve the coupling this change removes. Passing the
  existing registrations avoids a new parallel declaration and makes a missing or duplicate type
  impossible to hide behind registry shape.
- **The behavior is unchanged**: no host-visible command, process rule, relay write, or agmsg
  invocation changed. The exact current type names are pinned by contract tests in ordinary and
  fixture-agent builds. Validation remains startup enforcement: `cmd/panemux` performs it during
  package initialization, before flag handling, session startup, or task composition. Placing the
  call at that composition root keeps `internal/agmsg` independent of `internal/agent` without
  making the registry depend on the messaging adapter.

## The event stream moves to `/ws/events` (2026-12-24)

Stage 6 begins by moving the existing task-event publisher into the domain and giving the stream
its canonical event-service path. This supersedes the earlier stage-4 decision to keep only
`/ws/tasks/events`: that decision predated the stage-6 plan to gather task and non-task changes on
one event stream. The move is deliberately narrower than the finished EventBus.

- **`internal/taskevents` is now `internal/domain/events`**: the publisher, frame model, epoch/seq
  ordering, snapshot-on-subscribe behavior, and unsigned wait IDs moved without a behavioral
  redesign. It already consumes reducer-derived task state: `internal/app` turns host evidence into
  agent state through `domain/agent.Reduce`, and the event model publishes changes in the resulting
  running-task views. No new frame envelope was added in this step; epoch and seq remain the
  stream positions a receiver uses. The plan's rejection of per-agent versions for stale-action
  `409`s is unchanged.
- **The wire contract did not change**: frames, fields, schemas, and the API contract fixture keep
  the same shape. The fixture capture now dials the canonical path, while the old contract fixture
  itself did not need regeneration because no wire bytes changed.
- **`GET /ws/events` is canonical and `GET /ws/tasks/events` is an alias**: both paths reach the
  same handler so existing clients and tests remain compatible. The frontend uses the canonical
  path. Terminal sessions use the collision-free `GET /ws/terminal/{sessionID}` path, with
  `GET /ws/{sessionID}` kept as their compatibility alias, so `events` remains a valid pane ID.
  The legacy alias cannot carry that one ID because the exact `/ws/events` route wins there; this
  is the explicit compatibility tradeoff, while existing configurations load and the frontend
  reaches their terminal through the canonical terminal path. A pane named `tasks` still cannot
  capture either event route because the event alias has two path segments.
- **Recovery remains snapshot-based**: the server retains no replay history. A reconnect discards
  incomplete receiver state and applies the first fresh snapshot. The browser's first retry is two
  seconds after the close, so when the server is reachable the latest epoch/seq state is restored
  within the required three seconds; later retries continue with the existing uncapped backoff.
- **Touch-topic narrowing is not part of this step**: `touch` still carries only `tasks` and
  `sessions`, and Git, availability, and host-tool changes are not eventized here. Those are the
  second stage-6 PR's scope.

## Availability changes join the event stream (2026-12-25)

The second stage-6 PR is narrowed to agent availability. Git context keeps its existing stale-while-revalidate touch
because deciding what counts as a Git change is separate design work, and host-tool state remains on its REST reads
until the following PR. Availability is the first derived value carried as data rather than announced as a `touch`.

- **Frames carry the server's whole answer**: an `availability` frame names one host and replaces that host's
  complete collect/launch/resume answer; a snapshot carries the newest answer for every host that has one. The API
  recomputes the answer through the same application method `GET /api/tasks` uses whenever a full collection or
  probe finishes, and the event model publishes only when it differs. This costs one host-sized frame but keeps the
  stream and REST unable to drift apart.
- **Client recomputation was rejected**: the browser could combine a probe result with each stopped task's session
  shape, but `session_info_missing` is task-specific rather than probe-specific and duplicating that composition
  beside the server would invite exactly the drift the events are meant to remove. The dashboard therefore overlays
  the server-computed availability on probe-derived `resume` actions and never overwrites a `session_info_missing`
  answer.
- **Availability is no longer a task-list touch**: a finished probe used to touch `tasks`, making every tab ask
  every host for a full collection. The replacement value is already in the frame, so the receiver applies it in its
  store and touches no topic. This removes the availability polling/touch fallback while leaving record, summary,
  Board, layout, Git, and host-tool behavior unchanged.
- **The value survives stream downtime in the model**: observation may stop when the last consumer leaves, but the
  event model retains the newest availability with tasks, epoch, sequence, and unsigned wait IDs. A reconnecting
  subscriber receives those values in its first snapshot, preserving the three-second recovery rule without a probe
  burst.

## Workspace tool execution leaves the API (2026-12-26)

The API transport no longer starts `git`, `gh`, or VS Code itself. The panemux host's workspace
tool capability is a `ports.LocalWorkspaceTools` contract implemented by
`internal/adapters/localtools`, and server composition injects that adapter into the API handler.
The constructor requires the port rather than relying on a post-construction setter, so a partial
custom composition fails immediately instead of crashing in a request loader. The same port owns
host-local workspace directory reads so the transport needs no direct `os` filesystem capability.
The behavior contract is unchanged: Git execution uses the same validated working directory and
argument list, pull-request lookup keeps the same timeout, repository override, remote-shape rule,
and unknown-field fallback, and editor launch keeps the same discovery order and detached process.

- **The capability is a port, not an application use case**: the task application owns dashboard
  task semantics, while these operations are transport-triggered workspace utilities whose
  implementation is host-local process execution. Putting them behind a port still satisfies the
  layering rule because the API knows only data and capability, never `os/exec` or the adapter.
- **The adapter owns process mechanics**: `internal/adapters/localtools` resolves binaries, builds
  discrete argv, applies timeouts, sets the validated local working directory, and starts the
  editor detached. No shell string is constructed. Moving this code does not change remote Git
  inspection, which remains a session capability.
- **The error model stays shared through ports**: `GitContextError` and its cause classification
  moved beside the port because API and session callers both consume those values. The session
  package keeps aliases for its existing capability surface rather than creating a second error
  vocabulary.
- **depguard and forbidigo make the boundary executable**: non-test API files cannot import
  adapters, `os`, `syscall`, or `os/exec`; depguard therefore closes both the direct import and
  the `os.StartProcess`/`syscall.ForkExec`/`syscall.Exec` bypass at the transport boundary.
  forbidigo also rejects those process-spawning symbols repository-wide, and a full-lint fixture
  proves the rejection. Test files may still create fake executables because they verify process
  behavior rather than serving production requests.
- **`internal/hostagent/cli.go` is panemux-agent's composition root**: `cmd/panemux-agent` is only
  the binary entry point, while the command implementation composes the observation application,
  hostlink adapter, session validation, and hostagent server. Treating that one file as the
  composition point follows the same pattern as `internal/server` for the main server. Moving the
  wiring to the command package would relocate composition-only imports without removing any
  dependency or changing the runtime boundary. Because `cli.go` is already the command
  implementation, file-scoped enforcement gives the same protection without another indirection.
  The boundary is explicit in depguard: every other
  non-test hostagent file is runtime machinery limited to domain/registry vocabulary and host
  execution machinery, while `cli.go` alone may import the application, session, hostlink, and
  ports needed for composition. Runtime files therefore cannot acquire use-case or adapter
  dependencies incidentally.

## Pane agent observation and preview/URL behavior leave terminal sessions (2026-12-27)

The driver-port split removed vendor file formats from `internal/session`, but the terminal layer
still chose interactive-agent processes, dispatched their registrations, owned the generic
process-tree fallback, installed the browser-open shim, and implemented the split preview's SSH
connection. Those are adjacent-layer decisions, not terminal mechanics. They now sit beside their
owners while `internal/session` keeps process/PTY/tmux/SSH lifecycle and neutral host evidence.

- **Pane agent interpretation is an adapter, not a driver**: `internal/adapters/paneagents`
  implements `ports.ActiveWorkdirResolver`. A driver owns one vendor's session evidence, but no
  driver owns the cross-vendor questions "which process in this pane is the agent" and "what
  generic descendant-CWD fallback applies when session evidence yields nothing". Entry composition
  injects the registry matcher and the ordered registrations, so the adapter itself imports only
  the standard library and `internal/ports`.
- **The terminal layer publishes a neutral observation**: `ports.ActiveWorkdirObservation` carries
  process rows, root PID, host access, process-CWD lookup and the pane base directory. tmux-local
  lookup keeps the base directory lazy through `BaseCWDOf`, preserving the previous ordering in
  which an inactive pane does not pay for that terminal operation. Session code no longer imports
  the agent registry, knows a vendor name, or interprets a transcript.
- **Caching stays with transport; meaning stays with drivers**: the former agent-log cache is now
  the session host's generic file-read fingerprint cache. Claude transcript discovery and parsing
  remain in Claude's driver, while the SSH/local host implementations keep quoting, validation,
  fingerprinting and negative-probe caching. This preserves cache behavior without calling a
  transport cache agent knowledge.
- **Browser-open policy belongs with preview/URL behavior**: the fixed shim and its environment
  snippets live in `internal/preview/urlopen`. Sessions consume only `ports.PaneEnvironment`,
  so terminal startup can install opaque environment changes without knowing what a browser or URL
  is. The shim script, OSC identifier, fallback behavior, tmux passthrough setup and failure
  tolerance are unchanged.
- **Preview owns its SSH connection**: `internal/preview` owns `PreviewConn`, its SFTP lifecycle,
  loopback dialing, keepalive and last-read tracking. It deliberately uses the terminal layer's
  exported SSH configuration/dialing seam (`session.SSHConfig` and `session.DialSSHClient`) rather
  than duplicating authentication, ProxyJump, known-hosts or bounded-dial behavior; it does not use
  unexported session state.
- **The dependency direction is executable**: depguard forbids terminal-session production files
  from importing the registry catalog, agent adapters, drivers, or preview/URL packages. In the
  other direction, pane-agent observation may depend only on the standard library and ports, while
  preview/URL code may use the terminal layer's public seam plus its own utility dependencies and
  may not import the registry, drivers, adapters, or transport entries. The fixture suite proves
  that violating imports fail in both fixture-tag build selections.
- **Behavior is pinned rather than redesigned**: process selection, session-evidence precedence,
  fallback ordering, lazy tmux base-CWD lookup, cache keys and lifetimes, remote command bytes,
  shim installation bytes and environment variables, preview connection lifecycle, and security
  validation remain the same. Existing tests moved with the code where they tested the moved unit;
  session-level integration tests remain in place because they pin the host-visible behavior.
  `internal/adapters/paneagents` is in both the coverage and mutation scopes.

## UI-less cross-host messaging (2026-12-28)

The stage-8.5 boundary makes `internal/board` and `internal/agmsg` transport machinery only. The
relay no longer owns a UI projection, interprets message bodies, watches pane processes, or keeps
task observation alive. When `agent_board.enabled` is true, `cmd/panemux` composes it once and runs
it for the server lifetime; when disabled it is not composed. Browser stream/REST consumption and
task observation therefore remain independent of messaging delivery.

- **Deleted as unused UI state**: `BoardCache`, message/status snapshots, epochs, status-row parsing,
  participation snapshots/probing, and the bootstrap watcher. Their only production consumer was the
  removed Agent Board UI. Removing the watcher also removed the need for host-observation generations
  and deferred observation commits, so task observation is again consumer-driven rather than kept
  alive for the relay.
- **`Relay.Broadcast` is deleted** after checking that every remaining caller is a test. A send
  operation without a production caller is not part of the component's public API; when a later
  diagnostics/send stage needs one, it must add that entry point back together with the own-send
  ledger's record-on-send/forget-on-failure integration. The ledger itself and its model-checked
  behavior stay unchanged because this stage is required not to alter relay, ledger, or cursor
  behavior. No subscription, delivery-status, or HTTP messaging API is added before its caller
  arrives; that API is deliberately left to the diagnostics/send stage that will use it.
- **Board process evidence stays out of this stage's deletion scope**: `BoardAgents`, Board process
  rules, and the registry `board` capability are part of the component-③ observation/registry
  inventory rather than the relay's public API. Messaging no longer consumes them, and this stage
  does not pretend otherwise; whether that evidence should gain a consumer or be deleted is left to
  the observation/registry stage instead of coupling it to the messaging boundary.
- **Component ① is host connectivity**: `internal/host` (host identity and binding),
  `internal/hostexec` (shared execution/dialing), and `internal/hosttools` (tool update leases and
  revisions). These are runtime connectivity machinery rather than UI, configuration, session, or
  agent-registry knowledge.
- **Low-level helpers are narrow platform seams**: `internal/fileops` (atomic writes),
  `internal/homedir` (home-directory indirection), and `internal/cachedir` (cache-directory
  indirection). They carry no component policy.
- **The messaging dependency rule is asymmetric**: `internal/agmsg` may implement
  `internal/board`'s `MessageClient` port, while `internal/board` must not know the script adapter.
  Both may use component ① and the low-level helpers; neither may import `internal/ports`,
  configuration, sessions, transports, or the agent registry. The registration-carried agmsg type
  names were deleted rather than moved: after participation removal no production caller read them,
  and validating unused data only preserved the boundary violation in another place. Depguard
  enforces the result.
- **The relay stays in-process** as planned. Its boundary is narrow enough to move to another
  process later, but SSH reachability still makes the panemux server the only host that can poll
  every other host, so no extra resident process is introduced.

## Connection-lifetime SSH resolution and retryable relay state (2026-12-29)

PR #671's endpoint tracking originally tried to notice `~/.ssh/config` target edits with a shallow
hostname/user/port tracker and forget the pooled connection when that tuple changed. Duplicate
`Host` blocks made that tracker disagree with the real resolver: resolution uses the first matching
block while the map-shaped tracker kept the last. Rather than grow a second approximation of
OpenSSH configuration semantics, the relay no longer tracks `~/.ssh/config` revisions at all.

- **SSH resolution belongs to dialing.** A shared command connection is resolved when it is dialed
  and then keeps that destination for its lifetime, matching the connection-sharing model OpenSSH
  uses for ControlMaster: configuration is consulted for a new master connection, while later users
  of the master do not re-resolve it. When panemux's connection drops, is forgotten or reconnected,
  or the process restarts, the new dial resolves `ssh_connections` and `~/.ssh/config` again.
  Host edits made through panemux's own UI/API still use their existing explicit invalidation path;
  this decision only removes the relay's separate shallow file tracking.
- **Endpoint identity is unchanged.** Cursor ownership still comes from the verified final host key
  plus the login user, never from the alias, shallow network target, credentials, or proxy route.
  Until a handshake confirms that identity the endpoint is not polled, and cursor-carrying execution
  remains bound to the identity of the connection it uses.
- **Rejected: duplicate OpenSSH resolution in the relay.** Matching duplicate `Host` behavior would
  require the tracker to share exact first-value/merge semantics, and still invite the next mismatch
  around the parts of ssh_config panemux deliberately does not implement. File fingerprinting also
  made every routing snapshot responsible for a problem that only dialing can answer correctly.
- **Tradeoff:** if the operator edits `~/.ssh/config` externally on the panemux host, an already
  established shared command connection does not move to the new target. The edit takes effect when
  that connection is redialed after a failure, explicit forget/reconnect, or restart. This is
  deliberate: it avoids pretending panemux can safely reinterpret a live connection as a different
  endpoint, at the cost of requiring a reconnect for the new file resolution.
- **First-read page size is not a loss boundary.** The initial version of this decision treated the
  backfill and steady-state limits as windows and kept best-effort forwarding after admission. The
  acknowledged-delivery decision below supersedes that part: the renamed `BackfillPageSize` and
  `PollPageSize` only bound one backward-pagination read, and a paused destination retains rows
  already read instead of making the relay reread a moving window.
- **Legacy cursor adoption is durable or dirty.** Once a pre-endpoint cursor is adopted in memory,
  failure to persist that ownership leaves the cursor state dirty. Every later poll retries the write,
  including a quiet poll with no rows, until persistence is acknowledged; only then does the relay
  return to its normal write-only-on-change behavior.


## Acknowledged cross-host relay delivery (2026-12-29)

The follow-up to PR #671 changes relay delivery from UDP-like best effort to TCP-like acknowledged
transport. Two review findings motivated the resource and read-shape parts: a paused destination
made every poll reread the whole backfill window (losing rows as that window slid), and a blocked
cursor write could park another poll goroutine on every tick.

- **The cursor is an acknowledgment.** A source cursor advances only after the destination write
  succeeds or the row becomes terminally complete. The cursor write is attempted before the next
  row is sent, and a failed write is retried before any later read or delivery. This makes the
  durable position mean "everything before here was written or deliberately completed", not merely
  "these rows were read".
- **Count limits are page sizes, not loss budgets.** agmsg exposes backward pagination through
  `--before-id` but no forward cursor, so the relay walks pages back to its cursor instead of
  dropping rows outside one newest window. Measurements from the real board workload were small —
  one team had 365 messages over 9.5 days, at most 18 messages in one hour, and a largest body of
  584 bytes — so the former 200/1000 row limits were never needed as performance protection. They
  remain only as `PollPageSize`/`BackfillPageSize` SSH/script round-trip sizes.
- **Ordering follows the acknowledgment shape.** Messages from one sender must arrive in send order.
  Since agmsg offers one source cursor rather than per-row acknowledgments, the implementation uses
  stricter source-order processing: a failed row blocks every later row already read from that
  source. That head-of-line cost is deliberate; letting unrelated rows overtake would still leave
  their acknowledgments stuck behind the failed row and would widen duplication after a restart.
- **Loss is explicit.** If pagination reaches the oldest available source row without finding the
  cursor, the relay stops that source with a possible-loss flag instead of silently skipping ahead
  or replaying the newest window. `Relay.DeliveryStatus` exposes per-destination pending count,
  oldest pending age, and that flag in process. No HTTP diagnostics endpoint is added before its
  stage-8.2 caller.
- **Failure is visible to the sender.** Unknown hosts and roster-unknown recipient names produce an
  immediate plain-text `_system` non-delivery notice and complete the row. A continuously failing
  destination produces one ten-minute "still undelivered" notice and a 24-hour final notice before
  the row completes. `_system` notices are terminal and never relayed, preventing loops. Destination
  roster reads are cached only within one already read batch; an unreadable roster is an
  unreachable destination, not proof of an unknown name. The precheck is necessary because the
  `send.sh --force` needed for `_system` and qualified remote senders bypasses agmsg's own recipient
  membership validation as well.
- **Ticks are serialized.** Hosts inside one pass still run concurrently, but a pass is synchronous
  and a tick arriving while it runs coalesces through `time.Ticker`'s normal single pending value.
  This removes the parked-goroutine accumulation without making one slow host exclude healthy hosts
  from its own pass.
- **Deduplication remains impossible to complete with the current agmsg write contract.** `send.sh`
  has no idempotency key and the destination-side read schema has no sender-connection plus
  source-message-ID field the relay could use as a deduplication key. The accepted residual window
  is a crash after a successful send but before the cursor write reaches disk; because sends and
  cursor writes are row-at-a-time, only that row can duplicate. Failure timers and the warning-sent
  bit are in-memory retry state, so a restart can repeat the ten-minute notice even though the row
  itself is not lost. A row queued behind a failed earlier row has not been attempted, so its own
  failure timer starts when it reaches the front.

## Agent-assisted idempotent relay writes (2026-12-29)

The PR #672 review follow-up supersedes the previous decision's in-memory failure-timing and
"deduplication remains impossible" conclusions. It keeps the acknowledged cursor and head-of-line
ordering decisions unchanged.

- **Remote writes move into the destination agent.** A direct SSH `send.sh` execution cannot tell
  whether an error happened before or after agmsg committed the row. Production writes to SSH
  destinations therefore use panemux-agent protocol v3's fixed `write` operation; writes addressed
  to the relay host itself remain direct local writes. A destination with no panemux-agent is an
  incorrect destination and receives an immediate non-delivery notice. This deliberately refuses
  cross-host delivery to that deployment shape rather than silently keeping the old ambiguous write
  path. An installed but unreachable agent is different: it remains retryable under the ten-minute
  warning and 24-hour final-notice policy.
- **The write ID names the source stream position.** It is `{source endpoint, team, source row ID}`;
  the request separately carries the destination `team/from/to/body` tuple. agmsg row IDs are
  opaque equality-only values, so the design does not use numeric ordering or a "this ID or lower"
  comparison. Source endpoints are already distinct when SSH host-key/user identity changes, which
  prevents one endpoint's IDs from being interpreted in another store.
- **Destination mutations are bound to the confirmed endpoint.** An `ssh_connections` key is only the
  current route, not proof of which agmsg store a pooled connection reaches. The roster-confirmed
  endpoint identity therefore travels with the write through agent startup/input execution and the
  direct-streamlocal dial. If the pool selects a replacement connection with another identity, the
  write is rejected before command or request bytes reach it and remains retryable. This rejects the
  cheaper alias-only binding because it could apply one endpoint's cursor, roster answer, or write to
  another store after repointing.
- **The dedupe bound comes from acknowledgment ordering, not a guessed cache size.** The relay is
  head-of-line for one source endpoint/team. After a write is acknowledged it marks the row's
  receive position advanced in memory and persists that position before popping the row or starting
  the next row. A restart can therefore replay only the head row, and an uncertain write can involve
  only that same row. The agent's durable state is exactly the newest completed write plus at most
  one unresolved intent per `(source endpoint, team)`. A fixed 128-like cache would be both larger
  than necessary and still unable to prove correctness.
- **Crash recovery records intent before commitment.** The agent captures the newest destination row
  as a baseline, persists the intent, then invokes agmsg. A retry after a lost response scans public
  destination history backward in pages of 200 rows to that baseline. An exact
  `team/from/to/body` match is treated as the committed write; otherwise the agent sends. The recorded
  and compared body is the transport's canonical form — every trailing LF removed, with CR, trailing
  spaces, leading LF, and embedded LF unchanged — because comparing the pre-normalization input would
  duplicate an ordinary committed body ending in a newline. Completion is persisted before success is
  returned. If completion persistence itself fails, the unresolved intent remains and the next retry
  verifies again.
- **The exact-tuple limitation is narrow but real.** agmsg exposes no idempotency key, so exact
  tuple equality cannot distinguish the original write from an identical independent write. Production
  panemux qualifies forwarded senders as `alice@hostA` only in the relay, and one agent serializes
  writes. The collision therefore requires another independent writer using the same qualified
  sender name, team, recipient, and body concurrently — for example a second panemux relay pointed
  at the same destination. That case can suppress a write incorrectly; same-user writers are already
  inside agmsg's trust boundary. This is accepted rather than pretending agmsg exposes a stronger
  key.
- **Notices are writes too.** A delivery notice going back to a remote source host uses the same
  agent path. It uses synthetic source stream `relay-notice:<source endpoint>` and row IDs prefixed
  with `incorrect`, `warning`, or `final`, so retrying a notice is idempotent without letting the
  warning consume the final notice's write ID.
- **Write dedupe state is durable user state, not runtime state.** `XDG_RUNTIME_DIR` is correct for
  the rendezvous socket but explicitly may not survive a reboot or full logout/login cycle. The
  intent/completion record therefore lives at `$XDG_STATE_HOME/panemux/agent/board-writes.json`,
  falling back to `~/.local/state/panemux/agent/board-writes.json` when `XDG_STATE_HOME` is unset and
  rejecting relative state/home directories. `internal/homedir` remains the testable home seam and
  `internal/fileops` keeps the mode-0600 write atomic. Cache locations were rejected because operators
  and system cleaners may delete them without considering the data lost; that deletion would erase the
  only evidence preventing a duplicate retry.
- **Retry metadata is durable and roster answers are endpoint-scoped.** Failure start time and the
  warning-sent bit persist beside the endpoint cursor so restart does not restart the ten-minute or
  24-hour clock. Destination roster cache entries key by confirmed endpoint identity, so replacing
  the SSH endpoint cannot reuse membership evidence from the old store. Delivery-status pending
  counts attribute rows to their actual source host.
