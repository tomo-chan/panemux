---
type: Decision
title: "SSH throughput, stalls, and host-side agent decisions"
description: "Root-cause inventory, architecture comparison (current SSH improvements, host-side resident agent over Unix socket vs exec stdio, transport separation, delivery control), and phased plan for issue #538."
---

# SSH throughput, stalls, and host-side agent decisions

## Problem and scale target (2026-12-05, issue #538)

Operators running multiple SSH hosts with 10+ active agents per host and ~10 visible terminal panes
experience high client CPU/battery usage, periodic UI freezes, and terminal input stalls on slow or
lossy links.

Code audit identified four structural bottlenecks before any new layer was added:

1. **Unbounded auxiliary SSH exec calls and browser connection exhaustion**:
   `GET /api/sessions/{id}/git-info` ran per-pane 10 s polls backed by `SSHSession` /
   `TmuxSSHSession` exec calls without context timeouts. A half-open SSH link hung handlers until
   TCP keepalive expiry, exhausting the browser's 6-connection HTTP/1.1 pool and freezing unrelated
   menus and APIs.
2. **Duplicate Git/PR caches and synchronous expiry recomputation**:
   `internal/api/handler.go` (`gitInfoCacheBySession`) and `internal/api/tasks.go` (`taskGitCache`)
   maintained two independent 30 s caches that both blocked HTTP callers on TTL expiry and did not
   coalesce concurrent refreshes.
3. **Uncontrolled `CommandConn` concurrency and reactive-only keepalive**:
   Multiple background pollers (`tasks`, `taskevents`, `board.Relay`, `hosttools`) shared one
   `CommandConn` without a session-slot semaphore (risking OpenSSH's default `MaxSessions=10`
   rejections) and without proactive keepalive to drop dead transports early.
4. **Triple backend polling and O(N) frontend polling**:
   `tasks.Service.Collect`, `taskevents.Publisher`, and `bootstrapWatcher` independently polled
   `ps`/`tmux` on the same hosts, while `useGitInfo` and `useBoardStatus` multiplied HTTP requests
   linearly with visible panes and panels.

## Architecture comparison

| Criterion | A. Current SSH exec hardening only | B1. Host-side agent (exec stdin/stdout RPC) | B2. Host-side resident agent (user Unix socket + SSH tunnel) | C. Full PTY emulation inside host agent |
|---|---|---|---|---|
| **UI stall resistance** | High on healthy links; still pays per-poll exec overhead on slow links | High; single long-lived channel eliminates repeated shell startup | Highest; shared host cache + incremental diff push + instant reconnect | Highest, but duplicates `tmux` |
| **SSH traffic & host load** | Moderate (still periodic full snapshots) | Low (incremental events per connection) | Lowest (shared across sessions/reconnects per user) | Lowest, highest host complexity |
| **OS & privilege** | Any POSIX + SSH, zero install | Linux/macOS Go binary in `~/.local/lib/panemux/`, user-only | Linux/macOS Go binary in `~/.local/lib/panemux/`, user-only, `0600` Unix socket | Same, plus PTY/VT state machine |
| **Open ports / services** | None | None | None (on-demand self-daemon + idle exit; no `systemd`/`launchd`) | None |
| **Install / update / fallback** | N/A | Managed via `internal/hosttools` + SHA256 `checksums.txt`; fallback to A | Same as B1 | Same, higher version-skew risk |
| **DRY / YAGNI fit** | Good foundation | Simple, loses cross-reconnect state | Best balance: reuses local `internal/tasks` & `internal/session` logic | Rejected (YAGNI: `tmux` already holds PTY state) |

## Chosen direction and phased rollout

We adopt **B2 (resident Go host-side agent over a mode-`0600` per-user Unix socket, reached through
an SSH tunnel, with automatic fallback to hardened SSH exec)** in three cohesive phases so existing
duplication is removed *before* adding the agent:

1. **Phase 1 (this change — fallback safety net & cache unification)**:
   - Unify `gitInfoCache` and `taskGitCache` onto a single generic `swrCache` (stale-while-revalidate
     + singleflight + in-flight invalidation guard), eliminating blocking refreshes and duplicate cache
     plumbing in `internal/api`.
   - Bound all auxiliary `SSHSession` / `TmuxSSHSession` / shell / directory exec calls via shared
     `runSSHClientOutput` + `sshExecTimeout` (5 s).
   - Add `CommandConn` per-connection concurrency limiting (`commandMaxSessions = 6`, below OpenSSH's
     default 10) and proactive keepalive (15 s interval / 5 s timeout) to drop dead links early.
2. **Phase 2 (single host observer & frontend poll consolidation)**:
   - The existing `taskevents.Publisher` owns one loop per host: lightweight live collection for
     events and Board, and full collection on REST demand. Board without browser subscribers
     observes only configured pane hosts and consumes process matches from that collection rather
     than pane SSH detection. Keep optional presence checks outside publication and join workers on shutdown.
   - Run relay hosts independently across ticks under existing operation deadlines and command
     slots; skip remaining sends to a timed-out destination within the source pass.
   - Extend `GET /api/sessions` with repeated optional `git_info` selections and optional row metadata.
     Preserve JSON, Zod, generated contract fixtures, and the individual manual-refresh endpoint.
     Cold and stale overview lookups never wait for SSH; use Phase 1 SWR singleflight.
   - Share frontend overview and token-scoped Board polling, and one native visibility listener.
     Hidden/background panes do not request periodic metadata. No host-agent transport or terminal
     backpressure is introduced in this phase.
3. **Phase 3 (host-side resident agent `internal/hostagent` + `cmd/panemux-agent` + terminal delivery control)**:
   - Ship a lightweight Go binary (`cmd/panemux-agent`) reusing local `internal/tasks` and
     `internal/session` logic, managed through `internal/hosttools` (GitHub Releases + `checksums.txt`
     SHA256 verification, local cross-build cache in dev, explicit install/update/stop/remove, and
     transparent fallback to Phase 1's SSH exec path on hosts where installation is unavailable).
   - Add WebSocket output backpressure (prioritizing interactive input and `Ctrl-C`, preventing
     blind replay of unconfirmed input after disconnect) and background-pane delivery throttling.

## Phase 3B: attach generations and bounded delivery (issue #592)

The agreed terminal delivery branch is independent of host-agent deployment. Preserve the browser
socket and tmux job while replacing the attach client on resynchronization. A fresh client's mode
caches cause a complete initial redraw; refreshing an existing client cannot guarantee mode
retransmission. tmux 3.2+ is mandatory, with client-local `sync` explicitly enabled. Its initial
synchronized-update pair identifies this generation's redraw even though DEC 2026 has no request
ID. Both the DCS (3.2/3.3) and CSI forms are recognized. Missing completion is bounded in time
rather than leaving browser input suppressed.

Issue #607 changed what a missed deadline does. Closing the WebSocket for the reconnect policy
looped on slow SSH links: every reconnect opened a new attach whose channel setup and redraw again
outlasted the 5-second deadline, so the view received no output while typed keys and tmux wheel
scrolls went unechoed. A missed deadline now replays the old attach's recorded output: the last
installed redraw, kept apart from the 256 KiB output window, then the window. Raising the deadline
was rejected because the observed latency reached tens of seconds, and no fixed bound covers that.

On such a link the attach is never replaced, so the window soon overflows. The browser's replay
reset (RIS) would then drop the alternate screen and mouse tracking, and wheel scrolls would stop
reaching tmux, the original symptom. The window therefore folds the DEC private and keypad modes
that evicted output changed and replays their final state ahead of the retained bytes. This is a
lexer for those sequences only, not a VT emulator; other evicted state is accepted as lost, and
the view is misdrawn until tmux's next full redraw. The lexer bounds a sequence's parameters and
runs only for tmux histories, so output from a plain session cannot grow its memory.
A failure also defers new attaches for 60 seconds, because paying the 5-second deadline and an
unused SSH channel on every resume was unacceptable for daily use on a slow link.

This keeps tmux as the sole terminal-state owner and rejects duplicate VT emulation. Plain
`local` / `ssh` sessions retain a trimmed 256 KiB recent-history replay with no claim of complete
state restoration. Independent input reading, bounded/coalesced output and hidden-view pause/resume
limit frontend work without changing process ownership or retransmitting unconfirmed keystrokes.

## Phase 3A transport and lifecycle (2026-12-08, issue #583)

Use one per-user Unix-socket system and OpenSSH direct-streamlocal channels only. Reject a second
stdio bridge and any special `/tmp` fallback: streamlocal policy restrictions, unsafe/overlong paths
and protocol mismatch safely retain the Phase 1/2 exec path and expose the reason in host tools.
Use complete existing JSON observations on change, rather than inventing a patch language. Reuse
local tasks/session collectors once per live/full lane across subscribers, rendering host-qualified
identities from the shared collection. Keep live and full deadlines independent so a full scan
cannot suspend lightweight observation (issue #415).

On-demand self-daemonization and five-minute idle shutdown avoid a service manager and root
privileges. Explicit host-tool installation uses matching release assets and SHA256 checksums;
development cross-builds use the source root. Agent-only stop/remove controls avoid imposing a
process lifecycle on agmsg or Codex-hook adapters. Per-RPC ping deadlines remain mandatory even
while the SSH transport is active (issue #400); input execution retains Issue #537's fixed script,
stdin and diagnostic boundary. Phase 3B terminal delivery remains independent of these choices.

### R1 operational corrections (2026-12-08)

Use a dedicated private cache subdirectory alongside the browser-shim cache. A competing daemon
launcher uses a distinct temporary-failure exit code and waits for the winning socket instead of
reporting startup failure. Separate startup, streamlocal, greeting, ping and initial-snapshot
budgets; preserve a pending subscription so expensive first collection can complete. Protocol 2
uses the greeting clock for correction and pong's successful collection time for freshness.

Remember absence across lanes until explicit Install/Enable. Keep Enable separate from acquisition,
change stopped state only after successful Stop, and retain best-effort shutdown warnings during
update/removal. Retire failed transfers as non-executable `.old` files rather than leaving active
installation temporaries. Register new packages and routes in the existing coverage and API gates;
no gate is relaxed.

### R2 observation consistency (2026-12-08)

Keep pong freshness local to each subscription's last processed observation, including an
unchanged observation that needs no payload. A lane's newer pending state cannot advance the
clock of an older delivered snapshot. Let a successful version check clear remembered absence
after external installation, while retaining explicit Stop state. Regression tests exercise both
transitions and the protocol, timeout, size and idle boundaries reported by mutation testing.

### R3 mutation execution (2026-12-09)

Keep the binary entry point in `cmd/panemux-agent` limited to forwarding its release version and
exit status. CLI dispatch and lifecycle budgets belong to `internal/hostagent`, beside the daemon.
Gremlins v0.6.0 resolves mutation test packages using directory/package-name suffixes; when this
layout was chosen, a nested `package main` fell back to the module root and could report survivors
without running CLI tests. The shared package still keeps those mutations exercising the same tests
as the daemon, independently of where either command's entry point lives, without changing the
mutation runner or adding exemptions.

Freshness tests cover absent and older timestamps, and development-root failures preserve their
original cause. Collector tests cancel their parent context during cleanup independently of
unsubscribe behavior, so a broken unsubscribe fails an assertion instead of hanging teardown.
Validate the default interval before advancing a synthetic clock to avoid an endless zero-delay
collector under mutation.

## Host-agent transport moves to gRPC (2026-12-31)

The Phase 3A transport's operation set was already RPC-shaped — Hello, Subscribe, Ping and Stop —
but panemux owned its framing and type evolution through JSON Lines. The resident agent now uses a
protobuf schema and gRPC inside the same private Unix socket / SSH direct-streamlocal boundary.
This supersedes the earlier JSON encoding choice, not the socket trust boundary, complete-snapshot
model, fallback behavior, lifecycle or application-ping requirement. gRPC gives the wire surface a
typed schema, multiplexed streams, context deadlines/cancellation and keepalives without keeping a
second framing implementation; the `.proto` file is the schema's source of truth and the generated
Go bindings are committed so users do not need protoc.

Protocol admission is deliberately not numeric adjacency alone. Panemux accepts gRPC agent protocol
N and N-1, but never below `firstGRPCProtocol = 4`. The floor is 4 because PR #672 used 3 for
JSON Lines and no gRPC protocol 3 ever shipped. With the first gRPC release N=4, only
protocol 4 is a gRPC peer. Protocol 2 is the one-release transition case: panemux does not try to
start it for gRPC, keeps observing through the pre-existing SSH exec collector, and reports the
agent as outdated. Apart from protocol 2's explicit fallback, versions outside that admission
window — including 1, 3, older versions and agents newer than panemux — are incompatible. Retaining a JSON Lines implementation only for protocol 2 would require another
removal PR and would not make the daemon itself speak gRPC; the exec collector is the smaller
transition compatibility surface.
