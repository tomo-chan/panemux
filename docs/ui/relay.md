---
type: Specification
title: "Relay UI"
description: "Where the dashboard exposes relay setup: installing and updating agmsg from the host menu."
---

# Relay UI

Relay has no panel of its own: its delivery runs in the server and host agents without a browser
([cross-host relay](../backend/relay/relay.md)). The dashboard's only relay control is agmsg in the
host menu.

## agmsg in the host menu

When relay is globally enabled, `HostTools` lists agmsg via `HostToolItem` beneath the host menu
actions. It shows `Not installed` / `Install`, older release / `Update`, `Installed` with version,
newer release warning (kept unchanged), `Cannot install` with setup reasons, or `Not checked`.

- `Install` / `Update` explains that the tested installer can write outside the skill directory and
  that existing agent scripts keep running. Errors preserve installer exit/output details; success
  asks agents to restart and explains that the relay uses the installation on later delivery work.
- **Update automatically (all hosts)** edits the single global preference in every host menu,
  including hosts with newer or unconfirmed copies. Consent stays visible beside it even when no
  manual action is offered, explaining unattended execution and writes outside the skill directory.
- During automatic work the menu asks to reopen for the result; automatic failures remain visible
  with manual `Update` available for retry, and success reports `Updated automatically` with restart
  guidance.

![agmsg manual Update in the host menu](../images/agmsg-host-tool.png)
