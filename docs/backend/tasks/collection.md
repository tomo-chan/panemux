---
type: Specification
title: "Task Collection, States, and Codex Permission Hook"
description: "Task identity, host pooling, collection protocol, state derivation, unreadable-state diagnostics, agent availability, wait signatures, Codex, Antigravity CLI and Devin CLI sessions, and Codex permission hook."
---

# Task Collection, States, and Codex Permission Hook

The task dashboard lists coding-agent sessions on the panemux host and every `ssh_connections` host
independently of panes; a pane is only the window used to watch or answer a task, and observed
state never indicates whether work is done (done and labels are human-set records). Wire payloads
live in [Task API](../../api/tasks.md); dashboard presentation lives in
[Task Dashboard UI](../../ui/tasks.md); command-safety rules live in
[Task dashboard security](../../security/tasks.md).

## What a task is

A task is one coding-agent session:

- **Claude (`claude`)**: identified by its Claude Code session ID (or `pid-<pid>` if a live process
  has no readable state file).
- **Codex (`codex`)**: identified by its session ID—the UUID in
  `~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<session ID>.jsonl`—or `pid-<pid>` while a live
  interactive process holds no rollout yet. A process is interactive when its first positional
  argument is absent, a prompt, `resume`, or `fork`; every other `codex-cli` subcommand (`exec`,
  `review`, `app-server`, `mcp`, `login`, and the rest listed by `codex --help` of `codex-cli
  0.157.0`) is non-interactive. Value-taking flags skip their value and `-i`/`--image` consumes up
  to the next option (`codex -i a.png review` is a task).
- **Devin CLI (`devin`)**: identified by the session slug in the lock recording the PID of its
  interactive process or one of its descendants, or `pid-<pid>` while no lock explains the process.
  Its Task rule is the one in [Detection rules](../agent-registry.md#detection-rules): `devin -p`/`--print`, help and
  version flags, and non-interactive subcommands such as `list`, `cloud`, `ssh`, `acp`, `daemon`,
  `connect`, and `worker` are not tasks.

## Hosts and connections

- Hosts are the panemux host (`""`) and `ssh_connections` keys (hosts only in `~/.ssh/config` are
  not collected; name-only entries inherit their `Host` block, or report
  `ssh connection "<name>" has no host` if missing; see
  [SSH connections](../workspace/sessions.md#defining-connections-in-ssh_connections)).
- Entries are editable via [`/api/config/ssh-connections`](../../api/workspace.md#apiconfigssh-connections).
  After create/edit/delete, the key's pooled connection and pending dial are discarded under the
  config lock before task-observation invalidation so recreated keys never reuse stale targets.
  `key_file` and `known_hosts_file` compare as the exact strings produced by load/save-time leading
  `~/` expansion, so only a save that respells `~/…` as that exact expanded string is unchanged;
  other path spellings, defaults, and inherited SSH config values are not normalized. Unchanged
  entries and failed saves keep their connections.
- Each SSH host shares **one** command connection between task observation, messaging, and host tools (using the same
  dialer as panes: `ProxyJump`, `ProxyCommand`, `known_hosts`), never shared with panes; each
  operation runs on its own exec channel so cancellation is isolated.
- Connections resolve `ssh_connections` and `~/.ssh/config` when dialed. Editing `~/.ssh/config`
  externally does not invalidate an established shared command connection; the new resolution is used
  when that connection is redialed after dropping in use, explicit forget/reconnect, or restart.
  Connections failing in use drop and redial on the next collection; failed dials back off for
  `60 s` (skipped by `POST /api/tasks/hosts/{name}/reconnect`, which also discards an in-flight
  dial).
- A dial still running after `15 s` reports `connecting` while continuing in the background. A
  collection running over `15 s` reports a host error, keeping the connection if an SSH keepalive
  answers within `5 s` and dropping otherwise. On remote timeout panemux closes the exec channel
  without sending a signal (whether the remote script exits is host-dependent and unverified); on
  the panemux host the script runs in its own process group and is killed as a group on timeout or
  cancellation.
- Removed hosts are refused by the execution port before dialing even if OpenSSH knows them;
  collection prunes removed hosts; shutdown closes all connections. One failing host never hides
  another host's tasks.

## Optional resident host agent

`panemux-agent` shares local task observation and Board process evidence across panemux clients
belonging to the same host user. It reuses the local collectors and session parsers; it owns no terminal, task, agent
registration, or agmsg process. Each live/full lane collects once for all its subscribers, with
independent deadlines so a stalled full scan does not block live observation. The server renders
host-qualified task and wait IDs for each configured SSH alias without collecting again.

The backend first tries the installed agent, using the agent's Unix socket path directly on the
panemux host or an SSH `direct-streamlocal@openssh.com` channel on the existing command connection
to a remote host. There is no stdio bridge. For each host, live and full subscriptions share one
gRPC channel multiplexed over that socket connection.
`proto/panemux/hostagent/v1/hostagent.proto` is the wire schema's source of truth, and both
panemux and panemux-agent use the same committed Go code generated from it. Each
subscription receives an initial snapshot, then complete snapshot messages only when state changes.
Every subscription ID carries a fresh 128-bit random component, so multiple panemux processes can
observe one agent without colliding in its shared registry. Board detections, log versions and
collection availability accompany the internal snapshot; the public task/event formats stay
unchanged. Slow subscribers keep only the newest pending observation.
The normal task-event observer reads this cache and continues to own browser publication.

A Hello RPC validates the agent protocol and supplies the host clock for timestamp correction. The
admission rule is protocol N or N-1 with a floor of 4, plus a special non-gRPC path for protocol 2.
With the current N=4, protocol 4 is the only gRPC peer; protocol 2 keeps observation on the
existing SSH exec collector and is reported as outdated; protocols 1, 3, and 5 or newer are
incompatible. Every observation requires an application-level ping reply within five seconds,
independently of SSH keepalives, gRPC HTTP/2 keepalives or unrelated transport traffic. Both gRPC
endpoints send HTTP/2 keepalive pings after 15 seconds of connection inactivity and require an
acknowledgement within five seconds; they detect transport loss but never satisfy RPC liveness.
RPC deadlines and cancellation travel in contexts because an SSH channel does not provide useful
`net.Conn` deadline behavior.

Startup and streamlocal opening each have their own
15-second budget; Hello has a five-second budget. Initial snapshots have a separate 15-second
wait. A pending snapshot falls back for that call while keeping its subscription for the next
observation. Snapshots carry a per-subscription sequence number, incremented only when a changed
snapshot is sent. Pong carries the collection time of the latest observation processed by that
subscription and the sequence of the latest snapshot sent before that point. The client applies
pong freshness only after its ordered read loop has processed that sequence, so a queued or
decoding snapshot is never made fresh by newer state. Unchanged observations can advance freshness
without retransmission because their content is identical. Startup, channel-open, protocol and RPC
errors automatically use the existing SSH exec collector. A failed live or full collection falls
back for that lane while the other remains usable. Failed connections back off for one minute;
Reconnect or a tool change clears that delay. An absent binary is remembered across both lanes
without repeated start execs until Install/Enable resets discovery or a version check confirms
that an external installation now exists. A version check preserves an explicit stopped state.
Host edits/removal detach old subscriptions before new observations can use the changed connection. A dismissed Codex permission
uses normal exec derivation until that permission disappears, preserving Input given semantics.

The binary entry point forwards its release version and exit status to CLI dispatch in
`internal/hostagent`, which also owns daemon startup and lifecycle budgets.

Clients close unused observation subscriptions after 20 seconds, checked every five seconds. The daemon
self-launches on demand, without root, systemd or launchd, and exits five minutes after its final
client disconnects. Shutdown allows one second for graceful gRPC completion, then forces the server
to stop so a subscriber that stops reading cannot keep the daemon or its exclusive lock alive. A
reconnect receives the latest shared state while the daemon remains alive. The
[process and SSH security requirements](../../security/process-and-ssh.md#resident-host-agent) cover
socket permissions, ownership, path resolution and failure behavior.

### Install, update, stop and remove

Open a task-dashboard host menu and use **Host agent → Install**. **Update** replaces an older or
incompatible copy; **Update** also rebuilds a development copy. **Enable** re-enables observations
without downloading, rebuilding or replacing an installed binary. Installation is explicit;
observing an absent agent never installs it. Released panemux downloads the matching
`panemux-agent_<version>_<os>_<arch>.tar.gz` and verifies its SHA256 against that release's
`checksums.txt` before extracting the binary. Development builds cross-build from the panemux source
directory using Go, for Linux/macOS amd64/arm64, without a new package dependency. Run development
panemux from its source root when installing the agent.

The installed binary is `~/.local/lib/panemux/panemux-agent`. Updates request graceful shutdown and
replace the binary atomically. A failed shutdown remains a diagnostic warning and does not prevent
replacing or retiring an uncooperative binary; the old daemon exits when idle, or observation falls
back. Failed transfers are made non-executable and retired to unused `.old` paths by an exit trap.
**Stop** disconnects this process's observation channels, requests graceful agent shutdown, and
leaves observations on SSH exec until Enable resumes it. Failed Stop leaves the prior enablement
unchanged. Other panemux clients may subsequently start the shared daemon. **Remove** stops the
daemon and moves the installed binary to an unused `.old` path; it leaves tasks, agent-owned data,
agmsg and Codex hooks alone. Stop is scoped to this panemux process and is cleared when it restarts.
Installer failures preserve exit errors and combined diagnostic output, and the host menu shows the
fallback reason or `outdated` protocol state. [Host-agent management
API](../../api/tasks.md#host-agent-management) provides the same actions.

For direct host administration, the binary accepts `version`, `start`, and `stop`. `start` prints
the resolved socket as JSON and waits for daemon readiness; it does not register a login service.
The socket lives at `$XDG_RUNTIME_DIR/panemux/agent.sock`, or the platform cache directory's
`panemux/agent/agent.sock` when XDG runtime is unset. The dedicated agent subdirectory leaves the
shared browser-shim cache permissions unchanged. Logs and a persistent lock file live beside it. An
overlong or unsafe path fails closed and leaves SSH exec available; there is no `/tmp` fallback.
## Collection

A single host observer in `internal/domain/events` runs lightweight live collection `5 s` after each
host's previous observation finishes while event subscribers or REST readers need it. It observes
every configured host. These cycles read no stopped-session transcripts and run no availability
probes.

REST dashboard reads request full collection, including stopped sessions and availability probes,
through the same host loop. A full result is reused until the next live observation or the host loop
stops; a read waits for a requested full result without overlapping a script already in flight. Manual Refresh
(`GET /api/tasks?refresh=1`) invalidates configured hosts and wakes those loops. Configuration edits
and task mutations invalidate affected hosts; answered waits include their host, with legacy
requests invalidating all hosts. Host synchronization also removes deleted hosts' remembered and
persisted summaries. Observation stops when no REST reader or stream subscriber needs
that host. On-demand launch/resume validation remains separate. Live stream precedence is owned by
[Task events](events.md#task-dashboard).

### Full-collection diagnostics

The task application measures elapsed time once around each logical full collection at its operation
boundary: the dashboard host loop's full collection, an attach's task lookup, a resume's target lookup,
and a direct all-host collection. A host-agent observation that falls back to the SSH exec collector is
one logical collection and contributes one sample, whether it succeeds or fails. Lightweight live
attention collections are outside this series. The sample carries only the configured host identity and
elapsed duration; task IDs, states, errors, and file content never enter diagnostics. The wire surface is
[`GET /api/diagnostics`](../../api/tasks.md#get-apidiagnostics).

Observation traffic diagnostics are separate from that logical-collection latency series. An SSH
exec collection records one `observation` traffic sample around each fixed script execution, with
`bytes` equal to the script bytes sent plus the output bytes returned. That seam cannot separate
transport write acceptance from script execution, so it adds no blocked-write sample. A resident-agent
collection records each snapshot frame actually received on its subscription, with `bytes` equal to
the protobuf frame size; an unchanged or cached snapshot crosses no transport and accounts nothing.
Agent-availability probes that do not run a collection script are outside this series. Diagnostics
retain only totals and durations, never the script or observed content.

Each collection runs one fixed `sh -s` script per host
([Task collection security](../../security/tasks.md#task-collection)) reading only agent-written
files and own-user process tables. `internal/adapters/hostlink` composes the script from the
registered collection ports, executes it, reads the line protocol, and owns CLI-probe caching;
`internal/app` receives the parsed observation through `ports.HostObserver` and decides task
identity, state, availability, and actions:

| Read | Purpose |
|---|---|
| `~/.claude/sessions/*.json` | Live Claude sessions: `pid`, `sessionId`, `cwd`, `status`, `waitingFor`, `statusUpdatedAt`, `updatedAt`, `startedAt`, `version` |
| `~/.claude/projects/*/*.jsonl` changed in last `7 d` (newest `100`) | Stopped Claude sessions, first `"cwd"`, log mtime & size |
| `ps -U <own uid> -o pid=,ppid=,command=` | Live process liveness, agent detection, parent chains |
| Executable value of each such process (batched `ps -o exe` on procps Linux with the raw `readlink /proc/<pid>/exe` probe as fallback, `ps -o comm=` argv[0] on macOS) | Agent detection independent of whitespace in the command column |
| Exact argv of candidate agent PIDs as hex-encoded `/proc/<pid>/cmdline` bytes (Linux only) | Argument parsing without guessing whitespace boundaries in the rendered command |
| `tmux list-panes -a` with pane PID, session name, window-active and pane-active fields | Tmux session mapping and selected-pane Board detection |
| Working directory of candidate agent PIDs | Fallback CWD when no state file or session row supplies one |
| `PANEMUX_PANE_ID` in candidate process env (`/proc/<pid>/environ` Linux, batched `ps -E` compared with batched `ps -o command=` on macOS) | Pane lookup for agents outside tmux ([below](lifecycle.md#the-pane-of-an-agent-outside-tmux)) |
| `ps -U <own uid> -o pid=,etime=,command=` + open files (`/proc/<pid>/fd` or `lsof`) | Codex process age and open rollouts; Antigravity CLI open conversation files |
| Each open Codex rollout (mtime, size, first-line `cwd`, last non-`turn_diff` `task_*`/`turn_*` event, last `response_item` with `timestamp` in final `1 MiB`) + newest `thread_turns` row in `~/.codex/thread_history_1.sqlite` via `sqlite3 -readonly` | Live Codex session state |
| `~/.codex/sessions/*/*/*/rollout-*.jsonl` changed in last `7 d` with `originator == "codex-tui"` (newest `100`), first-line `cwd` & `cli_version` | Stopped Codex sessions and version |
| UUID-shaped `presence/<conversation ID>.lock` or `conversations/<conversation ID>.db` open below `~/.gemini/antigravity-cli` by an interactive `agy`, joined with its `conversation_summaries.db` row and bounded transcript tail | Live Antigravity CLI sessions: pid, conversation ID, summary status/times/flags, working directory, transcript mtime & size, final step |
| Top-level (`parent_conversation_id` empty) rows of `~/.gemini/antigravity-cli/conversation_summaries.db` modified in last `7 d` (newest `100`) via `sqlite3 -readonly`, with transcript mtime & size | Stopped Antigravity CLI sessions |
| `~/.local/share/devin/cli/session_locks/*.lock`, joined with each valid session's row in `~/.local/share/devin/cli/sessions.db` via `sqlite3 -readonly` | Live Devin CLI sessions: lock PID, session ID, created/last-activity times, transcript version signals, working directory |
| Visible (`hidden = 0`) rows of `~/.local/share/devin/cli/sessions.db` active in last `7 d` (newest `100`) via `sqlite3 -readonly`, with their `message_nodes` version signals | Stopped Devin CLI sessions |

Line protocol: `::panemux-tasks v2`. Common sections: `ps`, `exe`, `tmux`, `cwd`, `argv`, `env`; agent sections
namespaced by [registry ID](../agent-registry.md): `claude/state`, `claude/transcripts`,
`agy/open`, `agy/conversations`, `codex/open`, `codex/permission` (emitted even without a hook),
`codex/rollouts`, `devin/locks`, `devin/sessions`. Live sections
precede `ps` so exiting processes are omitted. Missing requested sections or terminator fail that
host's collection. The script puts a newline before the header, so login-shell output before it—even
output without a trailing newline—is ignored. Missing probes (`tmux`, agent
dirs, `sqlite3`, compatible `stat`) emit zero rows—or, for Devin CLI locks without `sqlite3`, rows
without database metadata—rather than failing. Codex files are read under
`$HOME/.codex`, ignoring custom `CODEX_HOME` (open rollouts still identify live sessions, but
thread history and stopped sessions outside `$HOME/.codex` are not found).

The fixed script keeps those logical reads but batches their probes. Codex's process filter joins
one process-table scan with one executable scan instead of asking `ps` once per process. The open
rollout set is then read with one multi-file `stat`, one `tail`, one `head`, and one SQLite query
rather than one set of commands per rollout. Only paths confirmed by the batched `stat` are scanned.
Every scan argument is followed by `/dev/null`; its exact multi-file header terminates that file's
frame, while the rollout's own display header is never parsed as path text. GNU coreutils'
shell-quoted display spelling therefore cannot detach a file's metadata, and an unreadable rollout
degrades to an empty frame for that rollout instead of suppressing the frames on either side. If the
sentinel count itself is inconsistent, scan metadata is withheld fail-closed. A rollout content line
exactly equal to `==> /dev/null <==` can cause that inconsistency because rollout bytes and frame
boundaries share the multi-file tools' plaintext channel; this malformed-content collision is an
accepted compatibility boundary rather than a trusted state signal. When either scan is withheld, the
section adds one fixed tab-separated diagnostic row whose fields are `X`, `scan-metadata-withheld`,
and `<count>`. The count is the number of scan inputs only. Go detects that row and logs the onset and recovery with the host and count, never a
rollout path or content; tasks, API, UI, and the existing degradation remain unchanged. On Linux, open-fd targets
use one multi-file `readlink -z` whose NUL-framed bytes are checked through one `od`/`awk` pipeline
and reconstructed as bytes without a newline-delimited channel when that form is available; hosts
without it keep the exact per-fd probe. On Linux the common
executable section uses one procps `ps -o pid=,exe=` scan when available, falling back to the exact
per-PID `readlink` probe on a `ps` without that column. Linux cwd keeps the raw per-candidate `/proc`
probe: batch `lsof` escapes non-ASCII bytes instead of carrying the raw path, so using it there
would change the value.
macOS environment collection batches its two `ps` readings across candidate PIDs. Linux exact argv
and `/proc` environment probes remain per candidate agent because the portable shell utilities the
fixed script uses cannot concatenate their raw or NUL-framed contents while preserving filename
boundaries; cwd likewise remains exact rather than using lossy batch `lsof` output.
These are implementation batching details only: row shapes, filtering, degradation, and Go parsing
are unchanged.

The `exe` value has OS-specific meaning: Linux reports the resolved executable path with the
kernel's ` (deleted)` suffix removed, while macOS reports argv[0]. Both are process-controlled
detection hints, never trusted proof of provenance; values containing control characters are
omitted. The same rule applies to process cwd rows. Linux reads the raw `readlink` value and drops
it when it contains a control character. A procps batch spelling containing `?` is not trusted to be exact, because procps also uses that replacement for control or invalid bytes; those PIDs are reread through the raw fallback before use. macOS `lsof -F` does not print a raw newline in a file
name: it uses printable C-style, caret, or hexadecimal escapes (a newline is the two characters
`\n`), with literal backslashes doubled. The collector recognizes escape forms representing control
characters and omits such a cwd row; caret notation is indistinguishable from the same printable
characters and fails closed. Codex's open-rollout and Antigravity CLI's open-conversation probes follow the same rule: a Linux
`/proc/<pid>/fd` target containing a control character is dropped before the path is read or
printed, and macOS `lsof` names pass through the same escaped-control filter. The Linux `argv`
section is hex-encoded exact argv for candidate agent processes only and is limited to complete
NUL-terminated vectors of at most 64 KiB.

## States

| State | Meaning | Derivation |
|---|---|---|
| `wait` | Running, waiting for input | Live Claude `status: "waiting"` (`waitingFor` reason), Codex waiting on `request_user_input` / unanswered permission hook, or Antigravity CLI's final planner `ask_question` |
| `busy` | Running and working | Live Claude `status: "busy"`, live Codex `inProgress`/`task_started` without a wait, or Antigravity CLI summary/transcript evidence of continuing work |
| `idle` | Running, awaiting next instruction | Live Claude `status: "idle"`, live Codex completed/aborted/leftover turn, or Antigravity CLI terminal summary/transcript evidence |
| `run` | Live process with no detailed state | Interactive `codex` holding no rollout ([Codex sessions](#codex-sessions)); interactive `agy` holding no conversation file yet; every live Devin CLI process, because Devin CLI records no turn state ([Devin CLI sessions](#devin-cli-sessions)) |
| `unknown` | Live process with unreadable/unknown state | Live Claude with missing/unreadable state or unknown `status`; live Codex with no turn info or unknown turn status/event; live Antigravity CLI with missing metadata or an unknown summary/transcript value |
| `stop` | No live process handling session | Conversation log / `codex-tui` rollout / Antigravity CLI conversation row / visible Devin CLI session row with no live process |

- Claude matching requires an exact lower-case path component `claude` or `claude-code` in the
  host-reported executable value, or in the first script argument a `node`/`bun`/`deno` executable
  runs. On Linux the exact argv is used verbatim. Without it, arguments are read only when the
  command begins with the whole host-reported value, while an empty value keeps the legacy
  first-field fallback; only the first whitespace-rendered script argument is then examined. An
  npm-installed Claude script below a directory containing spaces is therefore not detected on
  macOS, where this collection cannot recover exact argv. That fail-closed limitation keeps a
  `cli.js` path passed as a later argument to another program from being mistaken for Claude;
  unambiguous exact-argv collection is left to the resident-agent design. A mismatched spelling
  fails closed rather than guessing an argv[0] boundary inside a directory or argument.
  `-p`/`--print` remains headless. State files count only while their `pid` matches such a process
  (`procStart` unused); duplicate live files keep the newest update; `/resume` switches `sessionId`
  in place (previous becomes stopped).
- Unreadable state files are diagnostics, never tasks; a live process without readable state
  becomes `unknown` with process CWD, claiming that directory's newest log so it is not duplicated
  as stopped.
- Stopped tasks are capped at the newest `50` session records per host across agents within `7`
  days, excluding Claude subagent logs (`<session>/subagents/*.jsonl`). `stop` does not distinguish
  clean exit, crash, or host reboot.
- State time uses `statusUpdatedAt` → `updatedAt` → `startedAt` (mtime for stopped), converted by
  age against the host's own clock (future times clamped to now).

## How a state is decided

The collection code of each agent reads its files into evidence and decides no state itself;
`Reduce` in `internal/domain/agent` decides every state from that evidence, in one order of trust:

| Source | What it reads | What it decides |
|---|---|---|
| Process | Whether the session's process runs | `stop` when it exited (since the log's last write); nothing else |
| State file | Claude's `status`, Codex's newest turn, Antigravity CLI's summary status and transcript ending, Devin CLI's session evidence (which carries no turn state), the fixture agent's `status` | `busy`, `wait`, `idle`, `run` (no detailed state) or `unknown` (a status this build does not know) |
| Hook | An unanswered Codex permission request of the turn in progress | Turns `busy` into `wait`; never wakes an `idle` session or decides without a state file |

- A running process with no state-file evidence is `unknown`; a state-file source can instead
  explicitly report no detailed session state (`run`).
- A state file's own wait (a Claude `waiting` status, a Codex question) wins over the hook's.
- A hook's wait marked `Input given` no longer waits: the hook's record stays after its request
  was answered, while a state file says itself when its wait ends.
- The wait signature is made in the same place, from the evidence that decided the wait.
- Each collection decides a session from one observation. Within it the newest evidence of each
  source holds (a process seen running and exited at once has exited), so the order the evidence
  is listed in, and repeats, decide the same state.

## Unreadable state files

Claude's driver owns the one `~/.claude/sessions` parser. Task collection uses it inside the
driver, and the same driver uses it in its pane working-directory resolver. Under
`~/.claude/sessions`, a valid JSON object requires
positive integer `pid` and `sessionId` matching `^[a-zA-Z0-9_-]+$` (other fields optional; wrong
types ignored). Classification order:

| `reason` | Label | Detail |
|---|---|---|
| `not_json` | Not valid JSON | JSON parser error, or `not a JSON object` for array/scalar/`null` |
| `invalid_pid` | pid missing or not positive | `pid is missing`, or `pid: <raw>` |
| `invalid_session_id` | sessionId missing or not a session ID | `sessionId is missing`, or `sessionId: <raw>` |

Unreadable `<pid>.json` is reported only while `<pid>` is a live Claude process (leftovers ignored;
crash/kill cleanup by Claude is unconfirmed); filenames without a pid are always reported. The
server logs unreadable/reason-change/recovery/disappearance once per `(host, full filename)` (names
differing beyond truncation stay distinct). API/log text replaces control/invisible format chars
with `U+FFFD` and truncates filenames to `128` chars and details to `120` chars. Presentation lives
in [Host tools and diagnostics](../../ui/tasks.md#host-tools-and-diagnostics).

To fix a file: inspect `~/.claude/sessions/<file>` against `pid` and `sessionId` (matching
`~/.claude/projects/*/<sessionId>.jsonl`). Partial writes (`unexpected end of JSON input`) usually
self-heal on the next poll; leftovers with no live pid can be moved aside (their log keeps the
stopped session); if an agent update breaks every file, use *Copy details* to report the format
change rather than hand-editing files the agent rewrites.

## Agent availability

Each host's `availability` in [`GET /api/tasks`](../../api/tasks.md#get-apitasks) tracks `(agent,
capability, status, reason, detail, observed_version)` with changes logged (`auth_missing` is
reserved and not emitted):

| Capability | Status / reason | Condition |
|---|---|---|
| any | `unknown` / `not_probed` | No full collection yet, or (`launch`/`resume`) no probe answer for the host |
| `launch`, `resume` | `available` | Probe found agent CLI |
| `launch`, `resume` | `unavailable` / `cli_missing` | Probe found no CLI on exec or login-shell `PATH` (`collect` unaffected) |
| `launch`, `resume` | `unknown` / `probe_failed` | Probe failed, timed out, or printed unexpected output |
| `collect` | `available` | Last full collection parsed everything the agent wrote |
| `collect` | `degraded` / `unknown_format` | Last full collection saw unparseable structure or unknown status/event |
| `collect` | `unknown` / `probe_failed` | Last full collection failed (host unreachable/unreadable; detail is host error) |

Task actions derive from declared adapters and host probes (undeclared/unknown agents offer no
actions; non-stopped tasks never offer `resume`; requests for undeclared capabilities or unknown
agents return `400`):

| Action | Status / reason | Condition |
|---|---|---|
| `resume` | `unavailable` / `session_info_missing` | Session ID rejected by resume adapter, or CWD unrecorded |
| `resume` | host `resume` status | Otherwise (`available`, `unavailable`/`cli_missing`, `unknown`/`not_probed` or `probe_failed`) |
| `summary` | `unavailable` / `session_info_missing` | No valid session ID (UUID for Antigravity CLI or Codex, `^[a-zA-Z0-9_-]+$` for Claude, `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$` for Devin), or conversation record not found |
| `summary` | `available` | Otherwise (`summaries_enabled` is separate from the action) |

- Cached `cli_missing` refuses launch/resume with `409` before execution (before recollection on
  resume) using the launch script's fixed message. The refusal drops that cached answer through
  the host-level probe reset without dialing or probing; because the host is then `not_probed`,
  a later attempt is optimistic, and the next full collection probes again. `not_probed`,
  `probe_failed`, or degraded collection never blocks launch.
- **CLI probe**: runs asynchronously after a successful full dashboard collection (one per host;
  `GET /api/tasks` does not wait), `5 s` timeout, `5 min` TTL, looking up absolute executable
  paths on exec then login-shell `PATH`
  ([Task agent probe](../../security/tasks.md#task-agent-probe)). The probe runs over the host's
  current connection, but its answer belongs to the configured host whether it succeeded or
  failed: automatically redialing or replacing that connection neither discards the answer nor
  probes again within the TTL. One host-level reset clears the host's remembered answer and
  advances its probe generation, so a probe started before the reset cannot write its result
  when it finishes afterwards; if that old probe is still running, a probe of the new generation
  may start beside it. The reset happens when `POST /api/tasks/hosts/{name}/reconnect` asks for
  a reconnect, when the configuration writer forgets the host, when the host falls out of
  observation, and when cached `cli_missing` refuses a launch or resume. It does not probe by
  itself: the next full collection does. Probe failures never affect collection or connections.
  A changed answer is published as an `availability` frame on `/ws/events`
  ([Availability](events.md#availability)); a reset publishes the answer's removal as
  `not_probed` without waiting for that collection, and an unchanged answer is not published
  again.
- **Unknown formats**: counted per live session (deduplicated across multiple FDs for one rollout),
  covering unreadable Claude JSON, malformed agy or `codex/open`/`codex/rollouts` rows (live Codex
  with malformed open row becomes `unknown`, not `run`), unknown Claude `status` (omitted accepted as
  older release), unknown agy summary or transcript statuses/events, unknown `thread_turns` status
  (outside `inProgress`, `completed`, `interrupted`, `failed`), and unknown tail turn events. Detail
  summarizes counts, up to `3` sanitized `120`-char examples, and up to `3` newest observed versions
  (`version` / `cli_version`, never compared).

## Wait signature

A `wait` task carries opaque `wait_signature` (`w1-<SHA-256 hex>`) over `(host, agent, session_id,
agent-recorded wait start on host clock, wait kind)`—consistent across collections, reloads,
reconnects, `GET /api/tasks`, and `/ws/events` ([The wait ID](events.md#the-wait-id)).

- **Claude**: positive `statusUpdatedAt` + `waitingFor` (`updatedAt`/`startedAt` never substitute).
- **Codex**: `timestamp` prefix of the last `request_user_input` `response_item` line, or hook
  timestamp for permission requests—so a second question or permission request in the same turn gets
  a fresh signature.
- **Antigravity CLI**: `created_at` of the final `PLANNER_RESPONSE` transcript step whose
  `ask_question` tool call started the wait.
- Never derived from panemux clock, collection time, rollout mtime, or turn start alone; a `wait`
  without a valid wait start omits `wait_signature`.

## Antigravity CLI sessions

- **Open conversation file = live session**: an interactive `agy` process holds a UUID-named
  `presence/<conversation ID>.lock` or `conversations/<conversation ID>.db` under
  `~/.gemini/antigravity-cli` (compared after the home symlink is resolved, as `/proc` and `lsof`
  report the physical path; macOS `lsof`'s printable escaping of non-ASCII bytes and backslashes is
  normalized too). Repeated open files of one conversation are one session. When one
  process holds different top-level conversations open, panemux cannot tell which one its pane shows
  and reports the process as `unknown` rather than choosing one. A process holding none is still a
  pid-only `run` task
  while it starts or waits for its first instruction; print mode and non-interactive subcommands are
  filtered out by the driver-owned interactive rule. Child conversations (`parent_conversation_id`
  set) never become top-level tasks.
- **Conversation metadata**: the live row joins the open conversation with
  `conversation_summaries.db` through `sqlite3 -readonly`. The row supplies the vendor run status,
  modification time, parent ID, `not_fully_idle`, `killed`, and `workspace_uris`; the first file URI
  is the working directory, with the process CWD as fallback. Scalar metadata containing a protocol
  delimiter becomes a fixed invalid sentinel and makes the row malformed/`unknown`; valid workspace
  JSON is normalized, while invalid workspace JSON uses the same sentinel instead of being joined
  into a trusted path. Without the database, `sqlite3`, or a row, the open conversation still names
  the session and its state is `unknown` unless the transcript establishes one.
- **State**: a final `PLANNER_RESPONSE`/`DONE` transcript step invoking `ask_question` is `wait`
  (`"a question from Antigravity CLI"`) and its `created_at` starts and signs the wait. A summary
  status of `CASCADE_RUN_STATUS_RUNNING`, `CASCADE_RUN_STATUS_BUSY`, or
  `CASCADE_RUN_STATUS_CANCELING`, `not_fully_idle`, a transcript step still `RUNNING`, a final
  `USER_INPUT` marked `DONE`, or a final planner step invoking another tool is `busy`. `killed`,
  `CASCADE_RUN_STATUS_IDLE`, a final planner answer without another tool, a final `SYSTEM_MESSAGE`
  marked `DONE`, and terminal `CANCELED` or `ERROR` transcript steps are `idle`. Anything else,
  malformed data, or an unknown status/event is `unknown` and counted as `unknown_format`. Tool
  permission prompts cannot yet be distinguished from other work, and a final `GENERIC`/`DONE` step
  is not idle by itself because it may be one tool result in a turn that continues.
- **Transcript fingerprint**: live and stopped sessions use the transcript file's mtime and size as
  the summary log version. Collection reads only the bounded final line for state; it does not read
  conversation text into the task protocol. The line is carried complete up to `64 KiB`; a longer
  final record becomes the fixed `#truncated` sentinel and makes the session `unknown` rather than
  being cut into malformed partial JSON.
- **Stopped sessions**: top-level rows modified in the last `7 d`, newest first and at most `100`
  before the shared stopped-task cap, are stopped when no live session has the conversation. The SQL
  query applies that newest-row cap after excluding rows whose workspaces are all exact `file:` URI
  spellings below the panemux host's summary cache location
  (`<cache>/panemux/agy-summary/panemux-agy-summary-<random digits>/cwd`), so routine summary runs
  cannot push eligible user conversations out before Go sees them. At startup Go validates the cache
  spelling it gives the runner and the symlink-resolved spelling a process can observe, and compares
  both the raw spelling and the standard percent-encoded spelling, with an empty or `localhost`
  authority. A spelling Go would not itself hide is not put into SQL; mixed, malformed, or otherwise
  unrecognized raw spellings stay in the SQL result for Go's conservative judgment. Invalid
  workspace JSON is withheld from the stopped row's working directory and recorded as malformed, but
  does not hide the identifiable conversation. As with the other agents, a pid-only live task
  that has no conversation yet claims one row in its working directory rather than listing it
  again; an ambiguous process with several open conversations does
  not claim one. panemux's own summary runs are the exception: a row is left out only when every
  valid file workspace URI without userinfo, query, or fragment has a cleaned path below the exact
  cache location panemux uses, `<cache>/panemux/agy-summary/`, and ends in the trailing shape
  `panemux-agy-summary-<random digits>/cwd`. Both the cache spelling panemux passes to the runner
  and the symlink-resolved spelling a process can observe count as that location. Those spellings
  are captured when the collection script is composed and the same immutable facts are used when its
  output is later parsed. Because hidden rows never supply pane metadata, valid POSIX characters in
  the cache path do not disable the
  exclusion even when the shared pane-workdir allowlist would reject them elsewhere. The final Go
  judgment is lexical path shape after URI decoding and path cleaning, never conversation content.
  The same shape outside panemux's cache, mixed workspaces, a missing or malformed workspace value,
  and lookalike paths keep the row visible with the existing unknown/corrupt-workspace handling. A
  one-shot `agy -p` a person or another program runs in any
  other directory still appears as a stopped agy task: the summary table has no reliable launch-mode
  discriminator, and panemux does not invent one from conversation content.

## Devin CLI sessions

- **Lock = live session**: Devin CLI writes `<session ID>.lock` under
  `~/.local/share/devin/cli/session_locks`, recording the PID of the interactive `devin` process or
  its `devin acp` descendant (`devin 3000.17.20`). A lock explains every interactive `devin` whose
  process tree contains that PID; two locks naming one session list it once, using newest activity
  and then the smaller PID. A process no lock explains remains listed as `pid-<pid>` rather than
  looking stopped.
- **Session metadata**: the collection joins a lock with its visible (`hidden = 0`) row in
  `~/.local/share/devin/cli/sessions.db` through `sqlite3 -readonly`. The row supplies working
  directory, `created_at`, `last_activity_at`, `main_chain_id`, and the session's maximum
  `message_nodes.created_at` and `message_nodes.row_id`. Without the database, `sqlite3`, or row,
  the process CWD is the working-directory fallback and the times and transcript signals are
  omitted. The lock still names the session when metadata is absent.
- **State**: Devin CLI records no authoritative turn state (issue #301), so every live Devin task is
  `run`, never guessed `busy`, `wait`, or `idle`. Its fixed `state_note` is: "Devin CLI reports no
  detailed turn state; the dashboard only knows it is running." It carries no `waiting_for` or wait
  signature.
- **Transcript fingerprint**: for both live and stopped sessions, the summary log version uses
  the larger of `last_activity_at` and `max(message_nodes.created_at)` as its mtime,
  `max(message_nodes.row_id)` as its progress counter, and `chain:<main_chain_id>` as its stream
  marker when the chain head is positive. A new message therefore invalidates the summary even when Devin has not advanced
  `last_activity_at`, and a revert or branch switch that moves `main_chain_id` invalidates it even
  when the maximum row ID does not change. No log version is attached when all three signals are
  zero or absent. `created_at` still decides start and state times when `last_activity_at` is
  absent, but it is not transcript progress.
- **Stopped sessions**: visible `sessions` rows active in the last `7 d`, newest first and at most
  `100` before the shared stopped-task cap, are stopped when no live task has the session. As with
  Claude, a pid-only live task claims the newest row of its working directory as its own rather
  than listing it as a second, stopped task. Non-interactive processes such as `devin connect` and
  `devin worker` are not tasks and claim no row.

## Codex sessions

- **Open rollout = session**: the native interactive `codex` binary (not its npm node wrapper) holds
  the session rollout open for writing after the first instruction. After `/new` or `/resume` in
  TUI, two rollouts remain open; the one written last wins (same-second tie goes to the later
  creation timestamp in the filename; FD numbers are never used). Between `/new` and the next prompt
  no new rollout exists so the prior session remains displayed.
- **Turn state**: when `sqlite3` is installed and `~/.codex/thread_history_1.sqlite` (`codex-cli`
  0.157+) has a `thread_turns` row, the highest `rollout_ordinal` row decides; otherwise the last
  `task_started`/`task_complete`/`turn_aborted` in the rollout's final `1 MiB` decides. Unknown
  `thread_turns` statuses or unknown `task_*`/`turn_*` tail events (other than `turn_diff`) are
  never fallen through and yield `unknown` (counted as `unknown_format`; a known `thread_turns`
  status still decides past an unknown tail event).

| Newest turn | State | Since |
|---|---|---|
| `inProgress` / `task_started` + last `response_item` is `request_user_input` | `wait` (`"a question from codex"`) | Rollout last write |
| `inProgress` / `task_started` + unanswered hook permission record for this turn | `wait` (`"a permission request from codex"`) | Record timestamp |
| `inProgress` / `task_started` otherwise | `busy` | Turn start |
| `completed`, `interrupted`, `failed` / `task_complete`, `turn_aborted` | `idle` | Rollout last write |
| Nothing or unknown status/event | `unknown` | — |

- **Leftover turn guard**: a turn starting more than `2 s` before its process (via `ps` `etime`) is
  a leftover from a mid-turn kill and classifies as `idle` (without `etime`, taken as read).
- **PID-only `run`**: interactive `codex` holding no rollout (awaiting first prompt, startup screen,
  or running in the shared daemon); cannot be marked done or labeled. Dashboard launches pass
  `--no-daemon` so they stay here only while held at a startup screen.
- **Shared daemon (`codex app-server`)**: TUI without `--no-daemon` (`codex-cli` 0.157+) delegates
  the rollout to the daemon, appearing as a separate `location.kind == "daemon"` task using the
  daemon's PID/age (TUI itself shows as pid-only `run`). The daemon may hold the rollout after TUI
  exit (`idle`, unresumable). Non-TUI clients (desktop app) are excluded.
- **Stopped Codex sessions**: filtered to `"originator":"codex-tui"` (covering `"source":"cli"` and
  `"source":"vscode"`, excluding `codex_exec`, desktop app, and subagents) before applying the
  `100`-rollout collection cap.

## Codex permission requests

A Codex `PermissionRequest` hook (`internal/codexhook/codex_permission_hook.sh`, POSIX `sh`) records
approval waits so sessions enter `wait` and trigger [notifications](events.md). Installed per host
from the host menu and trusted manually in Codex `/hooks`. Host tool updates share
[update coordination](../relay/agmsg.md#update-coordination); security rules live in
[Codex permission hook security](../../security/tasks.md#codex-permission-hook).

- **Host menu check (`GET /api/tasks/codex-hook`)**:

| Host state | Display |
|---|---|
| No `~/.codex` and no `codex` on `sh -s` `PATH` | Omitted (local menu states no Codex found) |
| Neither hook file nor `hooks.json` entry | `Not installed` + `Install` |
| Exact embedded hook, executable, and entry present | `Installed` |
| Older/edited/non-executable hook or partial setup | `Update` |
| Invalid `hooks.json` structure or `> 1 MiB` | `Cannot install:` + reason (no button) |
| Check failed (connection/EOF) | `Not checked:` + reason |

- **`Install` / `Update`**: writes embedded hook to `~/.local/bin/panemux-codex-permission-hook.sh`
  (`0755`) and adds a `PermissionRequest` entry (`timeout: 1`) to `~/.codex/hooks.json` if absent,
  preserving other keys/hooks and literal `&`, `<`, `>` with 2-space indentation and sorted top-level
  keys. Prepares a temp file in `~/.codex` before copying in place (preserving symlinks/mode; read-only
  reports `~/.codex/hooks.json is not writable` untouched; partial copy keeps recovery temp path;
  hook `> 1 MiB` shows `Update` unread; invalid `hooks.json` writes neither file). Panemux never
  trusts or checks `/hooks` trust. Manual installs at another path show `Not installed` and must
  remove duplicate entries manually if later installed via menu.
- **`Update automatically`**: persisted per host in `~/.config/panemux/codex-hook.json`
  (`{"version":1,"auto_update":["","gpu-box"]}`, mode `0600`; unreadable files report error, disable
  checkbox, and are never overwritten). When enabled on an `Update` host, updates automatically on
  host-menu open, immediately when turned on while `Update` is shown, and once in the background on
  first successful collection after startup (never auto-installs `Not installed`, never updates
  Codex itself, runs at most once per host per process; automatic update failures are not retried
  until restart, and a successful manual `Update` clears the message).
- **Hook record & collection**: hook writes `<session ID> <turn ID> <unix seconds>` (hex/dash IDs
  only, no command/conversation text) to `~/.local/state/panemux/codex-permission/<session ID>`,
  prunes files `> 7 d` old, prints nothing, and exits `0`. `codex/permission` matches the active
  turn by `task_started` turn ID (or record time `>=` turn start if `task_started` left the final
  `1 MiB`). `Input given` (`POST /api/tasks/input-given`) records answered `wait_signature` in memory
  only (per host; next request in the same turn waits again).
- **Known limits**: Codex invokes the hook even before auto-approving a command and writes nothing
  when the operator answers in the pane, so the wait remains until turn end or `Input given`.

### Manually verifying a permission request

1. Install the hook on the target host and trust it in Codex `/hooks`.
2. Start Codex with `sandbox_mode = "workspace-write"` and `approval_policy = "on-request"` (no
   `approval_policy = "never"` profile; writes inside checkout or `/tmp` do not prompt).
3. Ask Codex to run `curl -sI https://example.com` (or `touch ~/panemux-approval-test` if network is
   allowed, then remove it).
4. Confirm `Waiting for input`, press `Input given` to clear, confirm a second request in the same
   turn waits again, and confirm ending the turn clears it automatically
   ([scenarios J51 and J53](../../scenarios.md#j-the-task-dashboard)).
