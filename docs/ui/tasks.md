---
type: Specification
title: "Task Dashboard and Attention UI"
description: "Task dashboard views, actions, terminal popups, host menus, attention indicators, and browser notifications."
---

# Task Dashboard and Attention UI

![The task dashboard layer: the top bar with host chips and its buttons, the filter row, one column per state with session cards, and the detail panel of the selected waiting session on the right.](../images/task-dashboard.png)

The task dashboard ([behavior](../backend/tasks/index.md)) is a second layer over the workspaces rather
than an overlay panel: it covers the whole window while workspaces stay mounted beneath it so every
terminal keeps its connection and scrollback. While the dashboard is shown, the workspace layer is
`inert` so a focused terminal cannot receive dashboard keystrokes.

## Navigation and top bar

- The initial layer is Workspaces. Its `← Tasks` button shows a gold last-collected waiting count
  with `"when last checked"` in its accessible name.
- The dashboard's Workspaces button displays its shortcut; captured
  `Cmd/Ctrl+Shift+<display.task_dashboard_shortcut>` (default `S`) switches layers even from
  terminal focus.
- The top bar contains the title and host chips (`Local`, running count; red error with `Reconnect`;
  or `connecting…`). Long errors truncate with full tooltips.
- Right-aligned actions are `⚠ <n> unreadable`, last-updated time, `Refresh`, `Hosts…`, blue
  `New task`, and `Workspaces`. The actions wrap together flush right and wrap internally only when
  too narrow for the group itself. `Refresh` explicitly requests fresh full host observations
  (`GET /api/tasks?refresh=1`); its updated time changes after the new response arrives. The
  last-updated text ends in `live`: the dashboard reads the list when shown and again when the event
  stream touches it ([touch frames](../backend/tasks/events.md#touch-frames)), never on a timer.
  Before the stream's first snapshot it ends in `connecting`, and after the stream is lost in
  `reconnecting`; until it is back the list is read every `30 s`.
  Those reads reuse full observations until a live observation makes them stale.

## Attention queue

The first thing below the top bar is the Attention queue: every task waiting for input on a host
whose status is `ok`, the longest wait first (a wait of unknown age last), whatever the filters,
grouping or view below show. A host that does not answer keeps its tasks as last observed, so their
waits may be over and are left out. The heading reads `Attention` with `loading…` until the first
list arrives (`unknown: tasks could not be read` when that read fails), then `n waiting` or
`nothing waiting`, with `(as of last read)` while a later read has failed and the event stream is not
live, followed by `· n hosts not answering` for hosts in error and `· n hosts connecting` for hosts
still connecting (so an empty queue never claims more than panemux knows). The region is named
`Attention` alone; the count beside it is announced politely when it changes. The `Tasks` button
counts the same waits. A wait the queue shows counts as seen for browser notifications even when a
filter hides its card.

Each row is one button that opens the task the way its card's open action does (going to the pane
that shows it, or opening a pane on its tmux session), written with the shared
[state vocabulary](#agent-state-vocabulary), the task title, host, agent and wait time, and the
agent's wait reason. A task that cannot be opened from here stays focusable, marked
`aria-disabled`, and says why. `Type in pane` (the card's own button, showing `Connecting…` while it
attaches) appears for a task the board can attach to, and `Input given` for a Codex permission wait
([Codex permission requests](../backend/tasks/collection.md#codex-permission-requests)), disabled
while its request is out; both name the task. One request per wait is sent at a time, whether it
comes from the queue, the detail panel or the Type in pane popup; a press while it is out waits for
that request and shows its answer. A failure is shown on the row for
that wait only, until the wait is over. A row belongs to its task, so a task waiting again keeps its
row and the focus in it.
Answering happens in the agent's terminal: the queue only takes the person there.

While the list has focus, `j` and `k` move between rows from whichever control of a row has focus
(a single-key shortcut active only while its component has focus). The list scrolls within `30vh`
so many waits never push the board out of view.

## Lists, filters, and cards

[Task navigation](../backend/tasks/lifecycle.md#opening-a-task-view-state-and-temporary-attaches) owns view-state lifetime, browser
storage, filter restoration, grouping, sorting, notification focus/scroll, and selection across list
changes. [Done and labels](../backend/tasks/lifecycle.md#done-and-labels) own Done placement and label
identity.

### Filters, table, and Kanban board

- The filter row offers text search (title, directory, branch, PR/reference, session/tmux name, and
  summary), `Group` (`None` / `Host` / `Label` / `Repository`), host, label, and `Show done`
  (initially off). Case-insensitive substring matching includes summaries not shown on cards,
  pending summaries, and outdated summaries; arrivals re-filter immediately. Searching `task`
  matches generated `task-<8 hex>` session names.
- Native pressed-state `Cards` / `Table` buttons switch the list view. The semantic table has nine
  columns: `Session` (title and short summary or wait reason), `State`, `Elapsed`, `Host`, `Agent`,
  `Repository and PR`, `Branch`, `Labels`, `Actions`. Session buttons select details; links and
  actions do not select rows. Group headings and session counts span the table in separate row
  groups; label groups can repeat sessions. Done and labels are edited in details. Headers are
  sticky; one focusable region scrolls the table horizontally while retaining the responsive details
  panel on narrow screens.
- Sortable headers are native buttons with an arrow, direction in their accessible name, and
  `aria-sort` only on the active heading. Defaults, ordering, and tie rules live in
  [task navigation](../backend/tasks/lifecycle.md#opening-a-task-view-state-and-temporary-attaches).
- Kanban columns are `Waiting for input` (gold, `"Needs you"`), `Working`, `Idle`,
  `Running / unknown`, `Stopped`, and optionally `Done`. The board is a keyboard tab stop named
  `"Task board"`.
- Groups span all state columns with group heading/count, local state counts, and equal-height
  bodies set by the tallest stack. Empty columns say `None`; empty grouped boards say `No tasks`.
  Catch-all groups (`Not in a Git repository`, `No label`) sort after named groups, and empty groups
  are omitted. Enabling `Done` adds a column to every group row at once; `None` grouping keeps one
  board including empty columns. The details panel stays outside the shared scroll area. Ungrouped
  column headers stay visible while scrolling, and one sticky group/state band gives way to the
  next. Rows share column widths and horizontal scroll position (including below `560 px` and beside
  details); ungrouped narrow boards stack vertically.

![Task table with independent sortable columns and the shared details panel.](../images/task-dashboard-table.png)

### Cards and color tokens

Cards show a state-color left border and the state as glyph and label; host, agent, and state duration; directory basename title and
full path; wait reason with `"open the pane to respond"`, or a two-line summary dimmed when
outdated. Remaining work adds `Next: <first remaining item> · <n> left`. Repository, branch, and
PR/issue/reference links open new tabs (`PR #87`, `Issue #252`, `JIRA-123`; cross-repository issues
use `owner/name#9`). Labels keep a stable hash-selected color. Meta badges show green `Done` for
running done tasks, dashed green `Done?` for done candidates, blue `Typing` while the popup is open,
and `<agent> (unknown agent)` if unregistered. The card bottom shows execution location and
capability-based actions or the unavailable reason (`"not in a panemux pane"`,
`"its pane is in no workspace"`). Clicking the card selects it; its title is a button so links and
actions never nest inside another interactive element.

### Agent state vocabulary

The six task states are the only states panemux shows. Every surface that shows one (the task
board, the Type in pane popup, workspace attention and the Agent Board) writes it from one table
(`frontend/src/utils/agentState.ts`) as a glyph, a label and a color together, so no state is told
apart by color alone. The task board stylesheet's state colors are checked against that table.

| State | Glyph and label | Color |
|---|---|---|
| `wait` | ◆ Waiting for input | `#e2b86b` |
| `busy` | ● Working | `#4ec9b0` |
| `idle` | ○ Idle | `#7aa2f7` |
| `run` | ◎ Running | `#8fa6c4` |
| `unknown` | ? Unknown | `#c586c0` |
| `stop` | ■ Stopped | `#80858d` |

Done is a record, not a state, and keeps `#7fae6a`. An Agent Board self-report is free text and is
shown as a note, never colored as a state.

Label colors come from the fixed palette (`#569cd6`, `#4ec9b0`, `#9cdcfe`, `#d7a26b`, `#b48ead`,
`#c678dd`, `#8a9199`, `#e06c6c`), chosen by hashing the label so each label keeps a stable color.

## Task actions and details

### Starting and selecting

[Starting a task](../backend/tasks/lifecycle.md#starting-a-task) owns launch fields, eligibility,
validation, label persistence, and execution.

- The modal shows `Host` (unreachable hosts marked `"(unreachable)"`), `Working directory`, `Agent`,
  optional comma-separated `Labels`, and `First instruction`. `Agent` choices stay in registry order;
  the initial choice is the first launchable agent that also declares `collect`, or the first
  launchable agent when none does. Show the server's launch note and unavailable-CLI reason below
  `Agent`; disable `Start` when unavailable.
- Focus starts on `Working directory` without opening suggestions; changing `Host` clears it. Empty
  or relative directories and empty instructions show inline errors below fields; server/host
  failures show `"Could not start: …"` while retaining input. While starting, show `Starting…` and
  disable all dismissal.
- On success, close the form and show a blue notice naming host and tmux session. When the agent
  declares `collect`, the notice explains selection once the agent starts; for agents choosing
  their own session IDs (Codex and Devin CLI), it also explains the pending labels. Collection
  selects the launched task unless the operator selected another task meanwhile (manual selection
  cancels auto-selection and clears the notice). Such a task is selected as its process first
  (keeping the notice), then as its session when listed (clearing the notice). When the agent does
  not declare `collect`, the notice is terminal rather than a selection wait: it says that the task
  will not appear and its labels cannot be recorded, and gives the tmux session with instructions
  to attach outside panemux on its host. No pane opens. Failure to record a started task's labels
  shows a red alert.

### Details and actions

The right panel fills the window height; at `1000 px` and narrower it slides over the board with a
`Close` button. Its fixed head holds state, host, agent, start time, title, wait reason, and
actions; only the body scrolls. Action visibility and disabled reasons follow the server's declared
capabilities (unknown agents keep pane actions only).
[Task navigation](../backend/tasks/lifecycle.md#opening-a-task-view-state-and-temporary-attaches),
[resuming](../backend/tasks/lifecycle.md#resuming-a-task),
[permission input](../backend/tasks/collection.md#codex-permission-requests), and
[Done and labels](../backend/tasks/lifecycle.md#done-and-labels) own availability, effects, and record
identity.

- `Type in pane` uses interactive blue; an unavailable waiting/idle task says
  `"Type in pane is not available: <reason>."`. A done candidate says
  `"The summary finds no work left: a candidate for Mark done."`.
- Body: server state notes, **Work**, links, labels, `task → agent → tmux → pane → workspace`,
  directory, and session ID. Only available link rows appear; issue links note
  `"closed by the pull request"`, and References note `"from the branch name or pull request title"`.
- **Work** shows summary and numbered remaining work, or `"No remaining work found."`. It shows
  `Summarizing…`, failures, outdated/unreadable states, disabled state (naming
  `task_dashboard.summary.enabled`), or `"Summarized when it stops working."` while busy without a
  summary. Offer `Summarize` / `Summarize again` when no current summary exists or the last attempt
  failed, showing refused requests below it. Unreadable logs keep a disabled button with a tooltip
  explaining the log cannot be read; after a log change, re-enable it and note
  `"The conversation has changed since it could not be read."`. Missing session/log disables
  summaries with a reason; agents without summary capability show no control.
  [Task summaries](../backend/tasks/lifecycle.md#summaries) own scheduling, accounts, and retries;
  [Codex sessions](../backend/tasks/collection.md#codex-sessions) and
  [Devin CLI sessions](../backend/tasks/collection.md#devin-cli-sessions) own their state-note
  meanings.
- `Mark done` asks inline, explaining the destination column and whether `Show done` hides it.
  `Mark not done` and `Input given` do not ask. Input confirmation sends the task host so only
  that host is invalidated. Failed input confirmation appears under actions as
  `"Could not mark the input given: <reason>"`.
- Labels use `×` to remove, a text box and `Add`, plus [Used before](#labels-used-before) tags that
  add immediately and filter with input. When every known label is present, show
  `"Every label used before is on this task."`. Without a session ID, omit label/done controls with
  an explanation. Failed saves retain input and show their reason in the head only for the saved
  task while keeping other selections enabled.
- `Resume` shows `Resuming…` and disables only that task's action. Failures show in red naming the
  task; success selects the resumed task.

### Labels used before

Labels held in the record file (`known_labels`,
[Done and labels](../backend/tasks/lifecycle.md#done-and-labels)) appear as tags in a `Used before:`
row under both label inputs (New task's `Labels` field and the detail panel's `Add a label` box)
rather than a dropdown. The label filter does not offer them.

- In New task, selected tags render as solid `✓` (`aria-pressed="true"`), unselected tags as dashed
  `+`. Clicking `+` replaces the text after the last comma unless it is already a complete used
  label, adds the label, and appends `, `; clicking `✓` removes only that label. The last fragment
  filters `+` tags while `✓` tags stay visible even when filtered or folded.
- Tags sort in case-insensitive alphabetical order, each in its label color.
- Typed text filters tags by case-insensitive substring; an empty field shows all. When none match,
  show `"No label used before contains “…”."` while still allowing the typed text to be added as a
  new label.
- More than eight tags after filtering fold to the first eight with `+<rest> more`, expanding to all
  and becoming `Show less` (`aria-expanded`, `aria-controls` on the row); eight or fewer show no
  fold button.
- Every tag and fold control is a button reachable with `Tab` and activated with `Enter` or `Space`.
- None are shown when none exist or when the record file cannot be read.

### Working directory suggestions

The `Working directory` combobox lists `Recent on <host>`: monospace path, agent, and last-used time
(`claude · 2h ago`, `codex · now`, `devin · now`). [Starting a task](../backend/tasks/lifecycle.md#starting-a-task)
owns suggestion source, ordering, and lifetime.

- Clicking the field, pressing the `▾` button, pressing `↓`/`↑`, or typing opens the list; initial
  form focus does not. Typing filters by case-insensitive substring and highlights the matching
  fragment in accent blue.
- `↓`/`↑` move the highlighted row with wrapping; `Enter` inserts the highlighted path and closes
  the list (or submits the form when no row is highlighted); `Escape` closes only the list first,
  and a second `Escape` closes the form. Clicking a row matches `Enter`. Blur closes the list (`▾`
  focuses the input so blur works identically). IME composition keys (`Enter` confirming conversion)
  are left to the IME. The highlighted row follows its directory if a board update reorders rows.
- The input sets `role="combobox"`, `aria-autocomplete="list"`, `aria-expanded`, `aria-controls`,
  and `aria-activedescendant`. `aria-controls` targets the `listbox` (named by its heading, each row
  an `option` with `aria-selected`) or the empty-state message. `Tab` skips the `▾` button.
- Empty messages: `"No recent directory matches. Starting will use the path as typed."` when a
  filter matches nothing; `"No directory used on this host yet. Type an absolute path."` when the
  host has no collected directories.
- The list scrolls past roughly seven rows and has no remove-row control.

## Terminal popups

[Opening a task](../backend/tasks/lifecycle.md#opening-a-task-view-state-and-temporary-attaches) owns Type in pane eligibility,
attach/input states, status notes, closing, and focus restoration;
[Opening a host](../backend/tasks/lifecycle.md#opening-a-host) owns the host-terminal variant. Both
share this presentation:

- Centered over a dark backdrop at up to `1100×760` with `24 px` margins. Backdrop clicks do not
  close the popup so terminal text selection can end outside it. Everything behind it is `inert`.
- Header: task state pill and title, connection chip (`Connecting` grey, `Connected` green,
  `Disconnected` gold, `Failed` red), `Go to pane` / `Open`, maximize, and `Close`; below it,
  `host · agent · tmux: <session>` in monospace. Host terminals use connection type and host as
  pill/title, show tmux only for `ssh_tmux`, and omit `Go to pane` / `Open`.
- Runtime notes sit between header and terminal; errors are red. Before attachment, the terminal
  area names the session and notes keys are not sent yet. The footer repeats shortcuts and explains
  that closing leaves the agent and its tmux session running.
- Terminal focus keeps every key including `Tab` and `Escape`. Header focus cycles `Tab`/`Shift+Tab`
  inside the popup and closes on `Escape`. Focus starts on the popup, moves to the terminal on
  connection, and stays in the popup if input stops.
- Maximize button, header double-click outside buttons, and captured `Cmd/Ctrl+Shift+Enter` toggle
  coverage below the inert top bar without resetting connection, input target, or focus;
  `localStorage` remembers the choice. Captured `Cmd/Ctrl+Shift+Esc` closes from anywhere.
- At `720 px` and narrower, the popup renders as a full-window sheet with no maximize toggle while
  keeping header and `Close` visible.
- After `Open` or `Go to pane`, the destination pane shows a blue outline for about two seconds
  (steady under reduced motion).

## Dashboard hosts

### Connection menu

[Opening a host](../backend/tasks/lifecycle.md#opening-a-host) owns chip availability, session
naming, `Open` / `Type in pane` effects, dismissal, and focus restoration including connectivity
loss. Remote chips carry a terminal icon and `aria-haspopup="dialog"` / `aria-expanded`; the local
chip omits the terminal icon and opens tool items (including agmsg when Agent Board is enabled).
The remote popover shows host title, `Connection` radios (`ssh`, `ssh_tmux`), monospace generated
tmux name or red `"Could not name the tmux session: …"`, and `Cancel`, `Open`, `Type in pane` (the
latter two interactive blue with accessible names `Open: <host>` and `Type in pane: <host>`).

### Host tools and diagnostics

- **Codex input notifications**: Below menu actions and a divider, a row reads
  `Codex input notifications` with a small `Install` or `Update` button or green `Installed`, plus a
  muted status line (`Not installed`, `Not checked: …`); a `hooks.json` panemux will not rewrite
  shows red `Cannot install: …` with no button. After install, a muted line asks the operator to
  trust the hook in Codex's `/hooks`. Hosts without Codex omit the row. Below status, an
  `Update automatically` checkbox defaults off; muted text confirms automatic update and `/hooks`
  trust, while red text reports update failure, unreadable settings (disabling the checkbox), or
  save failure. The checkbox and `Install`/`Update` button disable each other while a request runs.
  The local menu shows tool items and `Close`;
  [Codex permission requests](../backend/tasks/collection.md#codex-permission-requests) own
  installation and auto-update contracts.
- **Unreadable state**: One amber warning covers all hosts (never placed beside individual host
  chips). It opens a modal anchored below the top bar at the right within viewport height titled
  `"Unreadable session state · <n> files on <m> hosts"`: one row per file (host, file name, reason
  with detail beneath, process `claude · pid <pid>` with location or `unknown` without a pid), plus
  a footer naming the read fields, a link to fix steps in `docs/backend/tasks/collection.md`, and
  *Copy details* (disabled without clipboard support). Unreadable files never render as board cards
  ([Unreadable state files](../backend/tasks/collection.md#unreadable-state-files)).

### Editing hosts

The `"Dashboard hosts"` modal labels its source `ssh_connections in config.yaml` and explains that
hosts only in `~/.ssh/config` work in panes but are not collected. Rows show name, destination
(`user@host:port` or `"from ~/.ssh/config"`), tags for SSH config/key/password/pane usage, `Edit`,
and `Delete`; below sit `Add host` and `Close`. Inline add/edit forms and delete confirmation hide
those bottom buttons; `Cancel` returns to the list, while `Escape` or outside click closes the
dialog.

Fields: `Name` (SSH-config suggestions, read-only on edit), optional `Host` (empty fields inherit
its SSH block), `User`, `Port`, `Key file`, `Known hosts file`, `Password` (always empty; existing
entries note leave empty to keep, with `Remove saved password` disabling the input). Client
validation renders below the form (missing/malformed/duplicate name, port outside `1–65535`, or
neither `Host` nor an SSH block); server failures show `"Could not save: …"` while preserving input.
Deletion asks inline in red; an in-use host without an SSH block is refused before asking, naming
panes; server-only dependency refusals show `"Could not delete …"`. A green notice confirms
add/save/delete and triggers re-collection ([SSH behavior](../backend/workspace/sessions.md#ssh-connections)).

## Attention indicators and browser notifications

### Attention indicators

Agent-attention cues remain visually distinct from blue layout-editing affordances:

- Pane attention uses an animated gold frame.
- Workspace attention uses an animated gold tab background.
- Layout move targets use blue overlays instead of gold.

[Task event receiver rules](../backend/tasks/events.md#pane-and-workspace-attention) own wait
transitions and clearing on focus, workspace selection, or wait end. Clicking a notification focuses
and briefly outlines the matched pane, or selects and highlights the task on the dashboard when no
pane shows it.

### Codex permission request strip

Because a Codex permission request is answered in the Codex pane itself, a pane whose task waits on
one displays a thin gold strip between its header and terminal reading
`Waiting for input: a permission request from codex` alongside `Input given`. The Type in pane popup
shows the same strip between its header and terminal. A pane running several such tasks reports the
count and offers `Review in Tasks` instead. The strip holds buttons only and takes no terminal keys
(including `Tab` and `Escape`). It persists after attention clears or the popup closes; `Input
given` restores terminal focus unless the operator moved to another pane while answering, and only
that action or wait end removes the strip
([permission strip behavior](../backend/tasks/events.md#codex-permission-requests-in-a-pane)).

### Browser notifications

The [task event stream](../backend/tasks/events.md) observes agent state rather than
scanning terminal output for prompts; Codex command-approval waits require the host's
[permission hook](../backend/tasks/collection.md#codex-permission-requests).

- If browser notification permission is undecided, panemux requests it on the first pointer or key
  interaction rather than waiting for the first agent wait.
- [Store and connection](../backend/tasks/events.md#store-and-connection) keeps one stream
  connection per tab even while hidden;
  [Browser notifications](../backend/tasks/events.md#browser-notifications) own visibility checks,
  `wait_id` deduplication, snapshot/reconnect eligibility, session-storage limits, notification
  content, and click navigation.

## Resident host-agent controls

Each host menu includes **Host agent** independently of Agent Board enablement. It shows the
installed version, Install/Update when needed, and any SSH exec fallback reason. Installed copies
also offer separate **Update**, **Enable**, **Stop**, and **Remove** actions. Enable resumes
observation without acquiring or replacing the binary. Installation enables on-demand observation;
Stop leaves this panemux process on SSH exec until Enable or a panemux restart (as explained in the
menu), and Remove retires the binary to an unused `.old` path. A failed Stop keeps its prior
enablement. Recovery update/removal retains a warning if the old daemon does not cooperate. Failures
remain visible and retryable. These controls do not manage agmsg, Codex hooks, terminals or task
processes. See the [host-agent
runbook](../backend/tasks/collection.md#install-update-stop-and-remove) for release verification,
development builds and idle shutdown.