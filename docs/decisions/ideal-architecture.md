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
| 3 | Stale actions are refused and the agent-to-pane binding has one definition; already true, so no code change ([decision](#stale-actions-and-the-pane-binding-2026-12-10)) | Nothing |
| 4 | The authenticated event stream announces every other change as a `touch` frame, and screens read again on it | The browser's periodic task, board and session reads |
| 5 | The task dashboard gains an Attention queue above its host groups and becomes the fleet view | Nothing (the dashboard is the fleet view) |
| 6 | The local host and each `panemux-agent` run the collector script only when an agent process or a file it writes changed | The script run every 5 seconds while nothing changes |
| 7 | Dependency direction is checked by lint | Layering kept only by review |

Related issues: requiring the token everywhere (scope B) is stage 1, because it closes an open hole
and later stages add routes. The collector's CPU cost (#595) is cut by stage 6 for the local host
and for hosts running `panemux-agent` whenever nothing an agent writes changes; while an agent
works, and on hosts observed only through exec, the script still runs every cycle.
The intermittent keepalive test (#599) is unrelated and stays outside this plan.

## Every route authenticated, one-time login URLs (2026-12-09)

The loopback Host restriction stops DNS rebinding only on loopback binds and stops nothing from
another local user or process; the terminal routes were unauthenticated. Now every `/api` and `/ws`
path requires the token, enforced once on the root router so a route added later cannot be missed
([authentication](../security/auth.md#every-api-and-websocket-requires-the-token)).

- **A login URL, not a bootstrap route.** The former `GET /api/session-token` handed the token to
  any loopback caller, including another OS user on the same machine. A browser now receives the
  token through a 60-second, single-use code in the URL fragment, minted in-process by `--open` or
  by `panemux login-url`, which must already hold the token to ask for a code. The fragment never
  reaches a server or proxy log.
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
- **Task-to-pane matching is one pure function** (`findTaskPane`) that every surface calls, so the
  screens cannot disagree. Running it on the server would need the event stream to republish on
  every layout change and would lose the immediate match for a pane the browser has just created.

## One event stream, no browser timers (2026-12-10)

The browser read the task list every 10 seconds, the Agent Board every 5 and the sessions overview
every 10, each on its own timer, while the task event stream already reached every tab. The stream
now also carries `touch` frames that name what changed outside task observation (`tasks`, `board`,
`sessions`), and each screen reads its REST resource again when its topic is touched
([touch frames](../backend/tasks/events.md#touch-frames)).

- **Announce, then read; do not copy every payload into the stream.** Records, summaries, Git
  context and board messages keep their REST shapes, schemas and contract fixtures. Moving each into
  the stream would duplicate those contracts for no fresher data, since a touch arrives as soon as
  the change does.
- **Mutations are announced by one middleware on the route table**, from the request path, after a
  successful response. A per-handler call would be missed by the next route.
- **A changed task does not re-read the task list.** The dashboard already overlays live state from
  the stream, and a list read asks every host for a full collection; only tasks arriving or leaving
  touch the list.
- **Pane session state is compared in memory once a second** on the server. Sessions report state
  only when asked, and adding a change callback to every session type would touch all four
  implementations for the same result. Nothing runs on a host.
- **The stream keeps its path** `/ws/tasks/events`. Renaming it to `/ws/events` would change the
  route table, the API, the frontend and every document for a name.
- **No diagnostics endpoint yet.** Before host-side change detection there is little to report
  beyond what the host status already shows ([stage 6](#change-gated-collection-instead-of-a-host-side-re-implementation-2026-12-10)).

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

## Change-gated collection instead of a host-side re-implementation (2026-12-10)

The target design replaced the 5-second collector script in `panemux-agent` with file-change
notifications (kqueue, inotify) and in-process readers of every vendor's state files, compared in a
shadow mode against the script until they agreed. The cost it addressed is real: one live run of the
script takes about 0.7 s of CPU on a busy macOS host (#595), mostly in starting `lsof`, `sqlite3` and
other programs per agent.

The gate keeps the script and decides only whether to run it (see
[change-gated local collection](../backend/tasks/collection.md#change-gated-local-collection)):

- **Same answer by construction.** The output is a function of the agents' processes and the files
  they write; while those are unchanged the previous output is the answer. A re-implementation
  would need a shadow comparison precisely because it could disagree; the gate cannot disagree
  with the script, only be late, and a `30 s` ceiling bounds that.
- **One look costs about 0.3 ms** of wall time with 1,100 processes on the measuring Mac (a
  process-table read through `sysctl`, a command-line read only for processes not seen before, and a
  few `stat` calls), against about 700 ms of CPU for the script it skips.
- **Vendor knowledge stays in the collect adapters**, which now also name what they read
  (`watchPaths`), next to the script sections that read it.
- **No kqueue or inotify.** Polling a few `stat` calls every cycle is cheap enough, needs no
  per-platform watcher lifecycle, and has none of the missed-event rules the prototype needed
  (watch before reading, re-watch on rename).
- **Not done:** pushing a `panemux-agent` observation to the event stream the moment it changes.
  Hosts still propagate on the publisher's `5 s` cycle; the change gate makes a shorter cycle
  affordable later. `/api/diagnostics` and canary timing wait for that change, since timings of a
  fixed cycle add nothing the cycle does not already state.
- Hosts observed over SSH without `panemux-agent` still run the script every cycle.

## Package layout, generated schemas and file size (2026-12-10)

The target design moved every package into `transport/`, `app/`, `ports/`, `domain/` and
`adapters/` directories, generated the Zod schemas from the Go types, gathered vendor code into
`adapters/drivers`, and capped files at about 500 lines. Only the dependency rule was adopted, as
[lint](../architecture.md#dependency-direction):

- **Directories stay as they are.** What the layout protects is the direction of imports. The
  packages already follow it (nothing below the transport packages imports them; the agent registry
  and host identity import nothing of panemux), so `depguard` checks the direction on the existing
  packages. Moving every package would rewrite most import lines and the history of every file for
  no change in what can depend on what.
- **Vendor code already has one home**: the capability adapters in `internal/tasks`, declared
  against the agent registry, with a tagged fixture agent proving a third agent is added by
  registration alone. Other mentions of `claude` are different features (the command center runs
  Claude Code itself), so a ban on vendor names would be wrong rather than strict.
- **Schemas stay hand-written in Zod and checked against Go output.** Every contract fixture is
  captured from the Go server on every test run, and the frontend must parse each one and drop
  nothing from it ([D10](quality-gateway.md)), which fails a renamed or added Go field in either
  direction. A generator would add a build step and lose the runtime refinements the schemas carry.
- **No file-size limit.** `funlen` already bounds functions; a line cap per file would force splits
  by size rather than by responsibility.
