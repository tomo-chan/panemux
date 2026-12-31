# Decisions

Design rationale, rejected alternatives, and incident lessons grouped by topic. Current contracts
live in the topic guides and specifications; these records link to those authorities rather than
repeating them.

## Topics

* [Architecture decisions](architecture.md) - Configuration ownership, filesystem seams, and remote callback forwarding.
* [Workspace and runtime decisions](workspace.md) - Browser authority boundaries, layout normalization, command-center stream frames, remote tmux shims, and split preview isolation.
* [Task dashboard decisions](tasks.md) - Session observation, launch/resume, records, summaries, notifications, and host management tradeoffs.
* [Agent Board and relay decisions](agent-board.md) - Transport boundaries, agmsg installation and updates, relay migration, identities, and command-center isolation.
* [Agent Registry decisions](agent-registry.md) - Static declarations, capability adapters, process rules, and tagged-build extensibility verification.
* [Quality gateway decisions](quality-gateway.md) - Decisions D1–D16, verification ownership, mutation verdicts, lint cache/binary acquisition, and worktree-aware hooks.
* [Engineering and maintenance decisions](engineering.md) - Documentation structure, screenshot capture tradeoffs, Codex hook management, agmsg pin proposals, and release recovery.
* [SSH throughput, stalls, and host-side agent decisions](ssh-performance.md) - Root-cause inventory, architecture comparison (current SSH hardening vs host-side resident agent), and phased rollout for issue #538.
* [Agent-centered architecture migration decisions](ideal-architecture.md) - The staged plan toward one Agent model, state vocabulary, event stream and host-side change detection, and the decisions taken in each stage.
