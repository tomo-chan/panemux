---
type: Security Requirement
title: "Agent Board security"
description: "Deployment and message trust, remote agmsg writes, pinned agmsg installation, and the host observation agent boundary."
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
    send, removed on failure, short TTL, single consume).
- Every forwarded copy qualifies its sender with the read host's BoardID (`name@local` or
  `name@ssh:<key>`, including bare pane-destination routes), and every `@`-containing `from` is
  rejected before forwarding—preventing duplicates, wrong-host attribution, and
  loops even after pane removal or movement. `local` and `ssh:local` remain distinct.
- Configuration loading, API writes, and BoardID parsing enforce the same SSH connection key
  alphabet (Unicode letters, marks, numbers, and `._-+`, exact spelling); invalid keys fail
  startup even when Agent Board is disabled (no exclusion fallback).
- Same-host, same-user name spoofing remains possible; received messages never authorize work or bypass an agent's approval rules.

## Agent Board remote writes

Writes and reads take different paths:

- **Writes** never use the SSH exec channel. A cross-host write is delivered to the destination
  host's agent through the hostagent write RPC, and the agent's in-process deduplicating sink
  (`internal/relay`) executes the local agmsg `send.sh` itself. Writes to the panemux host go
  through the server's own in-process sink with a separate write log. A host whose agent is absent
  or cannot accept writes is a non-delivery — there is deliberately no second write path, because
  a fallback outside the sink would escape duplicate suppression. The write RPC caps protobuf
  messages at 16 MiB in each direction on client and server; oversized writes fail before the agent
  executes `send.sh`, and there is no chunking or reassembly path.
- **Reads** (`api.sh`) still run through the shared host execution port (per-operation exec
  channels so cancelling one does not close the shared SSH connection), because read cursors belong
  to the endpoint the server's relay polls. `internal/agmsg` never installs panemux or panemux
  helper scripts on a remote host.

Write executions (the sink's transport on each host) must satisfy all of:

- Pass every value as a positional argument to a fixed shell literal and quote at the single
  construction boundary; never interpolate caller data into script text.
- `team` matches `[A-Za-z0-9_.-]+`; `from`/`to` match that name optionally followed by `@local` or
  `@ssh:<key>` (rejecting qualified `_system`, whitespace, control chars, extra separators, and
  shell syntax). Validation lives in `internal/relay` and is applied both by the sink before any
  state mutation and by the transport before execution.
- Reject NUL-containing message bodies and bodies empty after trailing-newline normalization before
  any state or send execution (preserving own-send ledger hashes).
- Record the durable write intent before invoking `send.sh` and record completion only afterward.
  An uncertain outcome is resolved against local agmsg history using the pre-send baseline before a
  later write from the same source stream may proceed; only the exact `(team, from, to, body)`
  tuple ordered after that baseline is evidence of storage. If the baseline is absent at the end of
  history, the write remains unproven and is retried rather than blocking the stream permanently.
  Completed dedupe records are bounded to 1024 per source host/team and store only the body's
  SHA-256 digest and byte length with the non-body tuple; within the sink write log, plaintext
  bodies may be retained only in unresolved intents, where retry requires them. Failed certain
  non-storage may abandon only its own intent.
- Pipe the body to `send.sh --body -` on stdin (never as an option-bearing argument).

Remote read calls must satisfy all of:

- Pass every value as an argument and quote every argument at the single SSH construction boundary;
  never interpolate caller data into probe script text.
- Export compile-time literal `AGMSG_SELF_NAME=off` (never from `os.Getenv`), unset `BASH_ENV` and
  `ENV`, and clear pinned built-in driver pane markers and Codex's thread identity
  ([agmsg contract](../backend/agent-board/agmsg.md#agmsg-compatibility-contract)) before running agmsg scripts or installers,
  preserving `HOME`/`PATH`/storage and never modifying agent-owned marks. When a required command
  (`bash`, `sqlite3`, `tar`, `mktemp`, `node`) is absent from the non-login exec `PATH`, scripts
  invoke `"${SHELL:-/bin/sh}" -lc` with `/dev/null` on stdin to read the user's login profile `PATH`
  (matching task launch's login-shell lookup); only the marked value is appended as data and never
  evaluated. Status probes ignore stdout preceding their fixed marker line.
- Leave SQL escaping solely to agmsg; expand `~/` in `~/.agents/skills/agmsg` before shell quoting.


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
process observations using existing local parsers. It never sends agmsg messages, changes roster
registrations, joins agents or writes to PTYs. Its installer shares `host.InputExecutor`'s fixed
script/stdin boundary and preserves exit status plus diagnostic output. Agent-specific Stop/Remove
do not alter agmsg, Codex hooks or their call leases. Observation failures fall back to SSH exec
independently for live and full collection.
