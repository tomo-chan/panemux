---
type: Specification
title: "Task Events Observation and Receiver"
description: "Task event model, wait IDs, per-host observation lifecycle, subscriber fan-out, and browser receiver state rules."
---

# Task Events Observation and Receiver

Panemux observes running agent sessions on the panemux host and every `ssh_connections` host and
publishes every state change over `/ws/events` (`/ws/tasks/events` remains the same stream as a
compatibility alias). The server only observes and publishes; each receiver decides notifications,
attention frames, and dashboard projections. Wire frames, schemas, and `epoch`/`seq` ordering live
in [`GET /ws/events`](../../api/tasks.md#get-wsevents); visual presentation lives in [Task Dashboard and Attention UI](../../ui/tasks.md#attention-indicators-and-browser-notifications).

## Observation model

- **Observed state only**: derives live events from lightweight live
  [task collection](collection.md#collection), excluding stopped tasks from wire frames. Terminal output is never scanned for prompts; Codex command-approval waits require the
  [Codex permission hook](collection.md#codex-permission-requests).
- **Agents only**: non-agent programs are never covered. Devin CLI sessions publish only
  `run` because Devin records no detailed turn state, so they never produce a wait notification.
- **Pane matching is receiver-side**: events carry `location`; the server does not know which pane,
  if any, displays a task.

### Tasks and changes

A task is one running agent session identified by [`GET /api/tasks`](../../api/tasks.md#get-apitasks)
`id` (`local:<agent>:<key>` or `ssh:<host>:<agent>:<key>`). Two cases change `id` and publish as
`removed` + `added` rather than a guessed rename: a `pid-<pid>` Codex process acquiring its rollout
or Devin CLI process acquiring its lock, and `/resume` inside a running Claude Code switching
sessions. Allowed states are `busy`, `wait`,
`idle`, `run`, and `unknown` (never `stop`; tasks that stop running are `removed`).

Each observed task reduces to its [task view](../../api/tasks.md#task-view); a change is any field
difference **other than `status_since`** (which drifts up to `1 s` across host-clock conversions and
is carried but never diffed). PID, start time, and conversation log are excluded from the view.

### The wait ID

| Task state | `wait_id` |
|---|---|
| `wait` with a [wait signature](collection.md#wait-signature) | The `wait_signature` (`w1-…`), stable across collections, reloads, and server restarts |
| `wait` without a signature | `e1-<epoch>-<seq>` ([stream position](../../api/tasks.md#ordering-epoch-and-seq) when first observed); stable while in that wait with the same `waiting_for` until server restart |
| Any other state | Omitted |

`e1-…` records observation time, never wait start, and gets a new ID after a server restart; leaving
and re-entering `wait` always produces a new `wait_id`.

### Hosts

| Status | Meaning |
|---|---|
| `pending` | Observation started; host has not answered yet |
| `ok` | Last collection on this host succeeded |
| `connecting` | Connection setup still in progress ([Hosts and connections](collection.md#hosts-and-connections)) |
| `error` | Last collection failed (`error` explains why) |

**A non-`ok` host publishes no task events**: its tasks stay as last observed until it answers
again, when differences publish (waits starting and ending while failing are never published). One
slow or failing host never delays others. Added `ssh_connections` hosts publish as `added` in
`pending`; removed hosts publish as `removed` along with their tasks. Replacing a host's
connection details retires the old configured identity as `removed` and immediately publishes the
same name as `added` in `pending`, even when the replacement happens between two host-list
synchronizations. Unreadable/missing/unknown agent files publish as `unknown` or `run` without a
wait ID.

### Availability

Agent availability is derived state rather than task observation: collect availability follows the
last full collection, and launch/resume availability follows the probe of the host's current
connection. Anything that can change the answer hands the host's recomputation to the event
model: every host collection — full or lightweight,
whoever asked for it (a dashboard read, an attach or resume lookup, the stream's own observation),
since a probe's currency can also be lost when a connection drops outside any collection — every
connection invalidation (reconnect, host edit, forget), and every probe completing on the current
connection. A replacement connection's first completed probe reports even when it finds exactly
what the old connection did, because the host read as not probed until it answered. The
recomputation is the same computation `GET /api/tasks` serves, and the model runs it under the
publisher's serialization — read at the point the model is updated, so a recompute paused
anywhere cannot be applied after a newer one. The model
publishes an `availability` frame only when that complete answer differs, so the stream cannot
drift from what `GET /api/tasks` would compute, and it keeps the newest answer in later snapshots
while observation is stopped. A removed host's answer is dropped with it.

### Host tools

Host-tool state is materialized state rather than continuous probing: the newest answer produced
by a check, install or lifecycle operation, by a Codex-hook check after collection or opt-in, or
by an agmsg automatic update, together with the tool's installer revision. `internal/hosttools`
keeps that answer by host and tool and reports only when the state or revision changes; changing
an automatic-update setting reapplies it to the answers already known. The API hands the host
tool's recomputation to the event model, which reads the materialized cache under the publisher's
serialization for the same reason availability does. Connecting the stream also backfills answers
materialized before composition finished, so a startup automatic update cannot be missing from
the first snapshot merely because it finished before the subscriber wiring existed.

A `host_tool` frame replaces one tool's whole answer on one host and carries no `op`; the model
publishes one only when the answer or revision differs. The newest answers remain in later
snapshots while observation is stopped. A removed or replaced host's answers are dropped with its
`removed` frame, and a host added again under the same name waits for fresh checks rather than
resurrecting the old identity's late answer.

## Lifecycle

```text
 subscribers: 0 ──open──▶ 1..n ──last close──▶ 0
 observation:  stopped ──▶ running ──none left──▶ stopped (model kept)
```

- **Shared demand**: one host loop serves event subscribers, REST snapshot readers, and enabled
  Agent Board. Stream subscribers observe all configured hosts (unanswered hosts appear `pending`).
  Board alone observes only hosts referenced by configured panes. Periodic cycles run lightweight
  live scripts; REST requests full collection through the same loop and reuses a full result until
  the next live observation or host-loop stop. Full results exclude stopped tasks from event frames.
- **Per-host cycle**: each host runs `5 s` after its previous observation finishes (no overlap; slow
  hosts lengthen only their own cycle up to the `15 s` collection timeout). Configured hosts are
  reread each cycle so `ssh_connections` additions/removals take effect.
- **Explicit mutations**: launch/resume, reconnect, host configuration edits, and answered waits
  invalidate affected snapshots. Manual Refresh invalidates all configured hosts; an answered wait
  with a host invalidates only that host (legacy requests without a host invalidate all). REST synchronizes host membership and revisions before returning,
  waking the existing host loop rather than starting a parallel collector. An in-flight result
  from an older revision is discarded before publication or Board side effects.
- **Stop preserves model**: when the last consumer leaves and no Board pane references the host, observation stops while retaining
  last-observed tasks, availability, `epoch`, `seq`, and unsigned `wait_id`s (so reloads do not re-mint unsigned
  wait IDs). Stopping clears the full result and marks that host `pending` until it answers
  again; subsequent observations publish diffs against the retained tasks.
- **In-flight runs finish cleanly**: stopping does not interrupt an in-flight host script (closing a
  remote channel is not known to stop it); results arriving after stop are discarded, and a new
  subscriber arriving before completion resumes without overlapping.
- **Shutdown**: the server cancels and joins observation workers before releasing task services.
- **Non-blocking fan-out**: publishing never waits on a slow subscriber. Frames are never dropped
  mid-stream; a stalled connection is closed so its tab reconnects from a fresh snapshot. Socket
  writes carry no deadline, so only the stalled connection's handler waits for its socket to close.
- **Publisher lock never reaches the configuration lock**: host membership and Board references are
  read with the publisher lock released, and a collection's accept callback runs after it is
  released. A config writer holds the configuration lock while its invalidation publishes
  availability, so any read of it under the publisher lock deadlocks both waits. The availability
  recompute does run under the publisher lock; it reads only the task service and the observer,
  which never wait on the publisher while holding their own locks. A host-tool recompute is narrower:
  it reads only the service's materialized state and revision, never configuration or a host.

## Touch frames

Changes panemux makes or learns outside task observation are announced on the same stream, so no
screen polls for them. A `touch` frame names a topic and carries nothing else; it is numbered like
every other frame and is kept nowhere, since a later subscriber reads the topic anyway. Touches of
one topic within `100 ms` of the first are one frame, so a burst (many changes at once)
cannot outrun a subscriber's buffer.

| Topic | Touched when |
|---|---|
| `tasks` | A successful launch, resume, record, Input given, host reconnect, or connection setting change; each finished task summary; and a task's Git context (branch, PR) refreshed behind a read that was served the stale one. Codex hook, agmsg and `panemux-agent` changes do not touch it: their replacement state is already in `host_tool` frames. Attaching a terminal, asking for a summary, and opening a host terminal do not touch it, since every tab answers a touch by asking every host for a full collection |
| `sessions` | A successful session creation, deletion or restart, workspace creation or deletion, or layout change (not a URL, preview or tab-bar change), any pane session appearing, leaving or changing state (the server compares the sessions in memory once a second; it runs nothing on a host), and a pane's Git context changing in the server's cache, including a refresh that finished after the read that started it |

The mutation rule is one middleware on the API route table with an explicit list of the requests
that touch each topic; a request it does not name touches nothing. `TestEveryChangingRouteIsClassified`
walks every route that is not a `GET` and fails until each is given a topic or a reason it touches
none, so a new route cannot be left out silently.

## Receiver

Each browser tab owns one `/ws/events` connection and one store feeding attention, browser
notifications, and dashboard live states.

### Store and connection

- Holds `epoch`, `seq`, tasks by `id`, hosts by name, each host's newest availability, each host
  tool's newest materialized answer, and stream status (`connecting` until the first snapshot,
  `live`, and `offline` from a lost stream until the next snapshot).
- Every frame is Zod-validated; validation failures trigger reconnect like a `seq` gap. A frame of
  a type, or a `touch` of a topic, this build does not know (a newer server's) still takes its
  place in `seq` and is otherwise skipped, so adding one does not disconnect older tabs.
- Reconnects after close with `2–30 s` backoff and **no attempt limit** so notifications recover
  across server restarts. The first retry is `2 s` after the close; when the server is reachable,
  applying the fresh snapshot restores the latest `epoch`/`seq` state within `3 s` of reconnecting.
  Stays open while the tab is hidden.
- After applying a frame it tells the screens which topics it touched: a `touch` frame its own
  topic, a `host` frame `tasks`, and a `task` frame `sessions` (an agent may have switched a pane's
  branch). An `availability` or `host_tool` frame touches nothing: the receiver already holds the
  replacement value. A task that is `added`, `removed`, or `changed` to
  another state also touches `tasks`: the list read is what starts automatic summaries and answers
  which actions the new state allows. A change within one state (its wait reason, its directory) is
  only overlaid, since reading the task list asks every host for a full collection. A snapshot touches both, so a
  reconnect brings every screen up to date. The task list and the sessions
  overview read their REST resource again on their topic while shown, and once when they are shown;
  none of them reads on a timer while the stream is live. While it is not, every topic is touched
  every `30 s`, so the screens keep up until it is back. A tab that makes a change whose route
  touches the task list leaves the read to that touch while the stream is live, rather than reading
  the list twice. A touch that arrives while a read is in flight is kept for one
  more read after it, since that read may have missed the change.
- The dashboard overlays the stream's availability on the collected hosts and on probe-derived
  `resume` actions, so a CLI appearing or disappearing updates Resume without another full collection.
  It does not overwrite `session_info_missing`: that answer comes from the task's own record, not
  the host probe, so recomputing it in the browser could disagree with the REST action. Host menus
  show the stream's newest host-tool answer immediately and still make one REST check when opened,
  because the stream is the newest materialized answer rather than continuous probing; they do not
  re-read it on a timer or after opting in, since the service publishes the resulting materialized
  answer.

### Pane and workspace attention

- Matches tasks to panes per [Where a task runs](lifecycle.md#where-a-task-runs).
- A matched pane has attention while its task is in `wait` on an `ok` host unless that `wait_id` was
  cleared in this tab (derived from the store on each frame). Inactive workspace tabs flash while
  containing a pane with attention and clear on selection or wait end.
- **Non-`ok` hosts give no attention**: prevents stale waits in `pending` reload snapshots from
  flashing until the host answers `ok` (the host `ok` frame precedes task diffs).
- Clears on pane focus/click, workspace selection, task leaving `wait`/`removed`, or host leaving
  `ok` (another still-waiting task on the same pane keeps attention; transient `unknown`/host errors
  restore attention when `wait` returns unless cleared meanwhile).
- Cleared `wait_id`s persist in tab `sessionStorage` (same retention/500-entry cap as notified IDs)
  so reloads do not re-show cleared attention.

### Codex permission requests in a pane

A matched pane whose task waits on a Codex permission request (`agent == "codex"`,
`waiting_for == "a permission request from codex"`, `w1-` `wait_id`) on an `ok` host displays the
inline permission strip (as does the Type in pane popup). Clearing attention or closing the popup
does **not** dismiss the strip; it clears only when the wait ends, the host leaves `ok`, the stream
disconnects, or `Input given` succeeds (which suppresses that `wait_id` across panes and dashboard
in this tab and restores terminal focus if focus stayed on the clicked strip). Multiple matching
tasks on one pane show `Review in Tasks` opening the dashboard on the first. `request_user_input`
questions never show this strip.

### Browser notifications

- Fires once per `wait_id` when the wait is **not visible** (browser inactive, or neither its
  matched pane nor a dashboard listing it is on screen; unmatched tasks are visible only on the
  dashboard).
- Only notifies waits starting on an `ok` host (live frame or `ok` snapshot). Waits in a non-`ok`
  snapshot are not judged again on host recovery, whereas waits starting while observation was
  stopped publish as a change on recovery and notify normally.
- Waits arriving before the tab has loaded workspaces are neither notified nor recorded (attention
  still applies).
- **Per-tab independence**: tabs do not coordinate visibility or deduplication.
- Notified `wait_id`s persist in tab `sessionStorage` (dropping IDs absent from snapshots, capped at
  newest `500`; falls back to page memory if storage is unavailable). Recorded only after actually
  shown (if permission is granted later, an `ok` reconnect snapshot notifies it; a post-reload
  `pending` snapshot does not).
- Uses `tag: wait_id` so duplicate notifications replace rather than stack; displays agent, host,
  and directory basename only (never `waiting_for`, prompts, or conversation text).
- Clicking focuses/outlines the matched pane (switching workspace and un-maximizing if needed,
  clearing attention), or opens the task dashboard clearing hiding filters and selecting the task.

### Task dashboard

The dashboard loads full records from [`GET /api/tasks`](../../api/tasks.md#get-apitasks) and
overlays `state`, `waiting_for`, wait, and `status_since` from the live stream whenever connected
and present (an omitted `status_since` clears rather than reusing an earlier collected timestamp).
