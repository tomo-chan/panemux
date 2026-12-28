---
type: Specification
title: "Agent Board UI"
description: "Where the dashboard shows Agent Board: installing and updating agmsg from the host menu."
---

# Agent Board UI

Agent Board has no panel of its own: its relay runs in the server without a browser
([Agent Board relay](../backend/agent-board/relay.md)). The dashboard's only Agent Board control is
agmsg in the host menu.

## agmsg in the host menu

When Agent Board is globally enabled, `HostTools` lists agmsg via `HostToolItem` beneath the host
menu actions. It shows `Not installed` / `Install`, older release / `Update`, `Installed` with
version, newer release warning (kept unchanged), `Cannot install` with setup reasons, or
`Not checked`.

- `Install` / `Update` explains that the tested installer can write outside the skill directory and
  that existing agent scripts keep running. Errors preserve installer exit/output details; success
  asks agents to restart and explains that the relay discovers the installation on its next poll.
- **Update automatically (all hosts)** edits the single global preference in every host menu,
  including hosts with newer or unconfirmed copies. Consent stays visible beside it even when no
  manual action is offered, explaining unattended execution and writes outside the skill directory.
- During automatic work the menu asks to reopen for the result; automatic failures remain visible
  with manual `Update` available for retry, and success reports `Updated automatically` with restart
  guidance.

![agmsg manual Update in the host menu](../images/agmsg-host-tool.png)
