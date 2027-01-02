---
type: Guide
title: "Architecture"
description: "System structure, component ownership, data flow, and trust boundaries."
---

# Architecture

This guide is the concise map of the current system. It identifies component ownership and the
boundaries a change must preserve. Runtime contracts live in [Backend specifications](backend/index.md),
security requirements in [Security overview](security/overview.md), and historical rationale in the
[Decision log](decisions/index.md).

## System structure

Panemux is one Go process with an embedded React application. The Go side owns configuration,
processes, remote connections, persistence, HTTP APIs, and WebSocket transport. The browser owns
layout rendering, terminal emulation, interaction state, and presentation.

```text
                         Go process
  config ---------------------------------------------------+
    |                                                       |
    v                                                       v
  startup -> session manager -> PTY / SSH / tmux       embedded SPA
                 |                                         |
                 +------ REST + WebSocket server -----------+
                                      |
                                      v
                                browser frontend
```

## Backend component map

| Component | Current responsibility |
|---|---|
| `cmd/panemux` | Parse options, load config, construct dependencies, start sessions and optional subsystems, serve, and shut down. |
| `frontend` (Go embed package) | Embed the built SPA and preview assets for the command package; it owns no runtime decisions. |
| `internal/config` | Load, normalize, validate, and persist YAML. `Data` is the serializable domain model; `Config` adds file and lookup context. |
| `internal/agent` | Register every coding agent panemux knows: its stable ID, display name, aliases, the process rules that detect it, and the capabilities it declares. The registry derives its definitions from the `ports.AgentRegistration` values the driver composition in `internal/adapters/drivers` lists explicitly; it consumes the list through `internal/ports` and neither imports nor enumerates the vendor driver packages itself. It declares; the driver packages implement. See [Agent registry](backend/agent-registry.md). |
| `internal/session` | Provide one lifecycle interface for local PTY, SSH, local tmux, and tmux-over-SSH sessions. Optional capability interfaces expose CWD, Git context, port forwarding, and active working-directory observation only where supported. It gathers neutral process/host snapshots and implements the generic `ports.WorkdirHost` over local and SSH hosts, owning transport, quoting, read caching and evidence access without interpreting agent commands, session files, browser-open policy, or preview policy. `CommandConn` is an SSH connection for short non-interactive commands, dialed with the same dialer panes use. |
| `internal/host`, `internal/hostexec` | Define host identity, the shared SSH connection-key rule and fixed-script execution, including a separate arbitrary stdin stream and local split stdout/stderr capture; own local and shared per-host SSH adapters, lazy dialing, cooldown and reconnect. |
| `internal/hosttools` | Manage tool status, installation, per-host Codex hook and global tool automatic-update settings and background checks; define the `Tool` port (`Check` / `Install`), optional update-only intent and adapter prerequisites, and shared status. Coordinate per-tool/host call admission, update notification and draining. Consume successful task-collection and persisted host-addition notifications and own cancellation and joining of tool checks. |
| `internal/codexhook` | Implement the tool port using the shared host execution port; own the embedded permission hook, fixed check/install scripts and hooks.json parsing. |
| `internal/hostagent` | Implement the resident host agent's command lifecycle, local socket security, protobuf/gRPC protocol, server/client behavior, shared live and full observation fanout, relay stream/write/roster operations, release source, and tool installation. `proto/panemux/hostagent/v1/hostagent.proto` is the wire schema; committed `internal/hostagent/hostagentpb` code is generated from it. `cli.go` is panemux-agent's composition root; the remaining files are runtime machinery. |
| `internal/domain/agent` | Decide every agent session's state: the six states, the evidence a vendor driver reads them from, `Reduce` (the one order of trust between state file, hook and process, and which waits marked `Input given` end), the wait signature, the session ID format (`Key.ID`), and which session claims labels held for a task started without a session ID (`ClaimLabels`). Pure; `depguard` keeps its non-test files to the standard library. See [How a state is decided](backend/tasks/collection.md#how-a-state-is-decided). |
| `internal/domain/events` | Own the event stream's domain model and shared observation lifecycle: run each needed host on its own cycle through the injected source, keep what was last observed, publish each difference as an ordered event numbered by `epoch` and `seq`, assign unsigned waits their `wait_id`, and fan events out to subscribers without waiting on any one of them. Its non-test files import only the standard library and `internal/domain/agent`; it decides nothing about notifications, panes, or transport. |
| `internal/ports` | Define the plain values and capability interfaces between the application core and one coding agent's driver, host execution, or persistence adapter: host observations, sessions, log versions, diagnostics, launch/resume driver commands, launch execution and host membership, resume-state lookup, interactive-agent process rules, pane working-directory host/resolver and active-observation ports, pane environment customization, summary sources and runners, cross-agent transcript and summary contracts, task record/summary storage values, and the panemux host's workspace directory-read, Git, pull-request and editor tool boundary. It imports only the standard library and `internal/domain/agent`. |
| `internal/diagnostics` | Implement the memory-only diagnostics store behind `ports.Diagnostics`: aggregate process-lifetime collection/propagation latency series, fixed per-kind traffic counters and write-blocking series, fixed task-conflict counters, and relay-backlog samples, and return sorted copies for the API. It stores no content-bearing value and imports only the standard library and `internal/ports`. |
| `internal/app` | Own application use cases. For the task dashboard it turns parsed host observations into tasks, owns task identity/state/location derivation, availability and action semantics, answered input waits, summary planning/scheduling and persistence orchestration, launch/resume, and the deferred-label handoff. Launch composition validates every value that crosses into the fixed host script and serializes resumes. Its non-test files import only the standard library, `internal/domain`, and `internal/ports`; adapters and `internal/api` are composition consumers, not dependencies. |
| `internal/adapters/drivers` | Compose the coding-agent drivers panemux ships: list every driver's `ports.AgentRegistration` explicitly in matching order, with the fixture agent's registration added only in a `panemux_fixture_agent` build. Init-time self-registration is deliberately not used, so registration order and the build tag stay visible at the composition point. `scripts/vendorlint` inventories production vendor identifiers outside these packages, permits vendor-driver imports inside a driver only for that same vendor, reserves cross-vendor imports for the catalog composition files, and rejects every vendor-driver import outside these packages without exceptions. |
| `internal/adapters/drivers/claude` | Implement Claude Code's collection, launch, resume, working-directory and summary capabilities behind `internal/ports`. The driver owns Claude's registration and process-detection predicates, the `~/.claude/sessions` parser, transcript working-directory resolution, collection fragments and parsers, command fragments, transcript reader and summary CLI invocation; it never imports `internal/app`. |
| `internal/adapters/drivers/codex` | Implement Codex's collection, launch, resume, working-directory and summary capabilities behind `internal/ports`. The driver owns Codex's registration and process-detection predicates, rollout working-directory resolution, collection fragments and parsers, permission-record reading, command fragments, transcript reader and summary CLI invocation; it never imports `internal/app`. |
| `internal/adapters/drivers/devin` | Implement Devin CLI's collection, launch, resume, working-directory and summary capabilities behind `internal/ports`. The driver owns Devin's registration and process-detection predicates, session-lock and database working-directory resolution, collection fragments and parsers, command fragments, transcript reader and summary CLI invocation; it never imports `internal/app`. |
| `internal/adapters/drivers/fixture` | Implement the test-only fixture agent behind `internal/ports`, compiled only with the `panemux-fixture-agent` build tag. The driver owns its registration and process-detection predicates, collection fragments and parsers, launch fragment and summary CLI invocation; it never imports `internal/app`. See [the fixture agent's tagged build](engineering/quality-gates.md#the-fixture-agents-tagged-build). |
| `internal/adapters/paneagents` | Interpret one pane's neutral active-workdir observation behind `ports.ActiveWorkdirResolver`: apply the composed interactive-agent matcher, choose the newest matching descendant process, dispatch the matching registration's `ports.WorkdirResolver`, and apply the generic descendant-CWD fallback. It owns no vendor file format and imports no terminal-session, registry, or transport package. |
| `internal/adapters/store` | Implement the task record and summary persistence ports in `internal/ports`. The adapter owns the files' JSON validation and canonical writing, mtime-and-size reloading, atomic symlink-following writes, bad-file quarantine and preservation of entries the current build cannot serve. It imports neither `internal/app` nor the agent registry; entry-side composition injects the registered-agent record policy, and the task application supplies source-specific summary validation when loading. |
| `internal/adapters/hostlink` | Implement the host-observation and launch-execution ports in `internal/ports`: compose the fixed live/full collection scripts from agent registrations, run collection and already-composed launch scripts through shared host execution, read their line protocols, and own the asynchronous agent-CLI probe cache. The adapter contains no vendor-specific collection or launch logic and imports neither `internal/app` nor the vendor driver packages. |
| `internal/adapters/localtools` | Implement the panemux host's workspace tools port in `internal/ports`. The adapter owns host-local workspace directory reads, local `git` metadata inspection, `gh` pull-request lookup, and VS Code binary discovery/launch with discrete argv and no shell interpretation. |
| `internal/api` | Implement REST handlers in per-resource files and mount the route set. It is the single source of truth for API registration. Task handlers call the application service and translate its values and errors to the established wire contract. Workspace Git, pull-request and editor actions use the injected `ports.LocalWorkspaceTools` implementation; non-test API files cannot import adapters, `os`, `syscall`, or `os/exec`. `depguard` allows the application, domain, ports and the not-yet-separated HTTP-adjacent packages, and forbids adapters, the registry catalog and any revived task compatibility package. |
| `internal/ws` | Bridge session bytes and control messages to terminal WebSockets (`/ws/terminal/{sessionID}`, with `/ws/{sessionID}` as its compatibility alias) and serve the task event stream (`/ws/events`, with `/ws/tasks/events` as its compatibility alias). |
| `internal/requestsecurity` | Guard every API and WebSocket before side effects using browser Origin, Referer and Fetch Metadata evidence. |
| `internal/server` | Compose middleware, API routes, WebSocket routes, static assets, and SPA fallback into the production router. It is also the server-side composition root for the task application and workspace tools: the shared host execution adapter, hostlink observer and Git inspector, launch executor, local workspace tools adapter, record/summary stores, registry registrations and the circular resume/invalidation link are wired there before requests are served. |
| `internal/preview` | Resolve a clicked HTML or Markdown path (relative against the session's working directories, or explicit absolute, `~/…`, and escaping `../` paths outside them, while still refusing escaping symlinks placed inside a working directory), register the file under a random token for the server's lifetime (`Registry.OpenFound`, restricting files directly under `/`, home, or `/tmp` to single-file serving), and serve it sandboxed in an opaque origin, rendering Markdown and enabling the bundled Mermaid runtime only for diagram documents. For an SSH session the same is done on the host over SFTP (`Remote`, `ResolveRemote`, `Registry.OpenRemoteFound`, expanding `~/…` via SFTP `Getwd()`) through a preview-owned connection that uses the terminal layer's exported SSH dialing seam, and a clicked localhost URL of the host is relayed to a port of its own on `127.0.0.1` (`Relays`). `internal/preview/urlopen` owns the browser-open shim installed through the pane environment port. |
| `internal/portforward` | Maintain short-lived loopback listeners that forward callback traffic through a session's SSH connection. |
| `internal/relay` | Implement the cross-host messaging core both binaries embed: qualified-address and write validation, row fingerprints, Publisher, Router, Sink, receive-position state, and idempotent write-log state. It keeps no UI projection or message-history cache. |
| `internal/agmsg` | Adapt the operator-installed agmsg scripts on the process's own host for relay reads, roster lookups, and writes, and implement the pinned-source tool adapter (cache, archive transfer, installer and prerequisites). |
| `internal/homedir`, `internal/cachedir` | Centralize OS directory lookups and provide scoped test substitutions. |
| `internal/fileops` | Centralize atomic persistent writes and injectable filesystem operations. |

## Go dependency boundaries

`depguard` keeps the inward dependency direction of the domain, ports, application, adapter, and
transport packages in non-test Go files:

- `internal/domain` imports only the standard library and `internal/domain/agent`; it knows no
  panemux package outside the domain.
- `internal/ports` imports only the standard library and `internal/domain`.
- `internal/app` imports only the standard library, `internal/domain`, and `internal/ports`.
- `internal/diagnostics` imports only the standard library and `internal/ports`; composition
  injects it into the API and observation seams, so the store never learns transports or adapters.
- `internal/adapters` implements ports over lower-level machinery and never imports the HTTP or
  WebSocket entry packages `internal/api`, `internal/ws`, or `internal/server`, including their
  subpackages. Package-specific boundary tests continue to cover narrower adapter rules, such as
  the prohibition on importing `internal/app`.
- `internal/api` is a transport entry and may use the application, domain, ports, and the
  documented not-yet-separated HTTP-adjacent packages; adapters, the registry catalog, direct
  filesystem/process capabilities (`os` and `syscall`), and any revived task compatibility
  package stay behind server composition and ports.
- `internal/hostagent` is the resident host agent's runtime machinery, except that
  `internal/hostagent/cli.go` is panemux-agent's composition root. Runtime files may use only
  domain/registry vocabulary, host execution machinery, relay core types, ports, and the
  gRPC/protobuf wire packages; `cli.go` alone may assemble the task application, hostlink adapter,
  local agmsg transport, session validation, and ports needed to serve observations and relay.
- `internal/relay` is the cross-host messaging core embedded by both binaries. Production files
  there may use the standard library, host identity validation (`internal/host`), and low-level
  path/file helpers (`internal/fileops`, `internal/homedir`); they may not import configuration,
  sessions, execution pools, transports, ports, or the agent registry. `internal/agmsg` is the local
  script adapter and managed-install tool. It may use host connectivity (`internal/host`,
  `internal/hostexec`, `internal/hosttools`), low-level path/file helpers (`internal/cachedir`), and
  `internal/relay`.

## Frontend component map

| Component | Current responsibility |
|---|---|
| React application shell | Load initial state, render workspace navigation and overlays, and coordinate top-level actions. |
| `useLayout` | Own the normalized recursive layout tree, optimistic edits, and persistence requests. |
| `TerminalPane` and `useTerminal` | Own xterm.js setup, fitting, addons, pane input, replay sequencing and suppression, pending terminal messages, and terminal lifecycle. |
| `useWebSocket` | Own the pane connection, reconnect behavior, send-if-open transport, and validation of structured text control frames. |
| `PreviewSplit` and `usePreview` | Split a workspace pane's or the Type in pane popup's body into the terminal and a preview of a clicked HTML or Markdown path (`utils/preview`) or a localhost URL, own the divider and its per-pane / per-task ratio, and hide the preview when the terminal disconnects. |
| `usePaneUrlOpen` | Own one URL-opening path for printed links, OSC 8 links and browser-shim requests, with approval, callback forwarding and preview behavior defined in [Opening URLs from a pane](backend/workspace/preview-and-urls.md#clicked-links). |
| task event store (`useTaskEvents`, `utils/taskEvents`) | Hold one `/ws/events` connection per tab and the tasks and hosts it reports, validated and in `seq` order; reconnect from a fresh snapshot on any gap or close, 2 to 30 seconds apart with no limit. |
| attention and notifications (`App`, `utils/taskEvents`) | Project the task event store and visibility changes into pane/workspace indicators, browser notifications and the task dashboard's state column, matching tasks to panes with `utils/taskBoard` and recording the `wait_id`s each tab notified, and those whose attention a person cleared, in its session storage. |
| `TaskDashboard` and `useTasks` | Own dashboard collection/presentation, records, launch/resume dialogs, pane matching, temporary task and host terminals, destination selection, and host tool actions. Shared terminal components use `useTerminal`; task reconnect recreates the attach. See [Task navigation](backend/tasks/lifecycle.md#task-navigation-and-temporary-terminals), [task API](api/tasks.md), and [host tools](backend/relay/agmsg.md#host-tool-coordination-and-agmsg-management). |
| Preview Mermaid runtime | A separate classic bundle draws fenced Mermaid blocks inside the preview’s opaque origin, retains source and per-block errors, and sanitizes final SVG after Mermaid measures a temporary drawing in that same preview origin. It is embedded with frontend assets and served by content hash, independently of the dashboard bundle. |
| Zod schemas | Runtime-validate structured success payloads and control frames for which schemas are defined. Generated TypeScript types derive from these schemas. |

## State and ownership

- The YAML config is the durable source for workspace layout and connection settings.
- The session manager owns live terminal sessions and replay buffers; the browser does not own
  process lifetime.
- Each terminal pane owns one browser-side terminal instance and WebSocket lifecycle.
- App owns dashboard search/filter, view and sort state across workspace switches and restores
  Group, Cards/Table and column sorting from versioned, Zod-validated browser preferences.
  TaskDashboard owns selection, details and temporary terminal attachments across list switches;
  cards keep their existing order and each list retains its own scroll position. Storage failure falls back to defaults or in-memory state.
  Shared list filtering includes Show done before grouping and attention reporting. Pure row-sort
  utilities share elapsed-time semantics with display and never mutate collection or group order.
- The backend resolves live Git/PR context from the active pane work directory and caches the
  result for the behavior-defined interval.
- The API handler owns the shared `internal/hostexec` pool for its process-service lifetime; closing
  or replacing the task consumer does not close an injected pool. The pool owns one command
  connection per SSH host, shared by task observation, host tools, and relay host-agent channels,
  and separate from pane sessions. The launch application's pending-label handoff keeps the labels of tasks
  whose agents choose their own session IDs, started but not yet collected (in memory). On the panemux host, the store adapter
  persists the done and label records a person set (`~/.config/panemux/tasks.json`) and, while
  summaries are enabled, the task summaries (`~/.config/panemux/task-summaries.json`, kept 30 days
  after a task was last listed); everything else is read from the agents' own files on every host
  again at each collection. The pane a task belongs to is derived in the browser from
  the current workspaces.
- The task event stream's last observation, `epoch`, `seq` and unsigned wait IDs are in memory and
  last until the server restarts. Which waits a tab has already notified is in that tab's
  session storage; the server keeps no per-viewer state.
- Relay keeps no message-history or status projection. Its receive positions and write logs use
  dedicated private state files, as do the task dashboard's done and label records and summaries.
- Host tool management owns Codex hook settings in `~/.config/panemux/codex-hook.json` and the
  per-process automatic-update outcomes. It shares the handler-owned execution pool and closes
  its background checks before that pool closes. Task collection reports success through a generic
  callback and has no tool installation or automatic-update state.
- Structured success payloads and control frames with declared schemas are parsed through Zod.
  Terminal binary frames and some API error bodies use separate handling paths.

## Main flows

### Terminal flow

Browser keystrokes travel over the pane WebSocket to the session. Session output returns as binary
frames and is written to xterm.js. Resize messages update both the terminal emulator and underlying
PTY or remote terminal dimensions.

### Configuration flow

Startup loads and normalizes YAML into `config.Data`, adds runtime file context in `config.Config`,
and validates cross-references before sessions start. Browser layout/workspace mutations go through
REST handlers and are persisted atomically when a save path is available.

### Relay flow

Agents send and receive through their own agmsg memberships. When relay is enabled, the panemux
server runs its Router for the server lifetime — with or without panes or a browser. A Publisher in
the server reads the panemux host's agmsg outbox; each remote `panemux-agent` runs the same
Publisher and Sink for its own host and connects to the server through the relay stream, write, and
roster RPCs. The Router validates rows, forwards only qualified host recipients, and persists no
messages or receive positions. The browser has no relay route; it reads only `relay_enabled` from
`GET /api/session`. Only a process on the destination or source host invokes that host's agmsg
scripts. Full detail is in [relay architecture](backend/relay/relay.md#architecture-and-ownership).

Relay enablement is instance-wide. It accepts valid unqualified agmsg names on their source hosts
without pane prerequisites, rejects qualified senders, and routes only `<name>@<host ID>` recipients
whose names appear in the destination roster. The relay has no UI, no REST surface, and no
participation projection: it runs in the server whether or not a browser is open, and the
dashboard's only relay control is agmsg in the host menu ([Relay UI](ui/relay.md)). The agmsg
installation location is fixed per host. Host tool management coordinates manual Install / Update
and instance-wide automatic updates. Automatic checks run at startup, opt-in and persisted host
addition, with retained results and manual retry.

### Task dashboard flow

The visible dashboard reads the host snapshots owned by `internal/domain/events`, collected through
`internal/app` and the handler-owned host execution pool. The API enriches each snapshot with repository metadata, records and enabled summaries; the
browser matches tasks to panes. Launch/resume requests reach the launcher `internal/server` composes into
`internal/app`: the application validates input, composes the fixed script, reads the
fresh state a resume needs through the application service, and invalidates the host observation.
`internal/adapters/hostlink` executes the script through the shared host boundary. Temporary task/host terminals reuse
that host boundary but have separate lifecycle contracts. See [Tasks backend](backend/tasks/index.md),
[task API](api/tasks.md), and [adapter contracts](backend/agent-registry.md#capability-adapters).

### Task event flow

While event subscribers or REST readers need observations,
`internal/domain/events` observes hosts with lightweight live collection, each host 5 seconds after its
previous observation finished, and
publishes the difference from what it last observed: tasks added, changed and removed, and hosts'
statuses, each numbered by `seq` within the server's `epoch`. A new subscriber first gets a snapshot.
A host that fails publishes only its status; its tasks stay as last observed. Observation stops
when no consumer needs the host, keeping the event model. Messaging no longer keeps observation
active. REST requests full collection through the same host loop. The server publishes every state change, and a `touch` frame for every change made or learned
outside task observation (records, summaries, and pane sessions), and decides
nothing about it: each tab's store feeds the task dashboard's states, the pane and workspace
attention and the browser notifications, and the tab matches tasks to panes itself. Full behavior is
in [Task events](backend/tasks/events.md).

```text
 hosts ──live/full script──▶ internal/adapters/hostlink ──▶ internal/app ──▶ internal/domain/events ──▶ /ws/events
                                               (model, diff, seq,        │ one per tab
                                                fan-out)                 ▼
                                                     task event store ──▶ dashboard states
                                                                      ├─▶ pane / workspace attention
                                                                      └─▶ browser notifications
```

### URL-open flow

Pane-side URL detection or the browser shim reports a URL to panemux. Ordinary URLs open in the
browser. Eligible loopback callback URLs may create a temporary local listener backed by SSH
`direct-tcpip`. Full behavior and constraints are in [Opening URLs from a pane](backend/workspace/preview-and-urls.md#opening-urls-from-a-pane)
and [URL-open security](security/preview-and-urls.md#opening-urls-from-a-pane).

New `ssh_tmux` sessions on tmux 3.3 or newer receive shim settings through session-local `-e`
operands, with a fixed initial-pane bootstrap for PATH and the configured shell/command. Their shim
uses pane-local tmux passthrough to deliver the same OSC event as an ordinary
SSH pane; existing sessions and the tmux server's environment are not reconfigured.

### Preview flow

`internal/preview` resolves relative HTML/Markdown paths against the session's working directories
and agent worktrees, and explicit outside paths (absolute, `~/…`, or escaping `../`) from the
canonical file's parent directory (or single-file only directly under `/`, home, or `/tmp`), while
refusing escaping symlinks inside working directories. `PreviewSplit` frames the returned token URL
beside the terminal. Localhost URLs use the same opener and split; SSH-host URLs use dedicated
loopback relay ports.

Remote files use a preview-owned SSH connection per pane connection target, dialed with the pane's
connection settings, and read only through SFTP. Relays use that connection's direct-tcpip channels.
Their lifetime is independent of terminal sessions. See [Split preview](backend/workspace/preview-and-urls.md#split-preview) and
[preview security](security/preview-and-urls.md).

## Trust boundaries

- Every `/api` and `/ws` route except the login-code exchange requires the instance token
  ([authentication](security/auth.md#every-api-and-websocket-requires-the-token)). A browser
  receives it once through a one-time login URL and keeps it in its origin's storage. It is a
  single-user credential, not a multi-user surface; non-loopback use also requires transport
  encryption.
- Every API and WebSocket uses the [shared browser request guard](security/auth.md#shared-browser-request-guard)
  before handler side effects. Another loopback port is refused; browser requests without Origin
  require a matching Referer and consistent Fetch Metadata. CLI requests without browser headers
  remain supported. CORS and development proxies use this same authority boundary.
- User-controlled values never select an arbitrary executable. Shell paths, tmux names, remote
  paths, and subprocess operands follow the per-sink rules in [Security overview](security/overview.md).
- Optional `panemux-agent` runs local observation collectors on a host, using a private per-user
  Unix socket. Panemux reaches it directly when local or through SSH streamlocal when remote,
  multiplexing the observation and relay gRPC service over one socket connection per host. Observation
  falls back to exec on failure; relay delivery does not.
  It owns no terminal or agent process. Task observation and host tools share a per-host command connection through `internal/host` and `internal/hostexec`, running trusted fixed scripts
  with variable values in positional arguments. Relay uses the host-agent channel on that SSH
  connection for its gRPC operations rather than remote agmsg exec calls. Terminal panes keep their own SSH sessions. The
  split preview keeps its own SSH connection per host too, and runs no command over it: it reads files
  over SFTP and opens direct-tcpip channels to the host's loopback.
- Previewed HTML and Markdown are untrusted content. They are served under `/preview/<token>/` in a
  sandboxed opaque origin, so their requests to `/api/*` and `/ws/*` are cross-site and refused; the
  token, issued only by the guarded API, is what grants access to a file
  ([preview security](security/preview-and-urls.md)). A relayed localhost page of an SSH host runs in the
  origin of its relay port on `127.0.0.1`, another loopback port, which the request guard refuses.
- The browser is untrusted input to Go handlers. Structured backend payloads with declared frontend
  schemas remain untrusted until validation succeeds; other input paths apply their own parsing and
  bounds checks.

## Deep dives

- [Backend specifications](backend/) — workspace sessions/preview/URLs, task collection/events/lifecycle, relay and agmsg, and agent registry.
- [Security details](security/) — requirements grouped by execution and trust boundary.
- [API contracts](api/) — REST and WebSocket wire contracts for workspace, tasks, and relay host tools.
- [UI overview](ui/overview.md) — workspace, pane, modal, attention, and relay setup interactions.
- [Quality gates](engineering/quality-gates.md) — how architectural contracts are verified.
- [Decision log](decisions/index.md) — tradeoffs and superseded approaches removed from this guide.
