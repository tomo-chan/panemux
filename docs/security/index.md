# Security

Implementation security invariants, trust boundaries, and per-sink requirements. All security
requirements live here as the single source of truth.

## Requirements by boundary

* [Security overview and invariants](overview.md) - General command-execution rules, development sandbox, runtime and CI reporting boundaries, `gosec` policy, and the `known_hosts` exception.
* [Authentication and browser request guard](auth.md) - Bearer authentication, loopback token bootstrap, transport encryption, and the shared browser request guard.
* [Local process, tmux, and SSH execution](process-and-ssh.md) - Shell path allowlists, tmux target and host-terminal bounds, SSH remote paths, credential resolution, `ProxyCommand`, host execution lanes, and operator browser launch.
* [Task dashboard security](tasks.md) - Fixed task collection and probe scripts, launch/resume shell handover, Claude, Codex, Antigravity CLI, and Devin CLI summary runners, and the Codex permission hook.
* [Relay security](relay.md) - Deployment and message trust, host-agent relay writes and streams, relay state files, pinned agmsg installation, and SSH transport invariants.
* [Diagnostics security](diagnostics.md) - Memory-only diagnostics counters and the prohibition on content-bearing values.
* [Split preview and URL-open security](preview-and-urls.md) - Local and SSH split preview isolation, Markdown/Mermaid rendering, loopback relays, OAuth callback forwarding, and browser-open interception.
