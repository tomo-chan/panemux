---
type: Specification
title: "Cross-Host Messaging Relay"
description: "Transactional-outbox ownership, lifecycle, addressing, delivery, state files, and limitations of the host-to-host agmsg relay."
---

# Cross-Host Messaging Relay

The relay is a UI-less cross-host messaging transport for agmsg. It moves rows addressed to a
qualified host between the panemux host and configured SSH hosts. It has no panel, REST read model,
in-memory message cache, status projection, pane process watcher, or task-observation consumer. The
only browser-facing feature in this area is the host menu's agmsg Install / Update operation, which
uses `internal/agmsg`'s host tool rather than the relay's delivery path.

Missing agmsg or a missing `panemux-agent` disables relaying for the affected host without affecting
terminal panes or other hosts. Security rules live in [relay security](../../security/relay.md);
historical rationale lives in [Agent Board and relay decisions](../../decisions/agent-board.md).

## Architecture and ownership

The relay follows the transactional-outbox shape: each host's agmsg history is its outbox, a
Publisher sends unacknowledged rows, the panemux server's Router chooses destinations, and each
host's Sink is the idempotent consumer.

```mermaid
flowchart TB
    subgraph PanemuxHost["panemux host"]
        Router["Router (server, in memory)"]
        LocalPublisher["Publisher (server scope)"]
        LocalSink["Sink (server scope)"]
        LocalAgmsg[("local agmsg, optional")]
        ServerState[("server relay state files")]
    end

    subgraph RemoteHost["SSH-reached host"]
        Agent["panemux-agent"]
        RemotePublisher["Publisher (agent scope)"]
        RemoteSink["Sink (agent scope)"]
        RemoteAgmsg[("agmsg")]
        AgentState[("agent relay state files")]
    end

    LocalPublisher -->|in-process row / ack| Router
    RemotePublisher -->|relay stream: row / ack| Router
    Router -->|in-process write / roster| LocalSink
    Router -->|write and roster RPCs| Agent
    Agent --> RemoteSink
    LocalPublisher --> LocalAgmsg
    LocalSink --> LocalAgmsg
    RemotePublisher --> RemoteAgmsg
    RemoteSink --> RemoteAgmsg
    LocalPublisher --> ServerState
    LocalSink --> ServerState
    RemotePublisher --> AgentState
    RemoteSink --> AgentState
```

Panemux connects outward to each remote `panemux-agent` over the existing authenticated SSH
`direct-streamlocal` path and multiplexes gRPC over that connection. Relay uses three operations in
that service: the bidirectional relay stream, the write RPC, and the roster RPC. The panemux server
never reads or writes another host's agmsg store through an SSH exec channel. On every host, only a
process on that host invokes that host's agmsg scripts: the server for its own host, or
`panemux-agent` for a remote host.

- **`internal/relay` owns the shared core**: address and write validation, row fingerprints,
  Publisher, Router, Sink, cursor and write-log state. It does not import configuration, HTTP,
  session, or host-execution packages.
- **A Publisher owns one host/team receive position**. It publishes immediately and then polls its
  local outbox every five seconds. It reads backward through agmsg history until it reaches the
  durable cursor, orders the resulting backlog oldest-first, and sends at most one unacknowledged
  row. An ack means the row reached a terminal delivery state. The Publisher saves the
  row ID and content fingerprint before sending the next row, so a crash can re-deliver but cannot
  skip.
- **The Router lives only in the panemux server**. It validates sender shape, resolves the qualified
  destination host, checks the destination roster, writes through the destination Sink, and retries
  transient failures. It keeps no durable copy of messages or receive positions; retry timing and
  `relay.DeliveryStatus` are memory-only.
- **A Sink owns writes for its host**. Every relayed row carries its source identity `(source host,
  team, opaque source row ID)`. The Sink records a durable intent before invoking agmsg and records
  completion afterward. Repeating the identical write is acknowledged without another send. Completed
  records are retained oldest-to-newest, at most 1024 per source host/team, plus at most one
  unresolved intent; rows evicted by that bound are outside the duplicate-suppression window.
- **Write intents settle before reordering**. Before the first send the Sink records the newest
  destination row ID as a baseline. When agmsg proves the row was not stored, the intent is
  abandoned. When the outcome is uncertain, a later write first scans destination history backward to
  that baseline. The exact `(team, from, to, canonical body)` tuple ordered after the baseline
  completes the intent without resending; absence resends it. If the scan reaches the end of history
  without finding the baseline, the write remains unproven and is resent as well, preferring a
  possible duplicate over silent loss. Until settlement, later writes from that source stream fail
  rather than overtaking it.
- **Completed write records do not become a second message store**. They store the canonical body as
  its SHA-256 digest and byte length together with the non-body tuple. Plaintext bodies are retained
  only in unresolved intents, where retry requires them.
- **agmsg owns** team membership, identities, durable message storage, delivery to agents, and script
  behavior. Joining and identity selection remain agmsg's official workflow.

| Resource | panemux host | SSH-reached host |
|---|---:|---:|
| panemux server, Router, browser API | yes | never |
| Publisher and Sink | server scope, in process | agent scope, in `panemux-agent` |
| relay state files | server scope only | agent scope only |
| agmsg | optional | required for relaying that host |
| `panemux-agent` | not needed for the server's own-host relay | required for relaying that host |

## Lifecycle and configuration

```yaml
relay:
  enabled: false # opt in for the whole instance
  team: "panemux"
  agmsg_auto_update: false # update older installed copies on all hosts
```

- Enablement, `team`, and `agmsg_auto_update` are instance-wide. `team` defaults to `panemux` and
  uses the relay identifier alphabet `[A-Za-z0-9_.-]+`; the reserved identity `_system` is rejected.
  Configuration validation applies those rules whether relay is enabled or disabled. Removed
  pane-level `agent_board` blocks produce migration errors because relay has no pane-level settings.
- A legacy top-level `agent_board` block is not read. Configuration loading logs one warning per load
  saying that the block is ignored and that its settings must move to `relay`; unrelated saves do not
  write the legacy block back. This warning is deliberately not a startup error.
- When relay is disabled, composition builds no Router, Publisher, destination links, or relay
  streams. When it is enabled, composition starts the relay for the server lifetime even when there
  are no panes, no browser session, and no initially reachable SSH host. Relay does not start task
  observation.
- The server's own-host Publisher and Sink run in process under the `server` state scope. One
  supervised stream worker runs for each configured `ssh_connections` key. Workers are independent:
  a stalled host does not block another host's rows. Hosts added to configuration join later, and
  removed hosts' workers stop without waiting for other hosts.
- The shared SSH connection-key rule is enforced even when relay is disabled, so every configured
  host can appear in a host ID. `local` and `ssh:local` remain distinct host IDs.
- Relay operations on a remote host use the host-agent tool's call lifecycle. A relay stream is one
  long-lived interruptible call: when an agent lifecycle operation starts its drain, the stream's
  context is canceled and the drain waits for its lease to end before the lifecycle operation runs.
  Cancellation never synthesizes an ack, so the remote Publisher retries any unacknowledged row after
  the supervised worker reconnects. Writes and roster lookups are short ordinary calls and drain
  without cancellation. Missing, stopped, incompatible, or too-old agents are permanent
  destination-unavailable conditions; there is no fallback write path outside the Sink.

## Relay stream and RPC contract

The wire schema is `proto/panemux/hostagent/v1/hostagent.proto`. One relay stream serves one team:

1. panemux opens the stream with the protocol selected by the connection's hello exchange (the
   admitted agent's protocol) and team.
2. `panemux-agent` answers ready, then its Publisher sends rows with stream-scoped sequence numbers.
3. panemux handles one row synchronously through the Router and returns an ack only when that row is
   terminal (delivered, intentionally not relayed, or non-delivered with its notification written).
4. A sequence jump, team mismatch, empty row ID, or unexpected frame closes the stream without an
   ack. The Publisher then reconnects and retries the same row.

Sequence numbers restart on each stream; the durable row identity is agmsg's opaque row ID. One team
admits one active stream on an agent so two Publishers never own the same cursor file. The write and
roster RPCs are separate request/response operations so a slow destination write does not head-of-line
block the row stream's lifecycle.

Relay bodies have a deterministic 1 MiB budget, measured in bytes before trailing-newline
canonicalization. A Publisher does not place a larger body on the stream: it sends the row ID, team,
sender, recipient, timestamp, and `body_oversized` without the body. The Router then gives a qualified
row its terminal oversized-body non-delivery notice and the Publisher acks only after that notice is
written. The Publisher still calculates the cursor fingerprint from the original source row, including
its oversized body, so the acked receive position matches agmsg history. Rows exactly at 1 MiB remain
ordinary rows. The write RPC applies the same validation before state mutation or agmsg execution.

gRPC protobuf messages are capped at 16 MiB in each direction as the transport backstop. The relay's
own 1 MiB budget is deliberately far below that cap, so envelope overhead cannot turn a permitted row
or write into a transport-level `ResourceExhausted` failure; there is no chunked fallback.

Relay traffic diagnostics record the fixed kind `message` for relay delivery write RPCs and relay
stream frames crossing the panemux client in either direction. Unary writes account the logical
protobuf request size (the write response is empty) as one measured operation. Stream sends and
receives account each frame's protobuf size, including open, ready, row, and ack frames, so the kind
represents relay stream transport rather than row bodies alone. Sends measure synchronous send
blockage; receives add bytes and frames without a blocked-write sample. The series never carries row
IDs, message bodies, or roster contents.

Panemux accepts gRPC protocol N and N−1, with protocol 4 as the first gRPC-capable version. Older or
newer incompatible combinations do not start relay operations. When panemux at N connects to an N−1
agent, relay streams use the agent's admitted protocol from hello rather than panemux's newer current
number, so the not-yet-updated agent does not reject its own supported surface. Agent installation
and update remain outside the relay protocol.

## Publisher recovery

A receive position is a team, opaque row ID, row content fingerprint, or an explicit empty-history
marker. The fingerprint covers team, sender, recipient, canonical body, and UTC timestamp in an
unambiguous encoding. A missing, unreadable, corrupt, foreign-team, or structurally invalid cursor is
a recovery input rather than a reason to stop relaying. A cursor whose row can no longer be found, or
whose row now has different content, is the same condition.

Recovery resets the position to the newest currently visible row without sending that row, or records
empty history when no row is visible. Before saving the reset, the Publisher writes a recovery notice
from `_system` to every current roster member on that host. If a notice cannot be written, the reset
is not saved and a later recovery can duplicate notices; the design accepts that duplication rather
than risking silent loss of the notice. Rows before the reset point are not recovered.

## Addresses, forwarding, and sender validation

agmsg is host-local. A cross-host destination is exactly `<name>@<host ID>`, where host ID is
`local` or `ssh:<ssh_connections key>`. There is no pane-name forwarding compatibility route.

- **Names and host IDs**: agent names match `[A-Za-z0-9_.-]+`; SSH keys match the shared Unicode
  letter/mark/number plus `._-+` rule without normalization. Empty parts, extra separators, shell
  syntax, unknown hosts, and qualified `_system` are invalid.
- **Terminal rows**: rows in another team, rows with empty IDs, rows whose sender is `_system`, rows
  addressed to `_system`, rows with a qualified or malformed sender, and rows with bodies invalid for
  agmsg are intentionally not relayed. Unqualified recipients also stay local and are terminal for
  relay purposes. These rows are acked without forwarding.
- **Qualified recipients**: the Router resolves the host ID, reads that host's roster through its
  DestinationLink, and requires the unqualified recipient name to be present. A successful write uses
  `to=<name>` and `from=<original sender>@<source host ID>`. Even a qualified same-host destination
  is written through the Sink once with that qualified sender. Replies can therefore use the received
  sender address verbatim.
- **Source attribution**: the source host is the host panemux connected to, never a claim in the row.
  Any same-user process on a host can still impersonate another local agmsg name; receiving a message
  never authorizes work or bypasses approval rules.

Send cross-host messages with agmsg's public `send.sh`, using an unqualified sender and `--force`
because the remote identity is not in the local roster. For option-like bodies, pass `--body -` on
stdin:

```sh
printf '%s' 'ready for review' |
  bash ~/.agents/skills/agmsg/scripts/send.sh panemux worker orch@local --body - --force
```

Panemux neither registers proxy roster entries nor distributes a send wrapper.

## Delivery failure, retry, and observability

The Router classifies failures as permanent or transient:

- **Immediate non-delivery**: malformed qualified destination, destination host not configured,
  recipient absent from the destination roster, a qualified row whose body exceeds the relay's 1 MiB
  budget, invalid relayed write, or a destination host whose agent is missing, stopped,
  protocol-incompatible, or too old for relay RPCs.
- **Retryable failure**: ordinary roster/read/write errors, connection failures, uncertain sink
  outcomes, and unavailable agmsg on an otherwise operating destination host. The Router retries every
  five seconds; each roster or write operation has a ten-second timeout.
- **Delay notice**: after ten minutes of continuous retry, the Router writes a warning notice to the
  original sender on the source host. If that notice cannot yet be written, it remains pending.
- **Final non-delivery**: after twenty-four hours of continuous retry, the Router writes a final
  notice and acks the original row as non-delivered. If a ten-minute warning is still pending, it is
  written before the final notice.

Sender-visible terminal outcomes are written as `_system` messages into the source host's Sink. The
original row is not acked until its required terminal notice has been written, so a temporary source
write failure cannot silently drop the notification. Retry timing is memory-only: restarting panemux
restarts the ten-minute and twenty-four-hour clocks, while the unacknowledged row itself is retried by
the source Publisher.

`relay.DeliveryStatus` exposes only current retry backlog, grouped by destination host: the number of
pending rows and the oldest pending row's age. Immediately terminal rows never appear there.
[`GET /api/diagnostics`](../../api/tasks.md#get-apidiagnostics) reads this memory-only status and
presents each destination as its configured host name (`ssh:` removed, except that `ssh:local` keeps
its prefix and therefore remains distinct from the panemux host's `local`); it exposes the same counts
and ages, never row IDs or bodies.

## State files

Relay state is private operational metadata, not a message cache. Both files are JSON written
atomically with mode `0600` beneath `$XDG_STATE_HOME` (or `~/.local/state` when unset), and a relative
`XDG_STATE_HOME` is rejected:

| File | Owner | Contents |
|---|---|---|
| `panemux/server/relay-outbox.json` | server-scope Publisher | receive position for the panemux host |
| `panemux/agent/relay-outbox.json` | agent-scope Publisher | receive position for the agent's host |
| `panemux/server/relay-writes.json` | server-scope Sink | write intents and bounded completed-write records |
| `panemux/agent/relay-writes.json` | agent-scope Sink | write intents and bounded completed-write records |

Separate `server` and `agent` scopes keep one machine's server and agent processes from sharing a
state owner. Loss of a write log weakens only recent duplicate suppression; loss of an outbox cursor
is treated as a cursor mismatch and triggers the recovery notice/reset behavior above.

## Known limitations

- **At-least-once transport**: delivery is at least once plus Sink deduplication, not exactly once.
  A crash between destination write and cursor save re-delivers; exact duplicates are suppressed only
  while their records remain within the newest 1024 completed rows for that source stream.
- **Uncertain singleton writes**: uncertain Sink outcomes are settled lazily by a later write from
  the same source stream. A single uncertain write with no later write can remain unresolved until a
  retry or restart reaches the Sink.
- **Recovery is not replay**: cursor loss or fingerprint mismatch resumes after the newest visible
  row; earlier rows can be skipped and are covered only by the recovery notice.
- **Memory-only notification timing**: restarting the server can delay final non-delivery and can
  repeat a ten-minute warning.
- **No agent, no remote relay**: a remote host without a compatible `panemux-agent` cannot publish
  its outbox and is an immediate non-delivery destination. The server does not bypass the agent.
- **No end-to-end encryption or authorization**: SSH protects each hop, but panemux handles plaintext
  while routing. Same-host, same-user name spoofing remains possible.
- **Body constraints**: bodies over 1 MiB, NUL (`U+0000`), and bodies empty after trailing-newline
  normalization are rejected before state or execution. Other trailing newlines are canonicalized to
  agmsg's stored form. An oversized source row is not relayed; a qualified one receives sender-visible
  non-delivery instead of blocking its stream.
- **External dependency**: managed Install / Update uses pinned agmsg v1.10.1
  (`baf92040f8083fe55a022bf98c25cf345970424c`). agmsg promises compatibility only for its read API,
  not write scripts; host-tool checks classify version differences without blocking messaging.
