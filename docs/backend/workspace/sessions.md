---
type: Specification
title: "Startup, Configuration, Sessions, and Pane Metadata"
description: "Startup sequence, YAML configuration rules, operational assumptions, distribution, SSH connections, and pane Git/PR worktree resolution."
---

# Startup, Configuration, Sessions, and Pane Metadata

Whole-process startup, YAML configuration validation, operational assumptions, distribution, SSH
connection resolution, and live pane Git/PR metadata. Wire contracts live in
[Workspace API](../../api/workspace.md); browser interaction lives in
[Workspace UI](../../ui/workspace.md); security rules live in
[Local process, tmux, and SSH execution](../../security/process-and-ssh.md).

## Startup sequence

1. Parse `--config`, `--open`, and `--port`. The `login-url` subcommand takes the same options,
   prints a one-time login URL from the running server, and exits
   ([signing a browser in](../../security/auth.md#signing-a-browser-in)).
2. Load config: `--config` if given, otherwise `~/.config/panemux/config.yaml`; if absent, use the
   built-in default config with `~/.config/panemux/config.yaml` as the save path.
3. Override configured port when `--port` is set, then read or create the auth token; startup stops
   without one.
4. Create the in-memory session manager.
5. Traverse every configured workspace layout and start each pane session, including panes in
   inactive workspaces.
6. Start the enabled relay for the server lifetime.
7. Schedule enabled global agmsg automatic-update checks across hosts, then start the HTTP server
   and serve the embedded frontend. With `--open`, print a one-time login URL to the terminal and open the browser on the plain
   address.
8. On `SIGINT` or `SIGTERM`, shut down background services, HTTP server, and all sessions.

If a configured session fails to start, panemux logs a warning and continues booting remaining
sessions.

## Configuration rules

The YAML config defines `server` (`host`, `port`, `auth_token`), `ssh_connections` (shared by task
observation, host tools, and relay transport; name-only entries inherit from `~/.ssh/config`),
`workspaces` (active ID, `tab_position`, `vertical_bar_width`, recursive layouts), optional
`display`, `url_open`, `task_dashboard` (`autolinks`, `summary.enabled` defaulting to `false` and
written back only when set), and `relay`. Legacy top-level `layout` is
accepted at load time, normalized to one `default` workspace, and saved in `workspaces` shape on the
next write. `~/` in SSH key paths and pane working directories is expanded at load time.

- **Layout rules**: `direction` is `horizontal` or `vertical`; sibling `size` values sum to `100`
  within a small tolerance; pane IDs are globally unique across workspaces; `ssh`/`ssh_tmux`
  panes reference a defined SSH connection; `tmux`/`ssh_tmux` panes define `tmux_session`; workspace IDs
  are unique; `workspaces.active` (when set) names an existing workspace; `workspaces.tab_position`
  is `top`, `bottom`, `left`, or `right`. No pane ID is reserved for WebSocket routing: terminal
  streams use the collision-free `/ws/terminal/{sessionID}` route, so `events` remains valid even
  though `/ws/events` is the event stream. The legacy `/ws/{sessionID}` alias cannot address that
  one ID, since the exact event route wins there.
- **`display.task_dashboard_shortcut`**: one ASCII letter `A`–`Z` (any case) for
  `Cmd/Ctrl+Shift+<letter>`.
  Omitted defaults to `S` (`GET /api/display` reports upper case) and is never written back on save.
- **`url_open.browser_shim`**: tri-state gating browser-open interception; omitted means enabled and
  is never written back on save.
- **`task_dashboard.autolinks`**: GitHub-style `{key_prefix, url_template, is_alphanumeric}` list
  matching branch names and PR titles ([Metadata and records](../tasks/lifecycle.md#repository-branch-pull-request-issues-and-references)):
  - `key_prefix`: required, no whitespace, no prefix overlap with another entry (`TICKET` and `TICK`
    cannot coexist).
  - `url_template`: absolute `https` URL with a host and `<num>` after the host; query/fragment
    allowed; credentials, whitespace, and control characters forbidden.
  - Host: IP address or dot-separated ASCII letter/digit/`-` labels; punycode (`xn--`) refused;
    numeric final label (`example.123`) must be an IPv4 address; optional port `1–65535` (guaranteeing
    browser `URL` compatibility so no single link breaks task-list validation).
  - `is_alphanumeric` omitted means digits only; omitted `autolinks` block is never written back.

## Operational assumptions and distribution

- Intended for local or otherwise trusted usage. Long-lived WebSockets are expected, so HTTP write
  timeout is disabled. Non-asset routes fall back to `index.html`.
- Chrome is the validated browser for Powerline private-use glyphs (such as oh-my-zsh `agnoster`
  ``, ``), which depend on both browser support and locally installed Powerline-compatible fonts.
- GitHub Releases ship versioned `.tar.gz` archives containing the embedded-frontend CLI and
  `config.example.yaml`. macOS installs via `install.sh` into a user-local bin directory; Windows
  uses the Linux archive under WSL2 ([Installation](../../../README.md#installation)). `install.sh`
  accepts `MST_REPO=OWNER/REPO MST_VERSION=v1.2.3 ./install.sh`. Release automation calls Make
  targets ([CI and releases](../../engineering/ci-and-releases.md)).

## SSH connections

### Defining connections in `ssh_connections`

Connection keys must be non-empty and contain only Unicode letters, combining marks, numbers, or
`._-+`, preserving exact spelling without normalization (rejecting whitespace, `@`, control
characters, and other punctuation—matching host ID addresses like `worker@ssh:開発+1`). Config load
validates every key even with relay disabled and fails startup with an error quoting the key
and allowed characters; API create/edit share the exact validator (the Hosts dialog delegates
character validation to the server). This rule applies to `ssh_connections` keys, not unrelated
OpenSSH `Host` aliases.

An entry can be name-only (inheriting all settings from the matching `~/.ssh/config` `Host` block);
every field is optional and overrides the `Host` block field by field:

| Field | Overrides | Description |
|---|---|---|
| `host` | `HostName` | Hostname or IP address |
| `user` | `User` | Remote username |
| `port` | `Port` | SSH port (`22` when neither sets one) |
| `key_file` | `IdentityFile` | Absolute path or `~/…` (expanded at load; still-relative paths refused at read, see [SSH private key paths](../../security/process-and-ssh.md#ssh-private-key-paths-and-an-unresolvable-home-directory)) |
| `password` | — | Password for password-based authentication |
| `known_hosts_file` | — | Host-key verification file (default `~/.ssh/known_hosts`; absolute or `~/…`, refused if still relative at read) |

`ProxyJump` and `ProxyCommand` have no `ssh_connections` fields: an entry leaving `host` unset takes
both from its `Host` block; setting `host` replaces that host and takes neither (skipping
`ProxyJump` resolution entirely; see [SSH `ProxyCommand`](../../security/process-and-ssh.md#ssh-proxycommand)).
An entry with neither `host` nor a matching `Host` block fails on connect with
`ssh connection "<name>" has no host`. An unreadable `~/.ssh/config` (including when home directory
cannot be resolved, since relative lookup is forbidden) counts as having no `Host` block, so entries
with explicit `host` still connect while name-only entries include the read error. Saving writes
name-only entries as `name: {}` and omits unset fields.

`ssh_connections` is also the host list for [task collection](../tasks/collection.md#hosts-and-connections)
and relay; hosts present only in `~/.ssh/config` work in panes but are not collected until
added under `ssh_connections`. Entries are editable via the Hosts dialog
([`/api/config/ssh-connections`](../../api/workspace.md#apiconfigssh-connections)): saved passwords
are never returned, empty password keeps the existing one, entries cannot be renamed, and deletion
is refused while any pane or another dashboard host (including via `ProxyJump`) depends on it without
a `~/.ssh/config` fallback.

### Using `~/.ssh/config` hosts

Panes may reference non-wildcard `Host` aliases from `~/.ssh/config` directly (`Host *` and
`Host *.example.com` are skipped), reading `HostName` (defaults to alias), `User`, `Port` (default
`22`), `IdentityFile` (`~/` expanded at session creation), `ProxyJump` (single alias only—no
`user@host`, comma list, or `none`; cycles refused as `proxy jump cycle: a -> b -> a`), and
`ProxyCommand`. Matching `ssh_connections` fields override `Host` block fields one by one. These
settings are resolved when a connection is dialed; editing the file externally does not retarget an
established shared command connection, while explicit host edits, forget/reconnect, connection loss,
and restart lead to a fresh resolution.

### Authentication and SSH pane fields

Authentication order: (1) configured `key_file` or `Host` `IdentityFile`, (2) configured `password`,
(3) default keys `~/.ssh/id_ed25519`, `~/.ssh/id_rsa`, `~/.ssh/id_ecdsa`. Host-key verification uses
`known_hosts_file` or `~/.ssh/known_hosts` and refuses connections if the file does not exist.

| Field | Types | Required | Description |
|---|---|---|---|
| `connection` | `ssh`, `ssh_tmux` | yes | Name from `ssh_connections` or `~/.ssh/config` |
| `cwd` | `ssh`, `ssh_tmux` | no | Remote working directory (`cd {cwd} && exec $SHELL`), validated by `validRemotePath` ([Remote path arguments](../../security/process-and-ssh.md#remote-path-arguments-ssh-working-directory)) |
| `tmux_session` | `ssh_tmux` | yes | Remote tmux session matching `^[a-zA-Z0-9_.-]+$` |

Frontend Pane Settings exposes a directory-only browser (dot-directories hidden unless toggled) for
local/local-tmux and remote SSH filesystems. For local `tmux` panes, `cwd` passes via `-c` and, like
`ssh_tmux`, applies only when creating a new tmux session. New `ssh_tmux` sessions on tmux 3.3+
receive browser-open shim settings ([New remote tmux sessions](preview-and-urls.md#new-remote-tmux-sessions)).
Frontend persistence rules live in
[Resize, persistence, and layout operations](../../ui/overview.md#resize-persistence-and-layout-operations).

## Pane Git and PR metadata

### Worktree resolution

- Pane headers display live Git/PR context resolved from the pane's active working context (subject
  to the 30-second server cache): normal panes use the pane CWD; local `tmux` and `ssh_tmux` panes
  use only the active tmux pane.
- When an interactive `claude`, `codex`, `devin`, or `agy` process (matched by Task rules among
  `workdir`-declared agents; see [Detection rules](../agent-registry.md#detection-rules)) works in
  a sibling Git worktree of the same repository, panemux prefers that worktree over the pane base
  directory. Non-interactive runs excluded by those Task rules never override metadata (for
  example `claude -p`, `codex exec`, `devin -p`, `agy -p`, or Devin's non-interactive subcommands).
- Resolution runs per session through `internal/adapters/paneagents`: the composed interactive-agent
  matcher chooses the pane's agent process, the matching registration's `ports.WorkdirResolver`
  runs `Locate` then `Workdirs` (including subagents where the agent records them), and
  `internal/session` supplies only the vendor-neutral host-reading implementation and neutral
  process snapshot. The pane-agent adapter falls back to the newest differing descendant process
  CWD only when the session resolver yields nothing.
- **Codex log order**: newest `exec_command` `response_item.payload.arguments.workdir`, then
  `turn_context.cwd`, then `session_meta.cwd` (compare all three before changing order in future
  Codex releases).
- **Devin session resolution**: finds the `<session ID>.lock` under
  `~/.local/share/devin/cli/session_locks` whose contents name a numeric PID that is the
  interactive process or one of its descendants (`devin acp` included). Only a lock filename
  matching Devin's session-ID shape is used; the session's visible row in `sessions.db` then
  supplies the working directory through
  `sqlite3 -readonly` (locally without a shell; over SSH through the fixed remote script). A missing
  database, missing `sqlite3`, or missing row yields no session-derived worktree. Devin has no
  separate subagent transcript expansion.
- **Antigravity CLI session resolution**: the host anchors open-file evidence to the canonical
  `~/.gemini/antigravity-cli` directory after symlink resolution and lsof printable-escape decoding,
  and returns it relative to that root through an unambiguous framed protocol synchronized after
  shell-startup output by a per-probe random marker; control-bearing
  paths are discarded. Only a direct UUID-named
  presence lock (`presence/<conversation ID>.lock`) or per-conversation database
  (`conversations/<conversation ID>.db`) is accepted; the desktop application's sibling directory,
  nested lookalikes, invalid IDs, and SQLite sidecar files are not. If the open files name more
  than one distinct conversation, resolution fails closed rather than using fd order. A repeated
  lock and database for the same UUID are one conversation. `conversation_summaries.db` is then
  queried once with `sqlite3 -readonly` through the workdir host's scalar port: a fixed recursive
  query combines the conversation's `workspace_uris` with its descendants' (bounded at depth 16),
  each prefixed by its recursive depth because SQL aggregate input order is unspecified, into one
  line because the scalar port returns the first line only. SQL removes tab and CR/LF whitespace
  before rows are joined, and Go parses the JSON. `file:` URIs are decoded, the conversation's own
  workspaces precede subagent workspaces, duplicates collapse, and non-file or unsafe paths are
  ignored.
- **Claude session & transcript resolution**: reads `~/.claude/sessions/<pid>.json` through the driver-owned exact-case parser inside Claude's
  workdir resolver ([Unreadable state files](../tasks/collection.md#unreadable-state-files)); the
  first matching `pid` decides (wrong-typed `cwd`/`sessionId` is skipped; invalid `sessionId` or
  missing `cwd` falls back). Project directory keys replace path separators and dots with `-`
  (`/workspace/user/my.project` → `-workspace-user-my-project`, pinned by
  `TestClaudeProjectDirName_ObservedEncoding`).
  - **Fallback probe**: if a local transcript is missing at the derived path, panemux lists
    `~/.claude/projects` once and checks one level deep in name order, logging a miss once per
    session (silent if no transcript exists). Remote panes run
    `ls -1 ~/.claude/projects/*/<sessionId>.jsonl 2>/dev/null | head -n 1` only when the derived
    directory yields nothing, caching answers (including empty, never transport failures) for `30 s`
    per host and session, validating the returned path with `validRemotePath` and session-ID match,
    and resolving the project directory so `<sessionId>/subagents/*.jsonl` subagent transcripts are
    read too (returning the already-derived directory is not treated or logged as an encoding
    change).
  - **Claude signal precedence**: latest `Bash` `cd ... &&` target → latest top-level entry `cwd`
    (`user`/`assistant`/`attachment`/`system`) → latest non-auxiliary tool file path
    (`Read`/`Edit`/`Write`/etc.) or file-history snapshot path. Every subagent transcript under
    `<sessionId>/subagents/*.jsonl` is evaluated with the same rule and no recency cutoff; no Claude
    `hooks` or `statusLine` setup is required.
- **Sticky preference & divergence**: if lookup fails or returns nothing (including after agent
  exit), previously preferred distinct sibling worktrees (remembered by their roots, so a removed
  subdirectory does not drop them) that remain valid for the pane's current repo stay preferred;
  otherwise panemux falls back to the pane's directory. A successful lookup
  replaces the remembered set (if none is a distinct sibling worktree, it clears immediately without
  reusing old entries). Multiple distinct sibling worktrees are deduplicated by repo root and each
  gets an independent GitHub PR lookup ([Pane header](../../ui/workspace.md#multiple-worktrees));
  VS Code open uses the first, opening that worktree's root rather than the subdirectory the agent
  last worked in; with no diverging worktree it opens the root of the pane's own working tree, and
  the pane's directory only when it is not inside a Git repository. The root is the path Git reports,
  with symlinks resolved.
- SCP-style SSH origins (`git@alias:owner/repo.git`) consult `~/.ssh/config` `Host` aliases for both
  browser link hostname and GitHub PR repo host before falling back to the raw host token.

### Polling and caching

- Local/`tmux` panes inspect locally; `ssh`/`ssh_tmux` panes run equivalent remote Git inspection
  (requiring remote **Git 2.31+** for `git rev-parse --path-format=absolute --git-common-dir`; older
  Git degrades to no Git info).
- One overview request to `/api/sessions`, made when shown and whenever the event stream touches
  `sessions` or reports a task change, selects Git metadata for visible pane headers with repeated
  `git_info` parameters. Pane hooks subscribe to the shared cache rather
  than owning timers or initial HTTP requests. Hidden tabs, background workspace layers, and
  panes behind maximize do not request metadata; restoration triggers one overview refresh.
- While at least one pane header is shown and the tab is visible, the overview is also read every
  `10 s`. A plain shell pane gets no touch when its branch changes, and a read made while
  `git checkout` was still running caches the old branch for `30 s`; the timed read lets the
  server's stale-while-revalidate refresh run, and its change touches `sessions`. Most timed reads
  are answered from the server cache.
- A completed manual refresh takes precedence over any older overview response.
- The server caches each session's `git-info` response for `30 s` with stale-while-revalidate and
  singleflight coalescing (cleared on session delete or recreate; expired entries return stale
  immediately while refreshing once in the background, and transient SSH/timeout errors are not
  cached). Auxiliary SSH exec commands (`GetCWD`, workdir inspection, Git inspection, shell/directory lookup) enforce a `5 s` timeout including session open. Explicit
  refresh triggers (pane click/focus, tab restore, VS Code open) skip frontend requests only when an
  answer is `< 10 s` old.
- Workspace summaries use the same overview and cached Git metadata without mounting hidden
  terminals. A cold Git cache is filled asynchronously; the client retries a selected session
  missing its initial Git result once after `500 ms`, then keeps the normal overview cadence.
- Unchanged Codex/Claude logs reuse the last parsed worktree result by file fingerprint (checking
  remote file metadata first before transferring full `jsonl`).

## Terminal delivery and resynchronization

`tmux` and `ssh_tmux` require **tmux 3.2+**; versions below 3.2 are unsupported. tmux is the
source of terminal state. Recovery attaches a new client to the same exact session, preserves
running jobs and the browser WebSocket, and reuses the existing SSH transport. The new client's
initial synchronized drawing restores screen, cursor, alternate screen, mouse and bracketed-paste
modes. Attach handover applies the latest dimensions, including resizes received while the new
client was preparing its drawing. Resize and attach closure are serialized. Replay finishes before
the old attach closes. Replay network writes do not hold the shared session lock, so a slow viewer
cannot block other viewers' subscription changes. The old generation stops publishing before
replay delivery; the new pump starts after that delivery attempt, including a failed send.
A missing synchronized-update boundary fails within 5 seconds and enters the existing WebSocket retry, automatic recovery and manual
**Reconnect Session** path. No version fallback or second VT emulator is maintained.

Plain `local` / `ssh` sessions replay only the latest 256 KiB of output, with incomplete leading
UTF-8 and escape sequences removed. This cannot restore full screen or mode state.

Output publication is bounded and independent of input. Hidden views pause delivery without
closing their socket or job; returning views resynchronize. Overflow invalidates the queued stream
and requires replay. Multiple viewers share a generation's snapshot. Replay keeps browser input
suppressed through the last terminal-write callback, and disconnected input is never retransmitted.

Terminal traffic diagnostics measure this transport without reading terminal content. Browser input
frames record `terminal_input` around the session write. Terminal output records `terminal_output`
once where the session manager pump reads bytes from the PTY or SSH transport, whether or not a
browser viewer is attached; WebSocket fan-out is local delivery and is not host traffic. Text
control frames such as replay boundaries are not terminal output. The host key is the pane session's
SSH connection, or `local` for the panemux host. Only byte totals, write/frame counts, and measurable
write durations enter diagnostics; the output read seam contributes no blocked-write sample.
