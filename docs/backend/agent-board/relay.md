---
type: Specification
title: "Cross-Host Messaging Relay"
description: "UI-less ownership boundaries, lifecycle, addressing, forwarding, acknowledged writes, cursors, own-send ledger, and limitations of the agmsg relay."
---

# Cross-Host Messaging Relay

Agent Board's remaining backend is a UI-less cross-host messaging relay. It moves agmsg messages
between the panemux host and configured SSH hosts. It has no panel, REST read model, message cache
for UI/status projection, pane process watcher, or task-observation consumer. The only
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
    Relay -->|MessageClient port| Adapter["internal/agmsg client"]
    Adapter -->|reads, rosters, and local writes| LocalAgmsg
    Adapter -->|reads and rosters over shared host execution| RemoteAgmsg
    Adapter -->|acknowledged write request| Agent
    Agent -->|validated local send.sh write| RemoteAgmsg
```

Panemux runs on one host and reaches itself plus every `ssh_connections` key through the shared host
execution port, including hosts with no panes. It enforces the
[shared connection-key rule](../workspace/sessions.md#defining-connections-in-ssh_connections) so
every configured host can appear in a `BoardID`. The panemux server is never installed or run
remotely; panemux-agent is a separate resident binary. On the relay host only `internal/agmsg`
composes direct agmsg script invocations; on a remote destination panemux-agent invokes the local
scripts for acknowledged writes. `internal/board` sees the narrow `MessageClient` port. Panemux
never reads or modifies agmsg's database or team files.

- **Panemux owns**: configuration, host polling, cross-host routing, delivery retry and failure
  notices, sender validation, the own-send ledger, relay cursor persistence, and the single agmsg
  script adapter.
- **agmsg owns**: team membership, identities, durable message storage, delivery, and script
  behavior. The resident **panemux-agent** owns the remote destination's write serialization and
  deduplication state; it does not take over team membership or message storage.
- **State & persistence**: the relay is transport-only. It keeps no second message store and does
  not interpret message bodies. Panemux persists only local private (`0600`) operational metadata —
  a bounded history of opaque relay cursors and their destination identities per host/team in
  `~/.config/panemux/board-relay-cursor.json`. The only destination-side panemux state is the
  agent's private write deduplication file described below, stored in durable user state rather
  than runtime or cache state.
- **Package layout**: `internal/board` contains the relay, routing types, cursor file, identity
  validation, and own-send ledger. `internal/agmsg` contains the script client, paths, versions,
  parsing, installation/update tool, compatibility fixtures, and the transport-side write port.
  `internal/agmsgwrite` contains only the fixed script environment and validation shared by the SSH
  adapter and panemux-agent. The agent's write store and protocol handler remain in
  `internal/hostagent`.
- **Dependency boundary**: production code in `internal/board`, `internal/agmsg`, and
  `internal/agmsgwrite` may depend only on the host-connectivity layer (`internal/host`,
  `internal/hostexec`, `internal/hosttools`), the low-level path/file helpers (`internal/fileops`,
  `internal/homedir`, `internal/cachedir`), the Go standard library, and — for `internal/agmsg` and
  `internal/agmsgwrite` only — `internal/board`. In particular, `internal/board` and
  `internal/agmsg` do not import `internal/hostagent`; the entry point injects the host-agent write
  function into the agmsg client. `.golangci.yml`'s depguard rules enforce that boundary; the
  throwaway-module fixtures in `scripts/depguard_architecture_test.sh` prove those rules reject
  violations.

| Resource | Panemux host | SSH-reached host |
|---|---:|---:|
| panemux server and browser API | yes | never |
| relay cursor file | yes | never |
| agmsg | optional | installed separately by operator |
| agent process | unused for direct local writes | required for acknowledged remote writes |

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
    `from=<original name>@<source BoardID>` (even when targeting the source host). Before writing,
    the relay reads the destination agmsg roster when the transport exposes it; a recipient absent
    from that roster is an incorrect destination rather than a message to retry. Roster cache
    entries are scoped to the confirmed destination endpoint, so replacing the SSH endpoint cannot
    reuse the old store's membership answer.
  - Compatibility: an unqualified recipient matching a configured pane on another host forwards
    there with `from=<original name>@<source BoardID>`; receivers reply to that qualified sender so
    copy rejection survives pane removal or movement without a forwarding ledger.
  - Unqualified `_system` is terminal for relay purposes. Its body is opaque and is not interpreted
    as a status report.
- **Sender validation**: valid unqualified names read from host `H` through `api.sh` are accepted as
  originating at `H` without roster lookup. Every `from` containing `@` (including forwarded copies),
  unqualified pane IDs owned by another host, and wrong-team rows are rejected before forwarding.
- **`_system` own-send ledger**: `from == "_system"` requires consuming one entry from the
  short-lived multiset ledger keyed by `(destination host, endpoint, team, unqualified recipient,
  body hash)`
  (preserving identical repeated sends; failed sends cancel one entry; unmatched or expired rows are
  rejected). The endpoint is part of the match because the row being validated was read from one
  endpoint's stream: a row read back from a replacement endpoint must not authenticate against a
  notice the relay wrote through the old endpoint. Relay delivery notices are the current producer: their recipient is the already
  syntax-validated original sender, and the notice's destination-visible unqualified recipient is
  recorded immediately before each source-host send attempt; a failed write forgets that entry.
  Any future producer must validate all recipients before sending any and use the same
  record-before-send/forget-on-failure order. A ledger-matched own send is terminal and is never
  re-forwarded.

## Acknowledged delivery, retry, and failure notices

The relay treats delivery as acknowledged transport, not fire-and-forget forwarding:

- agmsg has no forward `after-id` read. Each source poll therefore reads newest-first-selected pages
  with `api.sh get teams <team> messages --limit N --before-id <id>`, walking backward until it finds
  the opaque cursor. `defaultBoardPollPageSize` (200) and `defaultBoardBackfillPageSize` (1000) are
  page sizes only; they are not a number of rows the relay may discard. Pagination exists to bound
  one SSH/script round trip, not to bound recovery. The measured production shape motivating this
  design was one team with 365 messages over 9.5 days, at most 18 messages in one hour, and a
  largest body of 584 bytes, so count limits were never a performance requirement.
- Rows read from one source endpoint form an in-memory retry queue. Because agmsg gives the source
  one opaque receive position rather than per-row acknowledgments, the relay processes that queue in
  source order. This is stricter than the required per-sender ordering, but it prevents a later row
  whose cursor cannot yet be acknowledged from overtaking a failed earlier row and then duplicating
  after a restart. The queue is retained independently per endpoint: a temporary replacement
  endpoint accumulates and retries its own rows, and returning to the original endpoint resumes its
  retained queue instead of re-reading rows the source already answered for. The possible-loss
  decision is per endpoint for the same reason — a replacement endpoint is polled on its own
  merits, and a temporary switch away does not clear the original endpoint's flag. Both are bounded
  with the same eight-endpoint FIFO history as the cursors they belong to.
- A row's cursor advances only after the destination write succeeds (or the row becomes terminally
  complete as described below). The cursor write is attempted before the next row is sent. If the
  write fails, the already delivered row stays acknowledged in memory but is not sent again; the
  first operation of every later poll is another cursor-write attempt. New reads and deliveries wait
  until that write succeeds.
- Production writes to SSH destinations do not execute `send.sh` through SSH from the relay host.
  The agmsg client calls the destination's resident panemux-agent with protocol v3's `write`
  operation. The request carries a write ID — `{source endpoint, team, source row ID}` — plus the
  destination write tuple `team/from/to/body`. The endpoint and row ID are opaque equality-only
  values. Routing uses the destination endpoint identity confirmed by the SSH handshake: the same
  opaque identity selects the roster cache entry and travels with the mutation through agent startup
  and the direct-streamlocal dial. If no endpoint is confirmed, or the pooled connection selected
  for execution is a replacement with another identity, the write fails before command or request
  bytes reach that connection and remains retryable. Writes addressed to the panemux host itself
  remain direct local agmsg writes.
- The agent state needed for deduplication is exactly one newest completed write plus at most one
  unresolved intent per `(source endpoint, team)`, not a fixed-size ID cache. The relay processes
  one source endpoint/team in order; after a write is acknowledged it marks that row's receive
  position advanced in memory and persists that position before popping the row or starting the
  next one. If panemux restarts, only the head row can be replayed, so the newest completed record
  is enough to acknowledge that replay; while a write response is uncertain, the single unresolved
  intent is enough because the relay cannot start a second row for the same stream.
- The agent persists the intent before invoking agmsg. If the agent or relay loses the response
  after that point, a retry first scans destination history backward in pages of 200 rows to the
  baseline captured before the original send. An exact `team/from/to/body` match newer than that
  baseline is treated as the already committed write; otherwise the agent sends once and then
  persists the completed record. The body in the intent, completed record, send, and history
  comparison is the canonical transport form: every trailing LF is removed, matching pinned
  `send.sh --body -`, while CR, trailing spaces, leading LF, and embedded LF remain unchanged.
  State written before this rule is canonicalized when loaded. State lives in a private (`0600`)
  `board-writes.json` under
  `$XDG_STATE_HOME/panemux/agent/`, or under `~/.local/state/panemux/agent/` when `XDG_STATE_HOME`
  is unset; a relative state or home directory is rejected. This is deliberately neither beside the
  runtime socket nor in cache state. Runtime state may disappear across a reboot or full logout/login
  cycle, and operators or system cleaners may delete cache directories without treating their contents
  as data loss, while this record is the evidence that suppresses a retried duplicate after exactly
  those events. The socket itself remains in runtime state.
- This crash verification is limited by agmsg's public schema: it has no idempotency key, so an
  exact tuple is the strongest evidence available. In panemux production only the relay constructs
  the qualified sender form `alice@hostA`, and one agent serializes its writes. The collision
  therefore requires another independent writer — for example a second panemux relay pointed at the
  same destination — concurrently writing the same team, qualified sender, recipient, and body
  while the first write is unresolved. That collision can be mistaken for the original committed
  write. Independent same-user writers remain outside panemux's authentication boundary.
- Delivery notices written back to a remote source host use the same agent write path. They form a
  synthetic source stream `relay-notice:<source endpoint>`; row IDs are `incorrect:<row>`,
  `warning:<row>`, or `final:<row>`, so retrying one notice is idempotent while the warning and
  final notices for one row cannot deduplicate each other.
- An incorrect destination is terminal. Unknown hosts, recipient names absent from the destination
  roster, and SSH destinations with no panemux-agent produce an immediate non-delivery notice to
  the original sender on the source host, after which the row is complete; the agent-missing notice
  names that reason. A host whose agent exists but cannot be reached remains a retryable transport
  failure under the timing rules below. Malformed or security-rejected addresses are dropped
  without a notice. The notice is plain text from `_system`, for example
  `panemux relay: message to "orch@ssh:missing" was not delivered: unknown host "ssh:missing"`.
  It deliberately does not quote the original body.
- A reachable-looking but failing destination is retried. After ten continuous minutes of failure
  the relay writes one plain-text `_system` notice of the form
  `panemux relay: message to "<recipient>" is still undelivered after 10 minutes; retrying`.
  After 24 hours it writes
  `panemux relay: message to "<recipient>" was not delivered after 24 hours; giving up`
  and completes the row. Failure age and the warning-sent bit are persisted beside the endpoint's
  cursor state, so a panemux restart continues the original ten-minute/24-hour timing instead of
  resetting or repeating the one-shot warning. Because rows are processed one at a time in source
  order, a row waiting behind a failed earlier row has not failed yet itself; its own failure timing
  starts when it reaches the front and its destination write is attempted.
- `_system` notices are terminal relay rows and are never forwarded, preventing notification loops.
- If backward pagination reaches the oldest available source row without finding the persisted
  cursor, the relay does not skip forward or treat the newest page as a cold start. It marks the
  source as possible loss, logs it, stops polling that source, and exposes the flag through
  `Relay.DeliveryStatus`.
- `Relay.DeliveryStatus` is the small in-process status port for this stage. It reports, per
  destination host, the number of undelivered in-memory rows and the oldest such row's age, plus the
  source-level possible-loss flag. It is intentionally not an HTTP API; `/api/diagnostics` belongs
  to the later diagnostics stage that will consume it.
- A body agmsg cannot accept (currently one containing NUL, `U+0000`, or one empty after
  trailing-LF normalization) can never be retried into the destination successfully. The relay logs
  the rejection and completes that row without altering or forwarding it. The destination agent
  applies the same validation before reading a baseline, recording an intent, or invoking
  `api.sh`/`send.sh`, so such a body cannot reach those scripts through the acknowledged write path.
  These rows should not occur through agmsg's own validated send path; this rule keeps a corrupted or
  foreign store row from blocking every row behind it forever.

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

- Hosts within one relay pass run concurrently, retaining per-host operation deadlines and the
  shared command connection's session semaphore. A pass is synchronous: the relay never starts a
  second pass while one is still running. With `time.Ticker`, ticks that arrive during a slow pass
  collapse into at most one pending tick instead of parking one poll goroutine per tick. Errors are
  joined in stable host order.
- A source is not re-read while rows already read from it are waiting for a stopped or paused
  destination. The retained in-memory batch is retried when the destination accepts work again;
  this closes the former sliding-window loss without repeatedly charging the source for the same
  backlog.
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
  to refresh ordering. The first read from each endpoint uses the larger backfill page size,
  including a replacement endpoint or one whose cursor was evicted. Cursor entries written before
  endpoint tracking have no stored identity: the first confirmed endpoint for that host adopts the
  legacy cursor exactly once, and that ownership change is persisted even when the poll returns no
  rows. A failed ownership write remains dirty and is retried on every later poll.
- Confirmed agmsg absence is an unavailable transport, not a successful empty read, so manual
  installation after absence still receives the endpoint's first-read backward pagination. Because
  pages are walked back to the cursor, no rows are intentionally dropped for exceeding a page.
- SSH dials for polling and sending start in the background (returning connecting state rather than
  consuming the pass timeout). Repeated identical poll errors log only on each endpoint's failure-state
  transitions, so the same failure text on a replacement endpoint logs as new state rather than
  being suppressed as a duplicate of the old endpoint's error.

## Known limitations

- **Availability & recovery**: failed SSH dials back off `60 s` (in-use drops redial immediately;
  host-menu Reconnect clears cooldown); confirmed missing agmsg is retried at most once per minute
  per host and immediately after a managed installer attempt; updates pause only panemux calls
  (restart agents after Install/Update; failed installers may need manual recovery);
  `~/.ssh/config`-only panes are excluded unless listed in `ssh_connections`; editing
  `~/.ssh/config` externally does not retarget an established shared command connection, so the new
  resolution is used only after that connection drops or is forgotten/reconnected, or after restart.
- **Delivery guarantees**: cross-host forwarding is acknowledged and retried. SSH destinations
  require panemux-agent; with it, replay after an uncertain or crashed write is suppressed by the
  durable write ID/intent mechanism above. It is still not a distributed exactly-once proof: the
  exact-tuple collision described there can hide a write when an independent writer uses the same
  qualified sender tuple concurrently, and direct writes to the panemux host itself do not have an
  agent-side idempotency record. There are no message claim/lease semantics in agmsg itself;
  same-user impersonation is possible on a host; panemux is always in the data path (no
  peer-to-peer host connections). Endpoint identity follows SSH's
  host-key model: rotating a host key makes the endpoint new even if its agmsg store survived, so
  the first read there can duplicate rows already delivered from the same surviving store; more than
  eight newer endpoint identities can also evict an older cursor and replay that endpoint's backlog.
  The tradeoff is deliberate because reusing host-local opaque IDs across the wrong store can
  instead skip messages permanently. A cursor that disappears from its source history is possible
  loss and stops that source until the operator repairs the cursor/store state; panemux does not
  silently choose a new position. Repairing the cursor file or store requires a panemux restart
  before that source is read again.
- **External dependency**: NUL-containing bodies (`U+0000`) and bodies empty after trailing-LF
  normalization are rejected before execution (never silently altered); in the relay they are terminal
  corrupted rows rather than retrievable transport failures. Pinned agmsg v1.10.0
  (`834dfe8e48d2b03d683be5b61dee78cb4f9903fc`) removes every trailing LF from stdin/file bodies while
  preserving CR, trailing spaces, leading LF, and embedded LF; panemux records and verifies
  acknowledged writes in that same canonical form. agmsg promises compatibility only for its read API,
  not write scripts; untested versions warn and continue.
