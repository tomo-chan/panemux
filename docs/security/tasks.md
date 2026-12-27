---
type: Security Requirement
title: "Task dashboard security"
description: "Fixed task collection and probe scripts, pane working-directory resolution, launch/resume shell handover, Claude, Codex, Antigravity CLI, and Devin CLI summary runners, and the Codex permission hook."
---

# Task dashboard security

> Part of [Security overview and invariants](overview.md).

## Task collection

The task dashboard ([behavior](../backend/tasks/collection.md)) collects on the panemux host and
every `ssh_connections` host without letting request, config, or host text become command text:

- `collectScript` and `attentionScript` compose once at startup from Go constants and collect
  adapter fragments. Process hints enter the awk alternations only as regex-escaped literals, in
  two validated shapes: a path-component hint (`[a-z0-9-]+`) — the shape registry wildcard
  patterns are normalized to — or a slash-led command path fragment (`/[A-Za-z0-9@/._-]+`, matched
  only up to a whitespace or end boundary). Neither shape can carry shell quoting or regex
  controls into the script. Executable paths are data read by fixed
  `ps`/`readlink`/`lsof` invocations and are never executed or spliced into a command. The protocol emits
  a newline before its exact header line, so even startup stdout without a trailing newline cannot
  merge into the header; the parser accepts only an exact header line and ignores earlier stdout.
  Periodic attention collection runs with active
  subscribers or Board pane demand, at most once concurrently and 5 seconds after completion per
  host. REST full collection and explicit refresh use the same loop without overlapping scripts.
- Execution runs `sh -s` with the script on stdin (local `HOME` from `internal/homedir` and
  process-group kill on context cancellation). Hosts are dial data via the guarded
  [SSH connection API](../api/workspace.md#apiconfigssh-connections) (rejecting control
  characters, never returning passwords, no `ProxyCommand`/`ProxyJump` fields).
- Remote Git inspection validates host-reported CWD with `validRemotePath` + `shellQuotePath`;
  local Git execution in `internal/adapters/localtools` uses `ports.SanitizeGitExecDir` +
  `cmd.Dir`; `gh pr view` uses discrete argv with caller-fixed field lists.
- Only the collecting user's processes are listed (`ps -U "$(id -u)"`). On Linux their executable
  values come from one procps `ps -o pid=,exe=` scan when available, with raw
  `readlink /proc/<pid>/exe` as the compatibility fallback; either spelling has the kernel's
  ` (deleted)` suffix removed. A procps spelling containing `?` is reread through the raw fallback because procps uses that replacement for control or invalid bytes as well as a literal question mark. On macOS `ps -o comm=` supplies argv[0] instead of executable provenance. Either value is
  process-controlled data: it is never trusted to choose a file to read or a program to run. A value
  containing a control character is dropped rather than printed into the line protocol. Process cwd
  rows follow the same rule for Linux's raw `readlink` probe. macOS `lsof -F` prints non-printable
  filename bytes in printable C-style, caret, or hexadecimal escapes rather than as raw bytes; the
  collector rejects rows whose escaped name represents a control character, with ambiguous caret
  notation failing closed. Linux also
  carries the exact argv of prefiltered candidate agents as hex-encoded `/proc/<pid>/cmdline` bytes
  (NUL-terminated, at most 64 KiB), so NULs, spaces, and newlines cannot become protocol rows; Go
  rejects malformed or truncated rows. Codex open-file probes apply the same process-path
  rule before a rollout path is read or printed: a Linux `/proc/<pid>/fd` target containing a
  control character is dropped, and the shared macOS `lsof` filter drops escaped-control names.
  Where multi-file `readlink -z` exists, Linux fd targets cross no newline-delimited channel: the
  NUL-framed target bytes are hex-encoded by `od`, checked in one `awk`, and reconstructed through
  fixed octal escapes, so a newline-bearing target is rejected as data rather than becoming extra
  rows; other Linux hosts keep the raw per-fd
  fallback. They retain only `rollout-*.jsonl`, read with batched multi-file `stat`/`tail`/`head`
  probes and `awk` (never executed). Each scanned file is followed by `/dev/null`, whose exact
  multi-file header terminates that file's frame; file identity is that frame ordinal, not the visual
  header spelling that coreutils may shell-quote. A read failure is confined to its own empty frame,
  while an inconsistent sentinel count withholds scan metadata rather than guessing across a boundary.
  A rollout content line exactly equal to `==> /dev/null <==` can forge that boundary in the same
  plaintext channel; this malformed-content collision is accepted because it only suppresses scan
  evidence, never reassigns one file's bytes or metadata to another. The fixed diagnostic row emitted
  for that case carries only the scan-input count, and the Go log carries only the host and count.
  The only interpolated
  SQLite values in the one read-only query against
  `~/.codex/thread_history_1.sqlite` are the stripped session IDs restricted to lowercase hex and
  `-` (`stdin` `/dev/null`, double-quoted query; Go additionally requires a UUID).
- Antigravity CLI collection applies the same process-path and open-fd control-character rules,
  resolves the home with `cd -P`/`pwd -P` before comparing because `/proc` and `lsof` report the
  physical path, also comparing the printable spelling `LC_ALL=C` lsof gives bytes ≥`0x80` and
  backslashes, keeps only exact `presence/<ID>.lock` or `conversations/<ID>.db` paths below
  `.gemini/antigravity-cli`, and restricts the ID to the UUID-shaped hex/dash form in the shell
  before the one place it is interpolated into SQL; Go reparses the full UUID before using a row.
  `sqlite3 -readonly` reads `conversation_summaries.db` with `stdin` `/dev/null`. Apart from the
  startup-composed summary-location predicate described below, the stopped-session query is constant.
  A scalar metadata value containing tab or CR/LF becomes the fixed
  `__agy_invalid__` sentinel rather than having the delimiter deleted; Go treats a live row as
  malformed and `unknown`, and withholds a stopped row's corrupt workspace. Deleting the delimiter
  could otherwise concatenate corrupt text into a trusted vendor status. For `workspace_uris`,
  nonempty valid JSON is normalized with SQLite's `json()`; invalid JSON is the same sentinel in
  both live and stopped queries, so insignificant JSON whitespace cannot split a protocol row and
  corrupt JSON cannot concatenate into a trusted path. The transcript path is formed only from the
  validated ID; the shell reads at most the final
  `1 MiB`, discards the window's first physical line when the file is larger because it may be a
  partial record, and carries one complete final nonempty line up to `64 KiB` after deleting control
  bytes. A longer final record, or a window too short to prove one complete record, becomes the fixed
  `#truncated` sentinel rather than partial JSON. The shell never executes or interprets transcript
  content; Go alone JSON-decodes that bounded line.
- Stopped Antigravity CLI rows for panemux's own summary runs are excluded only when every decoded
  workspace is a valid local `file:` URI without userinfo, query, or fragment whose cleaned path is
  below the exact summary cache location panemux uses, `<cache>/panemux/agy-summary/`, and ends in
  the trailing shape `panemux-agy-summary-<random digits>/cwd`. Both the cache spelling panemux
  passes to the runner and the symlink-resolved spelling a process can observe count as that
  location. Because a hidden row never supplies pane metadata, valid POSIX cache characters such as
  apostrophes or shell metacharacters cannot disable the exclusion there; the same shape outside
  that exact cache location remains visible. Before applying its newest-row cap, SQL excludes rows
  matching those same cache spellings. Go composes that predicate once at startup and the collection
  adapter keeps the same immutable spellings for later asynchronous parsing, so the SQL and final Go
  judgments cannot diverge if process-level test substitution changes after composition: each
  candidate must parse as a local `file:` URI prefix that decodes to the same location and that Go's own
  summary-workspace predicate would hide. Both the raw spelling and the standard percent-encoded
  spelling, with empty or `localhost` authority, are embedded as SQL string literals with `'`
  doubled; the complete predicate is shell-quoted as data before the script expands it into the
  fixed here-doc. SQL therefore cannot exclude a spelling outside Go's final display filter, while
  encoded, mixed, malformed, or unrecognized metadata stays visible for that judgment. This is a
  lexical path-shape judgment, never a read of conversation content. Empty, malformed, non-file,
  mixed, or merely lookalike workspace values do not match and keep their existing visible or
  `unknown` handling.
- Devin collection validates each `<session ID>.lock` filename in the shell (leading ASCII
  alphanumeric, then only ASCII alphanumeric/`_`/`-`, at most 128 characters) before interpolating
  it into the SQLite query. `sqlite3 -readonly` reads `sessions.db` with `stdin` `/dev/null`;
  carriage returns and line feeds are stripped from the working directory inside SQL so one row
  cannot become several protocol lines. The per-session transcript version signals are computed in
  constant SQL from `message_nodes` (`max(created_at)`, `max(row_id)`) and `sessions.main_chain_id`;
  no host text enters them. Go reparses positive numeric PIDs, non-negative numeric timestamps,
  row IDs and chain IDs, and the full session-ID shape `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$` before
  using any row. The stopped-session query itself is constant and reads only visible (`hidden = 0`)
  rows.
- Outside the process executable/cwd/open-fd probes, the remaining path-bearing agent rows do not
  carry raw kernel-reported paths: Claude and Codex stopped-session rows carry file basenames whose
  session IDs Go revalidates, embedded transcript cwd values are JSON strings Go decodes (malformed
  fragments decode to empty), and Devin CLI working directories are the final tab-separated field
  after SQL removes carriage returns and line feeds.
- All task routes, `/ws/events`, and its compatibility alias `/ws/tasks/events` apply the
  [shared browser request guard](auth.md#shared-browser-request-guard).
  Task records write `~/.config/panemux/tasks.json` via `fileops.AtomicWrite` and render labels as
  plain text; event frames omit conversations, prompts, command lines, and PIDs.
- Host output is untrusted: `parseCollectOutput` requires `^[a-zA-Z0-9_-]+$` for session IDs and
  rechecks `validTmuxSessionName` before offering attach. `PANEMUX_PANE_ID` is read from Linux
  `/proc/<pid>/environ` or macOS batch `ps -E` (stripping argv reported by batch `ps -o command=`,
  refusing multiple ` PANEMUX_PANE_ID=`
  matches, printing only `A-Za-z0-9_.-`; a single space-prefixed embedded occurrence on macOS is an
  [accepted limitation](../decisions/tasks.md#opening-an-agent-outside-tmux-through-panemux_pane_id-2026-09-262026-09-27-issues-254-263);
  Go rechecks `^[A-Za-z0-9_.-]{1,128}$` and uses it only to focus an existing pane).
- Clickable links accept only `http`/`https` from `gh` (`closingIssueLinks`) and `https`
  `url_template`s with `<num>` after host (`validAutolinkURLTemplate`, rechecked by `HttpUrlSchema`;
  identifiers restricted to `isAutolinkIDByte`).
- Unreadable state file diagnostics pass `boundedText` (valid UTF-8, control/invisible chars →
  `U+FFFD`, capped at 128/120 chars, `%q`-quoted in logs, text-only in UI).

## Task agent probe

`probeScript` (`internal/adapters/hostlink/probe.go`) composes once at startup from Go constants with
`[a-z0-9-]` registry IDs for agents declaring `launch` or `resume`, running via `sh -s` under a
dedicated 5-second context. Lookup checks `command -v "$1"` then `"${SHELL:-/bin/sh}" -lc "command
-v $1"` with `/dev/null` stdin, accepting only an absolute executable regular file and **never
executing the CLI**. the probe parser skips greeting text before `::panemux-probe v1`, accepts
only `cli <id> found`/`missing` once per ID, and requires `::end`. Probe failures do not affect
collection or drop connections; host detail strings and unknown-format examples/versions are
sanitized via `boundedText` (120/32 chars, max 3 each) and rendered as text only.

## Pane working-directory resolution

Pane worktree resolution ([behavior](../backend/workspace/sessions.md#worktree-resolution)) is an
internal fixed pipeline, not request-supplied script text. The vendor-neutral host implementation
lists a process's open files with numeric-PID `/proc/<pid>/fd` `readlink` calls on Linux or literal
`lsof` on macOS. The returned paths are data and are never executed or spliced into a command.

Antigravity CLI uses the host port's home-anchored open-file evidence rather than suffix-matching
raw newline output. Locally the host canonicalizes the user's home with symlink resolution before
anchoring; Linux reads `/proc` symlinks and macOS uses `lsof -F n0`'s NUL-terminated
machine-readable fields. lsof's documented printable escaping (doubled backslashes, C/control and
hexadecimal byte forms) is decoded in one pass before comparison, and malformed escape shapes are
dropped. The fixed SSH probe emits NUL-terminated home/name fields: it reports the physical home
selected by `cd -P`, marks raw `readlink -n` results with `N` plus an explicit NUL terminator when
`/proc/<pid>/fd` exists, and reaches `lsof -F n0`'s escaped `n` fields when it does not. Before the
frame it prints a per-probe random marker line, preceded by a newline so even startup output without
one cannot merge into it; Go discards all stdout before the first exact marker and treats a missing
marker as an error. NUL cannot occur in a Unix pathname, so a newline-bearing name cannot become
another evidence record. The host
accepts only paths exactly
below the canonical home's `.gemini/antigravity-cli`, drops paths containing control characters,
and returns root-relative paths. Its driver then accepts only a direct UUID basename of
`presence/<conversation ID>.lock` or `conversations/<conversation ID>.db`. The desktop application's
`.gemini/antigravity` sibling, nested lookalikes, and SQLite `.db-wal`/`.db-shm` names do not match.
Multiple distinct candidate conversation IDs fail closed; fd enumeration order is never a tie-breaker.
The UUID is rechecked in Go before use. Its workspace query is fixed SQL except for that validated UUID: it reads
`conversation_summaries.db` through `sqlite3 -readonly` with stdin closed (discrete argv locally;
a single-quoted query and `</dev/null` over SSH), recursively bounded at depth 16. SSH does not
pipe sqlite through `head`, so sqlite's exit status and a missing `sqlite3` (exit 127) remain
distinguishable and match the local error contract; Go keeps the first output line. Each row
carries its recursive depth and UUID prefix, and the tab-joined rows form one line because
`SQLiteScalar` keeps only the first line; Go sorts those prefixes rather than relying on SQL
aggregate input order. SQL removes tab and CR/LF characters from `workspace_uris` before joining
(valid JSON strings cannot contain a raw tab, while insignificant JSON whitespace can); the JSON is
parsed only in Go. Only `file:` URIs with an empty or `localhost` authority are used,
percent-decoding is done by `net/url`, and every resulting working directory must be an absolute
path matching the shared remote-path allowlist before it can influence pane metadata. A missing
`sqlite3` yields no recorded workspaces rather than executing a fallback parser.

## Task launch and resume

`POST /api/tasks` and `POST /api/tasks/resume` ([behavior](../backend/tasks/lifecycle.md#starting-and-resuming-tasks)) compose
the launch application's constant script template + driver fragments (validated to set only their
variable, stay in `case`, and use declared refusal codes) and execute via literal `sh -s`:

| Placeholder | Source and check (refuse rather than escape) |
|---|---|
| agent | Registered ID with requested launch/resume driver (no quotes) |
| mode | Constant `new` or `resume` |
| session ID | `crypto/rand` UUID (new Claude), empty (new Antigravity CLI, Codex, or Devin CLI), or request ID revalidated by the resuming agent's driver (UUID for Antigravity CLI, Claude, and Codex; `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$` for Devin CLI) |
| tmux name | `task-` + 8 ID/random hex chars, or `task-` + first 8 hex digits of the Devin CLI session ID's SHA-256 on its resume; must pass `validTmuxSessionName` |
| heredoc tag | 32 `crypto/rand` hex chars (`^[0-9a-f]{32}$`) |
| working directory | Must pass `session.ValidateRemotePath` ([SSH path guard](process-and-ssh.md#remote-path-arguments-ssh-working-directory)) |
| first instruction | Nonempty, ≤32 KiB, no NUL, no line matching heredoc terminator |

CWD and instruction travel in quoted heredocs (`<<'PANEMUX_CWD_<tag>'`, `<<'PANEMUX_PROMPT_<tag>'`)
and double-quoted variables; session IDs and tmux names are single-quoted.

- **Shell handover**: Only literal `agy`, `claude`, `codex`, and `devin` are resolved to absolute
  executable files (Codex's binary dir appended **last** to `PATH` after rc). `tmux new-session -d -s <name> --`
  launches a fixed `sh -c` starter that reads and deletes the `mktemp` (`umask 077`) prompt file
  (kept out of `tmux` arguments because the tmux server retains a new session's initial client
  arguments for its lifetime), then either runs the agent directly or invokes an absolute executable
  `bash`/`zsh`/`sh` via `-lic` with one constant command expanding `PANEMUX_LAUNCH_*` variables
  (immune to rc `set --`/`shift`), removing the mode-`0600` handover marker, and unsetting all
  `PANEMUX_LAUNCH_*` and `PANEMUX_TASK_LAUNCH` variables before exec. `sh` is resolved before rc;
  CWD changes via `cd -- "$4"` / `cd -- "$1"` (never `tmux -c`, which expands `#` formats). Panemux
  never passes auth keys in argv, files, or `tmux -e`.
  - **Accepted residual exposure**: The prompt still enters the agent's own process arguments (and
    briefly the starter `sh`'s argv and shell environment during handover), so same-user `ps` can
    read it as with a manual CLI invocation. The user's own rc files execute inside that shell and
    can read or modify `PANEMUX_LAUNCH_*` (including the prompt). If rc exits or `exec`s another
    shell without handing over, the launch script detects the missing handover within 5 s, kills
    the created pane (preventing an orphaned shell from keeping `PANEMUX_LAUNCH_*` in its
    environment), removes the marker, and refuses with the fixed `shell-no-handover` error.
- **Fixed agent commands**:
  - New Antigravity CLI: `exec "$2" "--prompt-interactive=$1"` (the `=` form keeps a leading `-`
    in the prompt inside the option value)
  - New Claude: `exec "$2" "--session-id=$3" -- "$1"`
  - New Codex: `PATH=$PATH:${2%/*}; export PATH; exec "$2" --no-daemon -c check_for_update_on_startup=false -- "$1"`
  - Resume Antigravity CLI: `agy --resume=<id>` (UUID-only, `=` form prevents option injection)
  - Resume Claude: `claude --resume=<id>` (UUID-only, `=` form prevents option injection)
  - Resume Codex: `codex --no-daemon -c check_for_update_on_startup=false resume -- <id>` (UUID-only)
  - New Devin CLI: `exec "$2" -- "$1"`
  - Resume Devin CLI: `devin --resume=<id>` (allowlisted slug, `=` form prevents the ID from being
    parsed as an option or subcommand)
- Codex verifies `--no-daemon` in `"$bin" --help` before launch (`codex-too-old`); Antigravity CLI
  and Devin CLI have no driver preflight. Resumes recollect
  the host, allow only stopped tasks using their own log's guarded CWD, serialize per `(host,
  session)` (the launch application's lock), and use `tmux new-window -t "=<name>:" --` only when no running
  task exists there. Only `::panemux-launch` with fixed refusal codes declared by the template or
  drivers is read; label validation and normalization run before launch.

## Task summaries

Summary sinks run only when `task_dashboard.summary.enabled` is true
([behavior](../backend/tasks/lifecycle.md#summaries)). Excerpts never cross agents; invalid IDs
fail with `ErrInvalidSummary` before execution; missing CLIs report fixed messages without paths.

### Log reading and Claude runner

`transcriptScriptTemplate` runs as `sh -s` with constant byte counts and `validSessionID`
(`^[a-zA-Z0-9_-]+$`) inside `"$HOME"/.claude/projects/*/"$sid.jsonl"`, reading framed bodies by
header byte length. `newClaudeSummarizer` executes literal `claude` (no shell, empty temp dir,
excerpt on stdin, compile-time instruction after `--`) with:

- `--session-id <minted UUID>`, `--no-session-persistence`, `--setting-sources ""`,
  `--strict-mcp-config`, `--disable-slash-commands`, `--tools ""`,
  `--disallowedTools=<summaryDisallowedTools()>`, `--output-format=json`,
  `--json-schema <schema>`, `--system-prompt <literal>`, `--model=haiku` (non-Haiku model IDs from
  `modelUsage` are validated before logging/display; `--bare` is omitted to preserve signed-in auth).
- Because settings such as `permissions.defaultMode: acceptEdits` can nullify a tool allowlist
  (reproduced on CLI v2.1.233, where `Bash` ran with empty `permission_denials`), the denial list
  names every executing, writing, network, agent-spawning, or external tool
  (`TestSummaryDisallowedToolsCoversActingTools`); drift as the CLI adds tools is an accepted weakness.
- Only recognized user/assistant text is extracted (excluding tool calls/results, thinking, and
  attachments): 4 KiB first message, 24 KiB recent messages (≤2 KiB each). Secrets in text are
  unmasked (hence opt-in). Output is bounded to 1 KiB summary and 10×300B remaining-work items;
  failures use fixed messages; runners have a 2-minute process-group timeout and max concurrency 2.
  **Prompt-injection boundary**: Untrusted conversation text can still steer the summary text,
  remaining-work list, or done-candidate label, so the UI renders every field as plain text and
  marking a task done always requires an explicit human click (never automatic).
- The summary store adapter (`internal/adapters/store`) writes metadata + answer (never
  logs/excerpts) to `~/.config/panemux/task-summaries.json` mode `0600` via `fileops.AtomicWrite`,
  renaming unparseable or invalid files aside unread.

### Antigravity CLI summary runner and transcript reader

`agyTranscriptScriptTemplate` in `internal/adapters/drivers/agy/summary.go` runs as `sh -s` with
constant byte counts. Go admits only a UUID-shaped conversation ID before composing it; that ID is
the sole interpolated value and is single-quoted in the fixed path below
`$HOME/.gemini/antigravity-cli/brain`. The framed body is read with the shared whole/head/tail
limits. Go extracts only `USER_INPUT` and `PLANNER_RESPONSE` `content` text; `GENERIC` tool output,
system/error rows, malformed rows, and partial rows at a head/tail cut never enter the excerpt.

`newAgySummarizer` executes literal `agy` (no shell) in an empty `cwd` directory, mode `0700`, below
a private `panemux-agy-summary-<random digits>` root removed after the run. That root is created
through `internal/cachedir` below `<cache>/panemux/agy-summary/` with mode `0700`; an unavailable,
non-absolute, or uncreatable cache directory is the fixed directory-creation error and never falls
back to `$TMPDIR`.
Fixed argv is `--disable-slash-commands --input-format stream-json --output-format stream-json
--json-schema <schema> [--model gemini-4-hydrogen-low]`; no prompt appears in argv. Standard input
carries exactly one stream-json `user` event whose `message.content` is the fixed instruction plus
excerpt, so whitespace, quotes, backslashes, NUL bytes, and non-ASCII text remain JSON string data,
never shell syntax. stderr is bounded at 4 KiB + 1 and read only for the fixed model-fallback
judgment; stdout is bounded at 64 KiB + 1, cancellation kills the process group, and failures expose
fixed messages that never echo agy's output. agy keeps the operator's sign-in and settings. Slash
commands are disabled, but panemux adds no filesystem, network, or tool sandbox; the instruction not
to use tools is not a security guarantee.

The first run asks for `gemini-4-hydrogen-low`. panemux retries once without `--model` only when the
terminal stream-json `result` error (a string or structured JSON values) or stderr matches the
bounded set of documented selection refusals: agy's `invalid model selection` validation, a model
not recognized as a known or custom model, an unknown model key whose model is not found, a model
no longer available, the documented selected-model/location refusal, the publisher-model region or
project-access refusal, or an unsupported thinking/effort level for the model. One acceptance point
rejects authentication, quota, rate-limit, credit, and transport evidence even when it appears
beside model text; an ordinary failure never retries. Output events before that result are ignored
rather than interpreted, exactly one terminal result is required, and every output line must be JSON. The
result must have `status: "SUCCESS"`, a UUID `conversation_id`, and structured output containing
`summary` and `remaining`; the shared output bounds then apply. Because the result omits the model,
Go validates that conversation ID and reads only `model` fields of `PLANNER_RESPONSE` rows in that
conversation's transcript, bounded at 1 MiB. Only a validated model ID is stored, displayed, or
logged as the unexpected model.

### Codex summary runner and rollout reader

`internal/adapters/drivers/codex/summary.go` runs literal `codex` (no shell, empty temp dir,
excerpt + fixed instruction on stdin) with fixed argv `exec --ephemeral --skip-git-repo-check
--color never --output-schema <private file> --output-last-message <private file> -`. It intentionally
preserves the operator's auth, global instructions, MCP, hooks, and managed policies (never approving or
relaxing permissions, without guaranteeing a tool-free runtime). Stdout/stderr are discarded; the
answer file is opened without following final symlinks and nonblocking (`O_NOFOLLOW`/regular file
check under deadline, 64 KiB cap) before applying the same 1 KiB / 10×300B limits.

`buildCodexTranscriptScript` reads `~/.codex/sessions/*/*/*/rollout-*-<UUID>.jsonl` (UUID-only),
pins the collected basename/version, verifies `session_meta.id`, and `buildCodexExcerpt` keeps only
message `input_text`/`output_text` (excluding calls, reasoning, attachments, `event_msg` mirrors,
developer instructions, and leading AGENTS/environment wrappers). Codex never falls back to Claude.

### Devin CLI summary runner and transcript reader

`devinTranscriptScriptTemplate` in `internal/adapters/drivers/devin/summary.go` runs as `sh -s`
with constant byte counts. It validates the session ID in Go against
`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$` before composing the script; that allowlisted ID is the only
text interpolated into SQL. The script first verifies that the visible (`hidden =
0`) session exists, then reads `message_nodes` through `sqlite3 -readonly` with `stdin` `/dev/null`.
When the session's `main_chain_id` is set, a constant recursive CTE starts at that node and follows
both `parent_node_id` within the same compaction segment and an integer
`metadata.summarized_from` into the older pre-compaction segment. The `json_valid` guard keeps
malformed node metadata from failing the query. Nodes reachable through more than one path are
deduplicated, and output orders older segments before newer ones and each segment from root to
head; sibling branches and unreachable subagent chains are outside the selection. A visited-node
path check and a depth bound of `100000` apply on both edge types and terminate corrupt cycles.
Compaction nodes are traversed for lineage, but their `system` messages are outside the emitted
selection. A NULL `main_chain_id` uses the legacy fallback of the session's rows in `node_id`
order. SQL replaces carriage returns and line feeds in each `chat_message` with spaces so one
message cannot break the framed row protocol. `umask 077` precedes `mktemp`, a `trap` removes the
temporary transcript, and only user messages marked `metadata.is_user_input` plus assistant
messages with valid JSON are selected. Go parses only the bounded framed body and extracts
conversation text.

`newDevinSummarizer` in the same driver executes literal `devin` (no shell) in a private
`panemux-devin-summary-` temporary directory. Its `cwd` subdirectory is mode `0700`; the prompt
file is mode `0600` and is written atomically before execution. Fixed argv is `devin -p --respect-workspace-trust=false
--verbosity 0 --prompt-file <file>`: `--respect-workspace-trust=false` keeps print mode from
stopping for workspace trust in the empty directory, and panemux passes no `--permission-mode`,
`--model`, `--sandbox`, or `--config` flag—in particular no dangerous or autonomous
permission-bypass flag. Devin therefore runs with the operator's own settings, and the instruction
not to use tools is not a sandbox guarantee. Standard input is the null device, stderr is
discarded, stdout is bounded at 64 KiB + 1, cancellation kills the process group, and failures
expose fixed messages that never echo Devin's output.

The answer is decoded strictly as one JSON object with exactly `summary` and `remaining` (unknown
fields and trailing data rejected), optionally wrapped in one complete plain or `json`-labeled code
fence. The resulting text is then bounded by the shared summary and remaining-work limits.

## Codex permission hook

Embedded `internal/codexhook/codex_permission_hook.sh` runs under Codex (never panemux), extracts
only hex-and-dash `session_id`/`turn_id`, writes atomically under `umask 077` in
`~/.local/state/panemux/codex-permission/`, cleans files >7 days old there, prints nothing, and
exits `0` (never allow/deny). Go requires UUIDs when reading.

`GET`/`POST /api/tasks/codex-hook` accept only local or `ssh_connections` keys (`checkHost`),
running literal `sh -s` with fixed `codexHookReadScript` / `codexHookWriteScript` (32-hex
`crypto/rand` quoted heredoc tag, fixed `yes`/`no`, embedded hook, and Go-merged `hooks.json` so no
`jq` is required). Quoted heredoc terminators prevent expansion; `registerCodexHook` emits
two-space-indented JSON so every line is indented or contains a bracket or quoted string and can
never match a bare terminator, and already-registered hooks never send the host's own `hooks.json`
back (`writeJSON="no"`). Malformed `hooks.json` is refused, and panemux never alters Codex `/hooks`
trust. `POST /api/tasks/codex-hook/auto-update` persists hosts in `~/.config/panemux/codex-hook.json`
via `fileops.AtomicWrite`, updating at most once per host per process only when `outdated` (never
`missing`).
