---
type: Security Requirement
title: "Diagnostics security"
description: "Memory-only operational diagnostics counters and the prohibition on content-bearing values."
---

# Diagnostics security

> Part of [Security overview and invariants](overview.md). Security requirements for
> [`GET /api/diagnostics`](../api/tasks.md#get-apidiagnostics) and `panemux diag`.

## Boundary

- Diagnostics use the same bearer token and shared browser request guard as every other `/api`
  route. `panemux diag` is a local CLI client of that route; it neither bypasses authentication nor
  reads the server's memory directly.
- The store is memory-only for the lifetime of the panemux process. There is no persistence, reset
  endpoint, or external push path.
- Diagnostics may contain only counts, byte totals, durations, configured host names, fixed
  measurement-kind names, and fixed task-action names. The current response uses that vocabulary for
  collection/propagation latency, per-kind traffic, task-conflict counts, and relay backlog.
  The panemux host is `local`; a configured connection key literally named `local` is represented as
  `ssh:local` so the two identities remain distinct.
- Diagnostics must never contain terminal bytes, message bodies or message IDs, file or working
  directory paths, URLs, session names, task IDs, prompts, error text, or free-form host output.
  A redacted or truncated form of those values is still content and is equally forbidden.
- Relay diagnostics expose only each destination's configured host name, pending count, and oldest
  pending age. Task-conflict diagnostics expose only the fixed `launch`, `resume`, `attach`, and
  `cli_missing` counters. Traffic diagnostics expose only the fixed `terminal_input`,
  `terminal_output`, `observation`, `message`, and `preview` kind names with aggregate byte totals,
  operation/frame counts, and duration series; they never identify an individual terminal frame,
  message, observation, file, or URL.
- Any new measurement must be reviewed against this boundary before implementation. If a needed
  measurement cannot be represented without content-bearing values, it is out of scope for the
  diagnostics endpoint rather than a reason to weaken this rule.
