---
type: Security Requirement
title: "Local process, tmux, and SSH execution"
description: "Shell path allowlists, tmux targets, SSH paths and credentials, ProxyCommand, host execution lanes, workspace editor launch, and operator browser launch."
---

# Local process, tmux, and SSH execution

> Part of [Security overview and invariants](overview.md).

## Shell paths (`local` and `ssh` sessions)

`validateShell` (`internal/session/local.go`) enforces three layers:

1. Reject relative paths outright.
2. Regex character allowlist: `^(/[a-zA-Z0-9._\-/]+)$` (rejects spaces, semicolons, quotes, and
   other shell metacharacters).
3. `/etc/shells` allowlist: iterate the trusted system map and return the map key (`s`), never the
   caller-supplied string or regex submatch, so CodeQL's `go/command-injection` recognizes the
   taint break via file-I/O provenance.

The default shell must stay the literal `"/bin/sh"`, never `os.Getenv("SHELL")`.

## Tmux sessions

`validTmuxSessionName` (`internal/session/tmux_ssh.go`) requires `^[a-zA-Z0-9_.-]+$` at
construction time. Local tmux calls use discrete `exec.Command` args; remote commands single-quote
the validated name (or pass a single-line POSIX script to `/bin/sh` when browser interception is
enabled; see [New `ssh_tmux` sessions](preview-and-urls.md#new-ssh_tmux-sessions)).

### Terminal resynchronization

Resynchronization requires tmux 3.2+ (older versions are unsupported), and replaces only the
attach client. Revalidate the stored session name with `validateTmuxAttachName`; use discrete
local argv and a quoted remote `=<name>` exact target with `attach-session`, never `new-session`.
The replacement SSH channel uses the existing authenticated client and does not dial a new
transport or close that transport when retiring an attach. Client-local `-T sync` enables tmux's
synchronized-update capability without changing the host's tmux configuration. Accept only the
new client's initial start/end pair (DCS on 3.2/3.3, CSI on newer versions), never an old client's
unrelated completion. Bound initial drawing to 4 MiB and 5 seconds; failure closes the candidate
attach and the WebSocket, preserving the running tmux job for the existing recovery policy.

### Task dashboard temporary attach (`POST /api/tasks/attach`)

Only `NewTmuxLocalAttach` and `NewTmuxSSHAttach` reach tmux for task attaches
([API](../api/tasks.md#post-apitasksattach)):

- The request supplies only a task ID; `app.Service.FindTask` resolves host and tmux name from a
  fresh collection.
- `validateTmuxAttachName` rejects empty names and anything outside `^[a-zA-Z0-9_.-]+$` (excluding
  quotes, whitespace, metacharacters, `:`, and `=`) before exec or SSH dial.
- Both `has-session` and `attach-session` target `=<name>` (discrete args locally; single-quoted
  `'=<name>'` over SSH). The `=` prefix forces exact match instead of prefix match, and
  `attach-session` never creates a missing session (unlike panes' `new-session -A`).

### Dashboard host terminals (`POST /api/hosts/session-name`, `POST /api/hosts/terminal`)

- `connection` must be an existing `ssh_connections` key (empty/unknown refused); target, user, and
  key come solely from that entry.
- `hostTmuxSessionName` (`internal/api/host_terminal.go`) replaces characters outside
  `[a-zA-Z0-9_.-]` with `-`, appends `-<8 crypto/rand hex digits>`, and validates with
  `session.IsValidTmuxSessionName`. Any returned `tmux_session` for `ssh_tmux` is revalidated;
  `ssh` rejects one. Sessions build via `session.CreateFromConfig`.
- Both routes enforce the shared browser guard and strict bounded JSON decoding.
- At most 4 active host terminals per connection (`maxHostTerminalsPerConnection`); excess returns
  `429` before dialing SSH. Host terminals use `host-terminal:<session id>` in the shared registry
  and are skipped by `POST /api/tasks/attach`.

## VS Code workspace launch

`POST /api/sessions/{id}/open-vscode` never invokes a shell. `internal/adapters/localtools` owns
`code` discovery and launch: the executable is the fixed `code` program name, the fixed macOS
VS Code application CLI path, or a trusted internal composition/test override; request input never
selects it. Local and tmux working directories pass `ports.SanitizeGitExecDir` and an accessibility
check before becoming the single positional argument. SSH and tmux-over-SSH sessions validate the
configured connection name with `sshconfig.IsValidHostName` and pass `--remote`, `ssh-remote+<connection>`,
and the working directory as discrete argv items. The process starts detached, so request handling
does not inherit editor stdout/stderr or wait for editor lifetime.

## SSH execution

### Relay endpoint identity

Agent Board may use an SSH endpoint identity only after the ordinary `known_hosts` host-key
callback has accepted the final target's key. The observer must not replace, weaken, or bypass that
verification. ProxyJump hop keys authenticate their own connections but never identify the final
endpoint; cursor-owning relay execution is bound to the endpoint identity of the connection it
confirmed, so a replacement pooled connection is rejected rather than reused under the old cursor.
The same binding applies to agent-assisted board writes: the confirmed identity travels with the
mutation, agent startup/input execution uses the endpoint-bound host-input lane, and the
direct-streamlocal channel is dialed on a connection selected for that identity. A mismatched
replacement is rejected before shell command bytes or a streamlocal channel can be used for the write;
an unconfirmed endpoint remains retryable rather than falling back to unbound execution.
The same identity keys every operational judgment the relay host caches about an agent endpoint:
the missing-binary classification, the explicit stopped state, SSH exec fallback reasons, and
observation lanes are all per endpoint, so a replacement endpoint is always probed before it can
inherit any classification. A production remote input executor that cannot expose the handshake
endpoint identity fails closed rather than keying those judgments by alias alone. The failed-dial
cooldown is the deliberate exception: it stays keyed by host alias because a host whose connection
never established has no confirmed endpoint yet, at the cost of a replacement endpoint waiting out
at most the remainder of that backoff.

### Remote path arguments (SSH working directory)

User-supplied SSH `cwd` values reaching `cd <cwd> && exec $SHELL` must pass `validRemotePath`
(`internal/session/ssh.go`) and then `shellQuotePath`:

```text
^(/[^;|&$`'"<>()\[\]{}!\\\x00-\x1f\x7f]*)+$
```

Host-reported paths cross the same guard: the home-subdirectory transcript probe used for
[pane metadata](../backend/workspace/sessions.md#pane-git-and-pr-metadata) starts from a fixed
home-relative root, validates the driver-supplied session ID before it becomes the probed filename,
single-quotes that filename (only `*` is unquoted under the fixed root), and checks the host-returned
transcript path with `validRemotePath` plus a `<sessionId>.jsonl` match before passing it to
`stat`/`cat`/`ls`.

Devin pane metadata lookup ([behavior](../backend/workspace/sessions.md#worktree-resolution)) uses
the driver-owned fixed remote lookup script: the only interpolation is the numeric root PID. The fixed remote
script validates each lock filename's session-ID charset and 128-character bound before putting it in SQLite, reads
`sessions.db` only through `sqlite3 -readonly` with `stdin` `/dev/null`, omits a working directory
the line protocol cannot represent (one containing CR or LF), and answers exactly one
`<session ID><TAB><working directory>` line. Go then requires the full Devin session-ID shape and a
`validRemotePath` absolute working directory before either value influences pane metadata; extra or
malformed output is an error, never a command. Local lookup runs `sqlite3` with discrete argv and
no shell.

Antigravity CLI pane metadata lookup uses no vendor-specific composite script: the fixed
NUL-framed open-file probe synchronizes after shell-startup stdout with a per-probe random marker,
anchors evidence to the canonical remote home before the driver accepts one unambiguous
conversation, and the vendor-neutral scalar runner executes the driver's fixed
recursive SQL without hiding sqlite's exit status behind a pipe. Its conversation ID must be a
UUID before entering that SQL; its workspace paths must pass the same `validRemotePath`
absolute-path guard after URI decoding. The exact row and URI rules are in
[Task dashboard security](tasks.md#pane-working-directory-resolution).

### SSH private key paths and an unresolvable home directory

Never join paths against a failed home lookup (resolve via `internal/homedir`). When home cannot
be resolved, `buildAuthMethods` skips default keys (`no auth methods`), and `requireAbsolutePath`
refuses any non-absolute `KeyFile` or `known_hosts_file` (including unexpanded `~/` or
cwd-relative paths) before reading so project-local keys or `known_hosts` can never be used.

### SSH `ProxyCommand`

`dialViaProxyCommand` runs `exec.Command("/bin/sh", "-c", cmd)` after `%h`/`%p` substitution, so
inputs must come strictly from the operator's SSH config:

- `ssh_connections` has no `ProxyCommand` field and no API writes one. `POST /api/ssh-config/hosts`
  and `AppendHost` reject control characters in name, hostname, user, and identity file (`422`) via
  `sshconfig.CheckHostValues` so line breaks cannot inject directives.
- An `ssh_connections` entry specifying its own `host` inherits neither `ProxyCommand` nor
  `ProxyJump` from `~/.ssh/config`.
- `lookupSSHConfigHost` reads only an absolute SSH config path (refusing relative `.ssh/config`
  when home lookup failed). `ProxyJump` tracks visited names to reject cycles.

### Pane identity and remote shell setup

`PANEMUX_PANE_ID` is exported only when matching `^[A-Za-z0-9_.-]{1,128}$` (`validPaneEnvID`),
via `exec.Cmd.Env` locally or `remotePaneIDSetup` + `shellQuotePath` remotely. Any remote pane
command carrying setup runs as `exec /bin/sh -c '<quoted one-line script>'` (`sshShellCommand`)
containing no newlines and no `!` (preventing csh/tcsh history expansion and fish syntax conflicts;
browser shim bodies use `printfOctalFormat`).

## Host execution with separate standard input

`host.InputExecutor` (`hostexec.Pool.RunInput`) is an internal port (no HTTP route supplies script
text) passing trusted script text, positional operands, and arbitrary stdin separately:

- Locally: literal `sh -c <script> <fixed $0> <operands...>` with `homedir` `HOME` and
  process-group cancellation.
- Remotely: a fixed one-line bootstrap with single-quoted octal operands (no raw newline, quote, or
  `!`), decoded by POSIX `sh`'s builtin `printf` and executed with operands as positional arguments
  while leaving stdin free for data streams (such as `tar`). Never interpolate variable values into
  script text.
- `RunInput` combines stderr (`exec 2>&1`) and preserves output/errors on failure;
  `hostexec.RunLocalSplit` separates stdout and stderr so warnings never corrupt structured or
  archive stdout.
- Tool management (`internal/hosttools`) drains admitted calls before running prerequisites or
  installation, rejects new calls while paused, and resumes on error/cancel. Consumers must hold
  their admission lease for the entire operation.

## Launching the operator's browser (`--open`)

`openChrome` (`cmd/panemux/main.go`) opens panemux's local base URL (`localBaseURL`) with no login
code or other secret in it, since a command line is visible to every local user, solely through
`browserOpenArgv(goos, url)`,
which returns compile-time literals `open`, `google-chrome`, or `cmd` (or fails on unsupported OS)
with discrete argv elements and no shell. Its inline `//nolint:gosec` must cite this literal-only
provenance.

## Resident host agent

The optional resident daemon is user-owned and exposes only observation, ping, graceful stop, and
Agent Board's fixed `write` operation on a private Unix socket. The write operation carries a
validated write ID and message tuple as JSON data; it does not accept scripts, arbitrary exec
requests, TCP listeners or terminal input. Validation completes before baseline/history reads, intent
persistence, or agmsg script execution, so a NUL body never reaches those scripts. Its durable
write-intent/completion file is a mode-0600 regular file at
`$XDG_STATE_HOME/panemux/agent/board-writes.json`, or at the corresponding
`~/.local/state/panemux/agent/` path when `XDG_STATE_HOME` is unset; relative state or home
directories fail closed. It is deliberately outside runtime socket state and outside cache state,
because the record must survive reboots, full logout/login cycles, and cache cleanup. The SSH
client uses only `CommandConn` direct-streamlocal channels;
disabled streamlocal forwarding, channel/RPC timeout or incompatible protocol uses the hardened
exec collector. Application ping and write replies have their own deadlines; SSH transport activity
is not RPC liveness.

Resolve the socket from absolute `$XDG_RUNTIME_DIR/panemux`, otherwise the private `panemux/agent`
subdirectory under `internal/cachedir`; fail on missing or relative roots. Never invent a relative
path or a `/tmp` alternative. Reject symlinks in the socket directory ancestry and require its base
to be owned by the current UID and not writable by other users. The agent directory is mode 0700 and
the socket mode 0600, both checked with `Lstat` and UID validation. Socket path-length or bind
errors fail closed. A private, non-symlink regular lock file and exclusive OS lock serialize
daemons; only its owner may retire a validated stale socket. Logs are also private regular files
opened without following links. No PID file selects a process to kill. The detached child executes
the current executable's trusted `os.Executable` path with a fixed argument; it is not selected from
remote or browser input.

Installation resolves absolute HOME through the existing host input boundary (locally
`internal/homedir`, remotely the authenticated host's HOME). It rejects symlink install directories
and mismatched owners, writes within a mode-0700 user directory, and transfers verified binary bytes
via `host.InputExecutor` stdin. Fixed scripts and octal positional argument encoding preserve the
SSH login-shell boundary and combined failure diagnostics. Release archive extraction selects only
one regular `panemux-agent` entry after SHA256 validation; paths from the archive never become
filesystem destinations. Development cross-builds use fixed Go argv and allowlisted OS/architecture
operands. Stop addresses only the daemon's validated socket. Recovery update/removal may continue
after a graceful-stop failure, retaining its diagnostic warning and leaving the old daemon to idle
exit or protocol fallback. Failed transfers are made non-executable and moved to unused `.old`
paths. Enable changes process-local observation state without acquiring code. These operations
retain agent data and unrelated tools. Same-user processes and root remain within the host trust
boundary.