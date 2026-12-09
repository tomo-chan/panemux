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
and later stages add routes. The collector's CPU cost (#595) is resolved by stage 6 for the local
host and for hosts running `panemux-agent`; hosts observed only through exec keep the script.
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
now also carries `touch` frames that name what changed outside task observation (`tasks`, `board`,
`sessions`), and each screen reads its REST resource again when its topic is touched
([touch frames](../backend/tasks/events.md#touch-frames)).

- **Announce, then read; do not copy every payload into the stream.** Records, summaries, Git
  context and board messages keep their REST shapes, schemas and contract fixtures. Moving each into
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
