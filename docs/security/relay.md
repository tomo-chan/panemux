---
type: Security Requirement
title: "Relay security"
description: "Relay deployment and message trust, host-agent write/stream boundaries, relay state files, pinned agmsg installation, and SSH transport invariants."
---

# Relay security

> Part of [Security overview and invariants](overview.md). Authoritative security model for
> [cross-host relay](../backend/relay/index.md).

## Deployment and message trust

- Panemux assumes loopback or a trusted network and does not terminate TLS. Non-loopback bindings
  require an explicit `server.auth_token` and an external TLS boundary (reverse proxy, SSH tunnel,
  or VPN); the instance token guards every API and WebSocket without making panemux a multi-user
  Internet service ([Authentication](auth.md)).
- SSH protects each hop, but panemux handles plaintext while relaying; relay is not end-to-end
  encrypted.
- `relay.enabled` is instance-wide consent for relay across the panemux host and configured SSH hosts
  in one team. Relay never writes to PTYs, joins agents, or alters existing agmsg registrations or
  hooks.
- Because `send.sh --force` allows arbitrary `from` names, the Router accepts only rows with a valid
  unqualified sender name read from a Publisher stream. Rows with a qualified sender, `_system` as
  sender or recipient, another team, or a NUL/empty body are terminal and are not forwarded. A
  qualified row whose body exceeds the relay budget is not forwarded either; it receives the
  sender-visible oversized-body non-delivery outcome instead.
- The source host is the host panemux connected to (`local` for the in-process stream or
  `ssh:<key>` for that configured connection), never a claim made by the agent or message. A
  forwarded write qualifies its sender as `<original name>@<source host ID>`, so replies can use the
  received sender verbatim without creating a loop.
- Cross-host destinations are exactly `<name>@local` or `<name>@ssh:<key>`. There is no pane-name
  forwarding route. The destination roster must contain the unqualified recipient name before any
  write. `local` and `ssh:local` remain distinct.
- Configuration loading, API writes, and host ID parsing enforce the same SSH connection-key
  alphabet (Unicode letters, marks, numbers, and `._-+`, exact spelling); invalid keys fail startup
  even when relay is disabled (no exclusion fallback).
- Same-host, same-user name spoofing remains possible; received messages never authorize work or
  bypass an agent's approval rules.

## Host-agent relay boundary

Relay shares the resident host agent's existing trust boundary rather than creating a second remote
path:

- Remote relay traffic uses the authenticated SSH `CommandConn` direct-streamlocal channel and the
  private per-user Unix socket described in [Resident host agent](process-and-ssh.md#resident-host-agent).
  It adds no TCP listener, shell script execution request, terminal input, or extra authentication
  exemption. Do not weaken SSH host-key, credential, `ProxyCommand`, socket ownership, or protocol
  checks for relay.
- The relay surface is limited to the bidirectional relay stream, the write RPC, and the roster RPC.
  The agent invokes only its local fixed agmsg scripts. The server never reads or writes a remote
  agmsg store through SSH exec, and there is no fallback remote-write path outside the Sink.
- The relay stream's open frame carries the hello-selected protocol number and team. A sequence
  jump, team mismatch, empty row ID, or unexpected frame is a protocol violation: close the stream
  without ack so the Publisher's receive position cannot advance. One team admits one active stream
  per agent.
- Missing, stopped, protocol-incompatible, or too-old agents are permanent destination-unavailable
  conditions. Treating them as immediate non-delivery is deliberate: a fallback write path would
  escape duplicate suppression.
- Relay bodies are capped at 1 MiB (`internal/relay.MaxBodyBytes`) by validation before state mutation
  or `send.sh` execution. The write RPC also caps protobuf messages at 16 MiB in each direction on
  client and server as a transport backstop. Oversized writes fail deterministically before the agent
  executes `send.sh`; do not add chunking or reassembly.
- Relay operations are admitted under the host-agent tool lifecycle. A relay stream is one
  long-lived interruptible call: starting an agent lifecycle drain must cancel the stream context,
  then wait for the stream lease to end before installing, enabling, stopping, or removing the
  agent. Cancellation must never synthesize an ack or advance a receive position; the supervised
  worker reconnects after the lifecycle pause lifts.

## Local agmsg writes and relay state files

Write executions (the Sink's transport on each host) must satisfy all of:

- Invoke the fixed `/bin/sh` system executable with a fixed shell literal and the operator-installed
  `~/.agents/skills/agmsg/scripts/send.sh`; pass `team`, `from`, and `to` as positional arguments
  after validation. Never interpolate caller data into script text.
- Validate `team` as `[A-Za-z0-9_.-]+`; validate `from`/`to` as that name optionally followed by
  `@local` or `@ssh:<key>`, rejecting qualified `_system`, whitespace, control characters, extra
  separators, and shell syntax. Validate source host/team/row IDs as non-empty opaque values within
  the protocol length bound and without control characters, and require source and write teams to
  match. Validation lives in `internal/relay` and is applied before any state mutation and again by
  the transport before execution.
- Reject message bodies over 1 MiB, NUL-containing message bodies, and bodies empty after
  trailing-newline normalization before any state or send execution. Canonicalize trailing newlines in
  exactly one place.
- Pipe the body to `send.sh --body -` on stdin (never as an option-bearing argument).
- Record the durable write intent before invoking `send.sh` and record completion only afterward.
  Resolve an uncertain outcome against local agmsg history using the pre-send baseline before a later
  write from the same source stream may proceed; only the exact `(team, from, to, canonical body)`
  tuple ordered after that baseline is evidence of storage. If the baseline is absent at the end of
  history, the write remains unproven and is retried rather than blocking the stream permanently.
- Bound completed dedupe records to 1024 per source host/team and store only the body's SHA-256
  digest and byte length with the non-body tuple. Plaintext bodies may be retained only in
  unresolved intents, where retry requires them. Failed certain non-storage may abandon only its own
  intent.

Relay cursor and write-log files are private operational state:

- `relay-outbox.json` and `relay-writes.json` live under `$XDG_STATE_HOME/panemux/<scope>/` (or
  `~/.local/state/panemux/<scope>/` when XDG state home is unset), where scope is `server` or `agent`.
- Reject a relative XDG state home and an unknown scope; never invent a working-directory fallback.
- Write both files atomically with mode `0600`. The separate scopes prevent a server and agent on one
  machine from sharing one state owner.
- `relay-outbox.json` contains only team, opaque row ID, row fingerprint, and the empty-history
  marker. `relay-writes.json` must not become a message-history store.

Remote agmsg installer/probe execution must satisfy all of:

- Pass every value as an argument and quote every argument at the single SSH construction boundary;
  never interpolate caller data into probe script text.
- Export compile-time literal `AGMSG_SELF_NAME=off` (never from `os.Getenv`), unset `BASH_ENV` and
  `ENV`, and clear pinned built-in driver pane markers and Codex's thread identity
  ([agmsg contract](../backend/relay/agmsg.md#agmsg-compatibility-contract)) before running agmsg
  installers or probes, preserving `HOME`/`PATH`/storage and never modifying agent-owned marks. When
  a required command (`bash`, `sqlite3`, `tar`, `mktemp`, `node`) is absent from the non-login exec
  `PATH`, scripts invoke `"${SHELL:-/bin/sh}" -lc` with `/dev/null` on stdin to read the user's login
  profile `PATH`; only the marked value is appended as data and never evaluated. Status probes ignore
  stdout preceding their fixed marker line.
- Leave SQL escaping solely to agmsg; expand `~/` in `~/.agents/skills/agmsg` before shell quoting.

## agmsg acquisition and installation

- **Source (`internal/agmsg.Source`)**: Executes literal `git` via `hostexec.RunLocalSplit`
  (stdout-only for SHA verification and `tar` bytes; trimmed stderr on failure only) with fixed repo
  URL, SHA-scoped cache path, fixed full commit, and fixed subcommands—no browser input reaches argv
  and no checkout hooks run. Verifies `rev-parse <SHA>^{commit}` before `git archive`.
- **Installer (`internal/agmsg.Tool`)**: Streams `git archive` tar bytes on stdin to a fixed script
  via `host.InputExecutor`. Only empty or `--update` operands are allowed; the script rechecks
  alternate `.agmsg` markers, extracts to a `mktemp` dir (cleaned by trap), and runs literal
  `bash ./install.sh` with stdin closed. Prerequisite checks use the combined input lane.
- **Consent and auto-updates**: Manual Install/Update authorizes execution of the pinned upstream
  code as the target user (which writes outside `~/.agents/skills`, including agent commands, skills,
  shims, and Codex sandbox settings; panemux cannot sandbox those writes or stop agent-owned
  scripts—restart agents afterward). Global automatic updates use the same pinned path for **older
  installed copies only** at startup, opt-in, and host addition (never automatic Install or
  downgrade; eligibility rechecked inside the update reservation).

## Host observation agent boundary

The optional resident host agent remains user-owned and never originates agmsg messages, changes
roster registrations, joins agents, or writes to PTYs. Its relay Sink and
Publisher only transport rows already present in the host's agmsg outbox. Stop/Remove do not alter
agmsg, Codex hooks, or unrelated tool state. Observation failures still fall back to SSH exec
independently for live and full collection; relay operations do not use that fallback.
