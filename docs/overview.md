---
type: Overview
title: "Application Overview"
description: "Product purpose, capabilities, operating model, and current boundaries."
---

# Application Overview

PaneMux is a browser-based terminal workspace. One server process renders multiple local, SSH, and
tmux sessions in a resizable split layout and serves the browser UI that controls them.

Use this page for the product-level picture. Continue to [Architecture](architecture.md) for system
structure, [Backend specifications](backend/index.md) for runtime contracts, or the
[documentation index](index.md) to choose another topic.

## What it provides

- Recursive split-pane workspaces defined in YAML and editable from the browser.
- Four terminal backends: `local`, `ssh`, `tmux`, and `ssh_tmux`.
- Raw terminal streaming over WebSocket, including resize and lifecycle control messages.
- Workspace tabs, layout persistence, pane creation/removal, and pane-level Git/PR context.
- A task dashboard listing the coding-agent sessions on the panemux host and every configured SSH
  host by state, independently of panes, opening one in a pane attached to its tmux session or
  going to the `local` / `ssh` pane an agent outside tmux was started from, and starting a new
  task of a launch-capable agent or resuming a stopped one in a tmux session on its host.
- Browser notifications and attention indicators when a coding agent starts waiting for the
  operator, from a stream of the agents' state changes that the server publishes.
- Loopback OAuth callback forwarding for CLI login flows running in SSH-backed panes.
- Optional UI-less relay of agmsg messages between agents on different hosts.
- A self-contained CLI binary with the React frontend embedded at build time.

## System at a glance

```text
config.yaml
    |
    v
Go server -------- REST APIs -------- browser workspace
    |                                      |
    +-- session manager                    +-- React layout and controls
    |     +-- local PTY                    +-- xterm.js terminal panes
    |     +-- SSH shell                    +-- task dashboard and host tools
    |     +-- local tmux
    |     `-- tmux over SSH
    +-- shared host execution (tasks, host tools, and relay transport; one SSH connection per host)
    |
    `------------ WebSocket terminal streams ---------^
```

Each terminal pane owns one session and one WebSocket connection. Binary frames carry terminal
bytes; text frames carry control messages. The Go process also serves the built frontend, so the
backend and UI are released together.

## Operating model

- Configuration supplies reproducible startup state. Runtime edits are persisted when panemux was
  launched with a writable config path.
- Sessions are isolated behind one interface, so a pane failure does not stop other panes or the
  server.
- Local and SSH-backed panes expose the same browser interaction model even when process control
  and filesystem inspection happen on different hosts.
- Relay is additive. Terminal sessions continue to work when agmsg or a remote host agent is absent,
  or when relay is disabled.

## Current boundaries

- Panemux is a single-user tool for a local machine or otherwise trusted network. Every API and
  WebSocket requires the instance token, which a browser receives once through a one-time login URL
  (`panemux --open` or `panemux login-url`). One token is not per-user authorization, and these
  controls do not turn the server into an Internet-facing multi-user service. All API and WebSocket routes refuse another browser authority before side effects
  under the [shared browser request guard](security/auth.md#shared-browser-request-guard).
- Panemux does not terminate TLS. Non-loopback deployments require a TLS-terminating
  reverse proxy, SSH tunnel, or VPN; see [Auth token and transport encryption](security/auth.md).
- Loopback URL forwarding assumes the browser and panemux server run on the same host. A browser on
  another machine cannot receive a listener bound to the panemux host's loopback interface.
- Chrome is the validated browser for terminal themes that depend on Powerline private-use glyphs.
- Release archives target macOS and Linux. Windows use is through WSL2 rather than a native package.
- Runtime pane creation is intentionally narrower than the full configuration format. It is used by
  browser pane splitting and by the task dashboard, which creates only `tmux` and `ssh_tmux` panes
  attaching to a task's existing tmux session.
- The task dashboard depends on unpublished or versioned agent-private state formats used by
  Claude Code, Codex, and Devin CLI. See
  [collection and states](backend/tasks/collection.md) for data sources, polling, unknown formats,
  wait signatures, and done/label eligibility. Codex command-approval waits require the
  [permission hook](backend/tasks/collection.md#codex-permission-requests).
- Finding an agent's pane outside tmux has platform limits; see
  [task navigation](backend/tasks/lifecycle.md#the-pane-of-an-agent-outside-tmux), including the
  unverified macOS environment-reading support.
- [Task launch and resume](backend/tasks/lifecycle.md#starting-and-resuming-tasks) starts Antigravity CLI, Claude Code,
  Codex, and Devin CLI in detached tmux sessions without creating a pane or pane config; a Codex or
  Devin task held at a startup screen waits for operator input in its tmux pane. Until Antigravity
  CLI collection support arrives, its launched tasks are not listed on the dashboard.

## Where to continue

- [Architecture](architecture.md) — components, ownership, and trust boundaries.
- [Backend specifications](backend/index.md) — startup, configuration, sessions, tasks, relay, and agent registry.
- [Security overview](security/overview.md) — implementation requirements by sensitive sink.
- [UI overview](ui/overview.md) — interaction, frontend runtime, and presentation rules.
- [API contracts](api/index.md) — REST and WebSocket wire specifications.
- [Decision log](decisions/index.md) — why the present design replaced earlier approaches.
