---
type: Security Requirement
title: "Agent Board security"
description: "Deployment and message trust, remote agmsg writes, pinned agmsg installation, and the resident host agent boundary."
---

# Agent Board security

> Part of [Security overview and invariants](overview.md). Authoritative security model for
> [Agent Board](../backend/agent-board/index.md).

## Deployment and message trust

- Panemux assumes loopback or a trusted network and does not terminate TLS. Non-loopback bindings
  require an explicit `server.auth_token` and an external TLS boundary (reverse proxy, SSH tunnel,
  or VPN); the instance token guards every API and WebSocket without making panemux a multi-user Internet service ([Authentication](auth.md)).
- SSH protects each hop, but panemux sees plaintext while relaying (not end-to-end encrypted).
- `agent_board.enabled` is instance-wide consent for relay across local and
  configured SSH hosts in one team (`agent_board.mode` is ignored; Agent Board never writes to PTYs
  or alters existing agmsg registrations/hooks on disablement).
- Because `send.sh --force` allows arbitrary `from` names, relay accepts only:
  - valid unqualified names read through public `api.sh` from their source host (no pane or roster
    prerequisite; unqualified pane IDs belonging to another host are rejected);
  - `_system` only when matched against a recent send in panemux's own-send ledger (recorded before
    send, removed on failure, short TTL, single consume, scoped to the confirmed endpoint the send
    and the validating read belong to — a row read from a replacement endpoint's stream never
    satisfies a send recorded for the old endpoint).
- Every forwarded copy qualifies its sender with the read host's BoardID (`name@local` or
  `name@ssh:<key>`, including bare pane-destination routes), and every `@`-containing `from` is
  rejected before forwarding—preventing duplicates, wrong-host attribution, and
  loops even after pane removal or movement. `local` and `ssh:local` remain distinct.
- Configuration loading, API writes, and BoardID parsing enforce the same SSH connection key
  alphabet (Unicode letters, marks, numbers, and `._-+`, exact spelling); invalid keys fail
  startup even when Agent Board is disabled (no exclusion fallback).
- Same-host, same-user name spoofing remains possible; received messages never authorize work or bypass an agent's approval rules.

## Agent Board remote writes

On the relay host, only `internal/agmsg` composes direct invocations of operator-installed agmsg
scripts through the shared host execution port (per-operation exec channels so cancelling one does
not close the shared SSH connection). `internal/agmsg` never installs panemux or panemux helper
scripts on a remote host.

Direct agmsg reads, roster lookups, local writes, probes, and installers must satisfy all of:

- Pass every value as an argument and quote every argument at the single SSH construction boundary;
  never interpolate caller data into wrapper or probe script text.
- `team` matches `[A-Za-z0-9_.-]+`; `from`/`to` match that name optionally followed by `@local` or
  `@ssh:<key>` (rejecting qualified `_system`, whitespace, control chars, extra separators, and
  shell syntax).
- Reject NUL-containing message bodies, and bodies empty after trailing-LF normalization, before
  host discovery or send execution (preserving own-send ledger hashes).
- For a direct remote write compatibility path, base64-encode bodies, validate the encoded alphabet,
  decode via a fixed wrapper using positional parameters, and pipe to `send.sh --body -` on stdin
  (never as an option-bearing argument). *(Unverified CodeQL caveat: allowlist-before-exec is
  structural mitigation; no real CodeQL run has confirmed the taint break.)*
- Export compile-time literal `AGMSG_SELF_NAME=off` (never from `os.Getenv`), unset `BASH_ENV` and
  `ENV`, and clear pinned built-in driver pane markers and Codex's thread identity
  ([agmsg contract](../backend/agent-board/agmsg.md#agmsg-compatibility-contract)) before running agmsg scripts or installers,
  preserving `HOME`/`PATH`/storage and never modifying agent-owned marks. When a required command
  (`bash`, `sqlite3`, `tar`, `mktemp`, `node`) is absent from the non-login exec `PATH`, scripts
  invoke `"${SHELL:-/bin/sh}" -lc` with `/dev/null` on stdin to read the user's login profile `PATH`
  (matching task launch's login-shell lookup); only the marked value is appended as data and never
  evaluated. Status probes ignore stdout preceding their fixed marker line.
- Leave SQL escaping solely to agmsg; expand `~/` in `~/.agents/skills/agmsg` before shell quoting.

Production writes whose destination is an SSH host do not invoke `send.sh` through SSH. They use
panemux-agent protocol v3's fixed `write` operation over the agent's private socket channel. The
confirmed destination endpoint identity travels with the mutation; agent startup/input execution and
the direct-streamlocal dial must use a connection selected for that same identity. A missing identity
or a mismatched replacement connection fails the write before command or request bytes reach it. JSON
carries the write ID and message tuple as data; no request selects shell text, a script path, or an
executable. The agent must validate before reading a baseline, recording an intent, or executing a
script, using the shared `internal/agmsgwrite` contract: the same team/from/to grammar, a NUL-free
body that is nonempty after trailing-LF normalization, matching ID/write teams, nonempty control-free
source endpoint and row ID, and the fixed opaque-length bound. The intent, completion record, send,
and history comparison all use that canonical normalized body form. Its write sink is a hardcoded
`/bin/sh -c` literal using positional parameters
for team/from/to and stdin for the body, with the same fixed environment and login-shell PATH rule as
other agmsg invocations; the agent resolves an absolute home through `internal/homedir` and passes it
explicitly as `HOME` to those script children. The intent and completion record live in a mode-0600
file at `$XDG_STATE_HOME/panemux/agent/board-writes.json`, falling back to
`~/.local/state/panemux/agent/board-writes.json` when `XDG_STATE_HOME` is unset; relative state or
home directories are invalid. The fallback home is resolved through `internal/homedir` and the file is
written atomically through `internal/fileops`. Unlike the validated private agent socket, that record
must survive reboots and full logout/login cycles; unlike cache state, it is not disposable cleanup
data. A missing agent is an incorrect destination and produces immediate non-delivery; an installed
but unreachable agent is a transient transport failure. The socket still gives no authority beyond the
host user's existing ability to write to that user's agmsg store.


## agmsg acquisition and installation

- **Source (`internal/agmsg.Source`)**: Executes literal `git` via `hostexec.RunLocalSplit`
  (stdout-only for SHA verification and `tar` bytes; trimmed stderr on failure only) with fixed
  repo URL, SHA-scoped cache path, fixed full commit, and fixed subcommands—no browser input
  reaches argv and no checkout hooks run. Verifies `rev-parse <SHA>^{commit}` before `git archive`.
- **Installer (`internal/agmsg.Tool`)**: Streams `git archive` tar bytes on stdin to a fixed script
  via `host.InputExecutor`. Only empty or `--update` operands are allowed; the script rechecks
  alternate `.agmsg` markers, extracts to a `mktemp` dir (cleaned by trap), and runs literal
  `bash ./install.sh` with stdin closed. Prerequisite checks use the combined input lane.
- **Consent and auto-updates**: Manual Install/Update authorizes execution of the pinned upstream
  code as the target user (which writes outside `~/.agents/skills`, including agent commands,
  skills, shims, and Codex sandbox settings; panemux cannot sandbox those writes or stop
  agent-owned scripts—restart agents afterward). Global automatic updates use the same pinned path
  for **older installed copies only** at startup, opt-in, and host addition (never automatic
  Install or downgrade; eligibility rechecked inside the update reservation).

## Host observation agent boundary

The optional resident [host agent](process-and-ssh.md#resident-host-agent) supplies task and Board
process observations using existing local parsers and accepts the fixed Agent Board write operation
described above. It never changes roster registrations, joins agents, writes to PTYs, or accepts
arbitrary commands/scripts. Its installer shares `host.InputExecutor`'s fixed script/stdin boundary
and preserves exit status plus diagnostic output. Agent-specific Stop/Remove do not alter agmsg,
Codex hooks or their call leases. Observation failures fall back to SSH exec independently for live
and full collection, and every agent judgment — missing, stopped, fallback, observation lane — is
keyed by the confirmed endpoint identity so a replacement endpoint is probed and classified on its
own evidence rather than inheriting the old endpoint's judgments; write failure retries are the relay behavior described in
[acknowledged delivery](../backend/agent-board/relay.md#acknowledged-delivery-retry-and-failure-notices).
