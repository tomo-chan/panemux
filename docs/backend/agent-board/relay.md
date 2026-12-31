---
type: Specification
title: "Cross-Host Messaging Relay"
description: "UI-less ownership boundaries, lifecycle, addressing, forwarding, cursors, own-send ledger, and limitations of the agmsg relay."
---

# Cross-Host Messaging Relay

Agent Board's remaining backend is a UI-less cross-host messaging relay. It moves agmsg messages
between the panemux host and configured SSH hosts. It has no panel, REST read model, in-memory
message cache, status projection, pane process watcher, or task-observation consumer. The only
browser-facing feature in this area is the host menu's agmsg Install / Update operation, which uses
`internal/agmsg`'s host tool rather than the relay.

Missing or unreachable agmsg disables relaying on that host without affecting terminal panes, and
untested agmsg versions warn without blocking startup. Security rules live in
[Agent Board security](../../security/agent-board.md); historical rationale lives in
[Agent Board decisions](../../decisions/agent-board.md).

## Architecture and ownership

```mermaid
flowchart TB
    subgraph PanemuxHost["panemux host"]
        Relay["internal/board relay"]
        Cursors[("private relay cursor file")]
        LocalAgmsg[("local agmsg, optional")]
    end

    subgraph RemoteHost["SSH-reached host"]
        RemoteAgmsg[("agmsg")]
        Agent["agent process"]
    end

    Relay --> Cursors
    Relay -->|read: MessageClient port| Adapter["internal/agmsg client"]
    Adapter --> LocalAgmsg
    Adapter -->|read: shared host execution port| RemoteAgmsg
    Relay -->|write: hostagent write RPC| Agent
    Relay -->|write: in-process sink| LocalSink["internal/relay sink (server scope)"]
    Agent -->|sink| RemoteAgmsg
    LocalSink --> LocalAgmsg
```

Panemux runs on one host and reaches itself plus every `ssh_connections` key through the shared host
execution port, including hosts with no panes. It enforces the
[shared connection-key rule](../workspace/sessions.md#defining-connections-in-ssh_connections) so
every configured host can appear in a `BoardID`. Panemux never installs or runs itself remotely.
Only `internal/agmsg` invokes agmsg scripts; `internal/board` sees the narrow `MessageClient` port.
Panemux never reads or modifies agmsg's database or team files.

- **Panemux owns**: configuration, host polling, cross-host routing, sender validation, the own-send
  ledger, relay cursor persistence, and the single agmsg script adapter.
- **Writes are deduplicated sink writes**: every relayed row is written through `internal/relay`'s
  sink, keyed by its source `(host, team, row ID)` plus the destination write tuple
  `(team, from, to)` and the canonical body. Repeating that identical write is acknowledged without
  another send. The same source row ID with different content is deliberately a new write: dropping
  it could lose a row in a rebuilt source store, and this design prefers a possible duplicate over
  silent loss. Remote destinations receive the write through the host agent's write RPC; the agent
  executes its local agmsg `send.sh` itself. Writes to the panemux host use the server's own
  in-process sink. Both owners keep separate atomic (`0600`) write logs under the panemux state
  directory (agent scope on the agent host, server scope on the panemux host). Completed records are
  retained oldest-to-newest, at most 1024 per source host/team, plus at most one unresolved intent;
  rows evicted by that bound are outside the duplicate-suppression window. A completed record stores
  the canonical body only as its SHA-256 digest and byte length, and dedupe compares that digest and
  length with the non-body tuple; within the write log, the plaintext body is retained only in an
  unresolved intent, where it is needed for retry. A host with no write-capable agent is a
  non-delivery: the retired SSH-exec
  `send.sh` path does not return, because a second write path would escape duplicate suppression.
- **Write intents settle before reordering**: the sink records a durable intent and the newest
  destination row ID as its baseline before invoking agmsg, then records completion after the send.
  When agmsg proves the row was not stored, the sink abandons the intent. When the outcome is
  uncertain, the next write from the same source stream first scans destination history backward to
  that baseline. An exact tuple ordered after the baseline completes the intent without resending;
  absence resends the write. If the scan reaches the end of history without finding the baseline,
  the write cannot be proven either way and is resent as well, preferring a possible duplicate over
  silent loss. Until the outcome is settled, later writes from that source stream fail rather than
  overtaking it. This is lazy per-stream recovery, not a source-cursor retry: a single uncertain
  write with no later write can remain unresolved until another write or restart retry reaches the
  sink.
- **agmsg owns**: team membership, identities, durable message storage, delivery, and script
  behavior.
- **State & persistence**: the relay is transport-only. It keeps no second message store and does
  not interpret message bodies. Panemux persists only local private (`0600`) operational metadata —
  a bounded history of opaque relay cursors and their destination identities per host/team in
  `~/.config/panemux/board-relay-cursor.json`.
- **Package layout**: `internal/board` contains the relay, routing types, cursor file, identity
  validation, and own-send ledger. `internal/agmsg` contains the script client, paths, versions,
  parsing, installation/update tool, and compatibility fixtures.
- **Dependency boundary**: production code in `internal/board` and `internal/agmsg` may depend only
  on the host-connectivity layer (`internal/host`, `internal/hostexec`, `internal/hosttools`), the
  low-level path/file helpers (`internal/fileops`, `internal/homedir`, `internal/cachedir`), the Go
  standard library, and — for `internal/agmsg` only — `internal/board`. `.golangci.yml`'s depguard
  rules enforce that boundary; the throwaway-module fixtures in
  `scripts/depguard_architecture_test.sh` prove those rules reject violations.

| Resource | Panemux host | SSH-reached host |
|---|---:|---:|
| panemux server and browser API | yes | never |
| relay cursor file | yes | never |
| agmsg | optional | installed separately by operator |
| agent process | optional | yes |

## Lifecycle and configuration

```yaml
agent_board:
  enabled: false # opt in for the whole instance
  # mode: monitor # deprecated: validated, warned about once per load, and ignored
  team: "panemux"
  agmsg_auto_update: false # update older installed copies on all hosts
```

- Enablement and `team` are instance-wide. Removed pane `agent_board` blocks and
  `agent_board.agmsg_path` produce migration errors; each host uses `~/.agents/skills/agmsg`.
- `agent_board.mode` accepts `monitor`, `turn`, `both`, `off`, or empty for one release, warns once
  per load, has no runtime effect, and is omitted on save.
- When Agent Board is disabled, composition builds no relay and no messaging clients.
- When it is enabled, composition builds the relay at server startup even when there are no panes,
  no browser session, and no initially reachable SSH host. `runServer` then runs it for the server
  lifetime. Messaging does not start task observation: task/event observation starts only for its
  own stream or REST consumers.
- Clients are lazy. A missing or offline host is retried through the shared execution pool on later
  polls. Confirmed agmsg absence is retried at most once per minute, so an operator-installed
  copy is discovered without restarting panemux while absence retries cost at most one probe per
  host per minute (the relay itself polls every five seconds). A managed installer still
  invalidates that cache immediately through the host tool revision.
- An SSH pane participates in legacy bare-pane recipient routing only when its `connection` exactly
  matches an `ssh_connections` key; a `~/.ssh/config`-only pane warns at startup and is excluded.
  Every configured pane ID is eligible while the instance-wide board is enabled; there is no process
  detection or registration step.
- `_system` is reserved and rejected as a pane ID or team. External processes can still pass it to
  agmsg, so relay validation relies on the own-send ledger rather than the name alone.

## Addresses, forwarding, and sender validation

agmsg is host-local. The relay polls `local` and each `ssh:<ssh_connections key>` (`BoardID()`, where
`ssh:local` is distinct from `local`) for `agent_board.team` without requiring panes.

- **Syntax**: agent names match `[A-Za-z0-9_.-]+`; SSH keys match `[\p{L}\p{M}\p{N}_.+-]+`
  (preserving spelling without normalization); qualified addresses are `<name>@local` or
  `<name>@ssh:<key>`. Empty parts, extra `@`/`:`, shell syntax, unknown hosts, and qualified
  `_system` are rejected before forwarding.
- **Routing**:
  - Unqualified ordinary recipients stay local on the source host.
  - Qualified recipients forward to the target host with `to=<name>` and
    `from=<original name>@<source BoardID>` (even when targeting the source host), requiring neither
    a pane nor a roster entry.
  - Compatibility: an unqualified recipient matching a configured pane on another host forwards
    there with `from=<original name>@<source BoardID>`; receivers reply to that qualified sender so
    copy rejection survives pane removal or movement without a forwarding ledger.
  - Unqualified `_system` is terminal for relay purposes. Its body is opaque and is not interpreted
    as a status report.
- **Sender validation**: valid unqualified names read from host `H` through `api.sh` are accepted as
  originating at `H` without roster lookup. Every `from` containing `@` (including forwarded copies),
  unqualified pane IDs owned by another host, and wrong-team rows are rejected before forwarding.
- **`_system` own-send ledger**: `from == "_system"` requires consuming one entry from the
  short-lived multiset ledger keyed by `(destination host, team, unqualified recipient, body hash)`
  (preserving identical repeated sends; failed sends cancel one entry; unmatched or expired rows are
  rejected). The relay currently exposes no panemux-originated send operation, so the ledger has no
  production producer. When one is added, it must validate all recipients before sending any and
  record destination-visible unqualified recipients in the ledger immediately before each send
  attempt. A ledger-matched own send is terminal and is never re-forwarded.

## Plugin send and reply contract

Send cross-host messages with agmsg's public `send.sh` using an unqualified sender name and
`--force` (required because remote identities are not in the local roster); reply verbatim to the
received `from` (for example, `worker@ssh:build`):

```sh
bash ~/.agents/skills/agmsg/scripts/send.sh panemux worker orch@local 'ready for review' --force
```

For option-like bodies, pass `--body -` on stdin so `send.sh` never parses text as flags:

```sh
printf '%s' '--force is message text' |
  bash ~/.agents/skills/agmsg/scripts/send.sh panemux worker orch@local --body - --force
```

Panemux neither registers proxy roster entries nor distributes a send wrapper. Source-host
attribution is not same-user authentication: any same-user process on `H` can impersonate a name in
`H`'s agmsg installation, and receiving a message never authorizes work or bypasses approval rules.

## Polling, startup backfill, and connection handling

- Hosts within a relay poll run concurrently, retaining per-host operation deadlines and the shared
  command connection's session semaphore. Each tick starts only hosts whose previous pass finished,
  so a slow host never delays another host's next cycle. Errors are joined in stable host order and
  cursor persistence is coordinated once per pass after the host reads.
- Each poll reads a bounded newest window, selects rows after its opaque cursor, validates them,
  forwards eligible rows, and advances the source cursor even after a forwarding failure. The cursor
  file is written atomically when at least one cursor changed. If that write fails, the unacknowledged
  state is retried on every later poll, including a poll with no rows, until persistence succeeds.
- A cursor belongs to the confirmed destination endpoint, not merely to the `ssh_connections` key.
  For an SSH host that identity is the SHA256 fingerprint of the verified target host key plus the
  login user whose agmsg store the connection reads; for the panemux host it is the fixed local
  identity. The fingerprint is observed only after normal `known_hosts` verification succeeds.
  ProxyJump host keys, credentials, key files, known-hosts files, network addresses, and proxy
  routes do not form the identity. Relay routing does not track `~/.ssh/config` revisions or use a
  shallow hostname/user/port tuple to retire a live pooled connection. Resolution belongs to dialing:
  an established shared connection keeps the endpoint it was dialed to even if the file is edited
  externally, while a dropped, forgotten, reconnected, or restarted connection resolves the file anew.
  Until an SSH handshake confirms the endpoint, that host is not polled and no legacy cursor is migrated.
- Cursors are retained per endpoint identity, at most eight per host/team. Returning to an endpoint
  resumes its own cursor instead of replaying rows already read there. Eviction is first-in
  first-out rather than least-recently-used so ordinary reads do not become cursor-file writes just
  to refresh ordering. The first read from each endpoint uses the larger backfill window, including a
  replacement endpoint or one whose cursor was evicted. That first-read state is consumed only after
  the read's destination batch is admitted; a paused destination leaves the retry in the backfill
  window rather than narrowing it to the steady-state limit. Cursor entries written before endpoint
  tracking have no stored identity: the first confirmed endpoint for that host adopts the legacy
  cursor exactly once, and that ownership change is persisted even when the poll returns no rows.
  A failed ownership write remains dirty and is retried on every later poll.
- After one destination times out, remaining rows for it in that source pass skip sending while
  their cursor still advances; other destinations continue. Managed tool-update pauses are different:
  destination leases are admitted before ledger or cursor mutation, so a paused destination leaves
  the source batch retryable.
- A larger bounded backfill per host/team re-reads recent rows on the first admitted read from
  each confirmed endpoint. Confirmed agmsg absence is an unavailable transport, not a successful
  empty read, so manual installation after absence still receives that first-read backfill. Rows
  outside the backfill window are not recovered. Because the relay keeps no history projection,
  this backfill exists only to transport still-unseen rows according to the persisted cursors.
- SSH dials for polling and sending start in the background (returning connecting state rather than
  consuming the pass timeout). Repeated identical poll errors log only on each host's failure-state
  transitions, even when concurrent ticks skip that host while it is still polling.

## Known limitations

- **Availability & recovery**: failed SSH dials back off `60 s` (in-use drops redial immediately;
  host-menu Reconnect clears cooldown); confirmed missing agmsg is retried at most once per minute
  per host and immediately after a managed installer attempt; updates pause only panemux calls
  (restart agents after Install/Update; failed installers may need manual recovery);
  `~/.ssh/config`-only panes are excluded unless listed in `ssh_connections`; editing
  `~/.ssh/config` externally does not retarget an established shared command connection, so the new
  resolution is used only after that connection drops or is forgotten/reconnected, or after restart.
- **Delivery guarantees**: cross-host forwarding is best-effort at the relay-cursor level (a failed
  write advances the source cursor and that row is not read again); recovery of an uncertain agmsg
  outcome is the destination sink's lazy per-stream intent settlement described above, so a stream
  with no later write can leave an uncertain outcome unsettled. A crash between forward and cursor
  persist re-attempts the write, which the destination sink deduplicates only while its exact tuple
  remains within the newest 1024 completed rows for that source stream; eviction beyond that bound
  can duplicate. Bursts exceeding the poll window drop
  oldest overflow rows; there are no message claim/lease semantics; same-user impersonation is
  possible on a host; panemux is always in the data path (no peer-to-peer host connections).
  Endpoint identity follows SSH's host-key model: rotating a host key makes the endpoint new even if
  its agmsg store survived, so the bounded backfill is read again. The sink normally prevents copies
  while those exact tuples remain in its 1024-record window; older evicted rows can duplicate. More
  than eight newer endpoint identities can also evict an older cursor and replay that endpoint's
  backfill window under the same sink bound. The tradeoff is deliberate because reusing host-local
  opaque IDs across the wrong store can instead skip messages permanently.
- **External dependency**: NUL-containing bodies (`U+0000`) are rejected by the write validation in
  `internal/relay` before any state or execution (never silently altered), and bodies empty after
  trailing-newline normalization are rejected as well. The sink canonicalizes trailing newlines
  itself before writing. Pinned agmsg v1.7.1
  (`f5898f49eb3d3c079c446dab4bca715b832da313`). agmsg promises compatibility only for
  its read API, not write scripts; untested versions warn and continue.
