---
type: Security Requirement
title: "Authentication and browser request guard"
description: "Token authentication of every API and WebSocket, one-time login URLs, MCP token files, transport encryption, and the shared browser request guard."
---

# Authentication and browser request guard

> Part of [Security overview and invariants](overview.md).

## Auth token and transport encryption

`server.host` defaults to `127.0.0.1`. Any non-loopback address requires an explicit
`server.auth_token` or startup fails validation alongside the port-range check. When empty,
startup reads `~/.config/panemux/token` or generates a token there with mode `0600` (never written
into `config.yaml`); startup refuses to serve without a token. A token may contain only RFC 7230
token characters, because the browser sends it as a WebSocket subprotocol. Panemux does not
terminate TLS: non-loopback deployments require a TLS-terminating reverse proxy, SSH tunnel, or VPN
to prevent token replay and tampering ([Agent Board deployment boundary](agent-board.md#deployment-and-message-trust)).

### Every API and WebSocket requires the token

`internal/server`'s `authMiddleware` runs on the root router, after the browser request guard and
CORS preflight, and requires the token on every `/api` and `/ws` path, registered or not, before
routing. REST clients send `Authorization: Bearer <token>`; a WebSocket upgrade may instead offer
the token as its only `Sec-WebSocket-Protocol` value (`new WebSocket(url, [token])`), because a
browser cannot set `Authorization` on an upgrade, and the WebSocket handlers echo it. Comparison is
constant-time and an empty token never matches. Never use `?token=...` (it leaks to access logs,
browser history, and `Referer`).

The only exception is `POST /api/auth/exchange`, which trades a one-time login code for the token.
Static files and the SPA carry no secret and stay open; `/preview/*` authenticates by the
unguessable token in its own URL ([preview security](preview-and-urls.md)). `internal/api`'s
`Handler.Mount` owns the route table and contains no authentication, so a new route cannot be left
open. `TestServer_EveryAPIAndWSRouteRequiresAuth` walks the production router and requires `401`
without the token on every `/api` and `/ws` route except the exchange; `TestAuthMiddleware_Matrix`
covers unregistered paths, prefixes, and the subprotocol form.

The token file is checked for the same characters as `server.auth_token` at startup; a token the
browser cannot send stops startup rather than every terminal. A login URL is printed only to the
terminal that asked for it; output redirected to a file others can read exposes it for its 60
seconds.

Requiring the token everywhere closes what the Host restriction alone cannot: a page on another
site reaching a terminal route through DNS rebinding on a wildcard or non-loopback bind, and any
other local user or process reaching the API. The token is never returned by a route a browser can
reach without it.

### Signing a browser in

A browser learns the token once, from a one-time login code:

1. `panemux --open` issues a code in-process and prints the URL carrying it to its own terminal; it
   opens the browser on the plain address, because a program's command line (the browser launcher's
   included) is readable by every local user. Pasting the printed URL into that tab signs it in.
   `panemux login-url` (accepting the server's own `--config` and `--port`) reads the token the way
   the server does and asks the running server for a code through the token-authenticated
   `POST /api/auth/codes`, then prints the URL and, for a forwarded port or a reverse proxy whose
   outside address panemux does not know, the path and fragment alone.
2. A code is 128 random bits, works once, and expires after 60 seconds. It travels in the URL
   fragment, which the browser never sends, so it reaches no server, proxy log, or `Referer`.
3. The page trades it through `POST /api/auth/exchange`, removes the fragment from the address bar
   and history whether or not the exchange worked, and keeps the token in this origin's
   `localStorage`. A browser without a valid token sees how to sign in instead of the app.

A wildcard listener is named `127.0.0.1` (`0.0.0.0`) or `[::1]` (`::`) in these URLs. Storage is per origin, so a
browser signed in at `127.0.0.1` is not signed in at `localhost`; run `panemux login-url` again for
another name.

The token is not kept in a cookie: cookies are shared across ports and `SameSite` does not
separate them, so a development server the agents run on another port of the same host would
receive it.

### Host restriction on loopback listeners

When `server.host` is `localhost` (case-insensitive), an IPv4 literal in `127.0.0.0/8`, or
the IPv6 loopback written as `[::1]` (the form the listener accepts) or `::1`, the root router refuses every request whose `Host` does not name loopback. Accepted
hostnames are `localhost` (case-insensitive), IPv4 literals in `127.0.0.0/8`, and bracketed
IPv6 loopback literals such as `[::1]`, with any valid port or no port. Empty or missing Host,
unbracketed IPv6, wildcard addresses, and DNS names such as `localhost.example.com` or
`127.0.0.1.nip.io` receive a short plain-text `403` before CORS, routing, or handler side effects.
The authority parser is shared with the browser request guard; forwarded headers do not
substitute for Host.

This restriction covers static files, SPA fallback, `/preview/*`, `/preview-assets/*`, every API,
and every WebSocket, closing DNS rebinding through non-loopback Host names on loopback listeners.
Preview relays and callback forwards use separate TCP listeners; the browser shim emits terminal
OSC sequences and does not require another Host on the application router. A reverse proxy to a
loopback listener must send a loopback Host.

Wildcard (`0.0.0.0`, `::`) and non-loopback binds apply no listener-wide Host restriction; there the
token requirement is what keeps a rebound page out, since that page cannot read this origin's
storage.

### MCP token file

`BuildMCPConfig` temporarily writes `PANEMUX_BOARD_TOKEN` in the MCP JSON `env` block for
`panemux __board-mcp-server`. Create it via `fileops.CreateTemp`, `fileops.Chmod` to `0600`, remove
it on subprocess exit, and clean up on every post-creation failure
(`TestBuildMCPConfigReportsEachFailedStepAndLeavesNoFileBehind`). Never write it to `config.yaml`.

## Shared browser request guard

`internal/requestsecurity` guards every `/api/*` route (including `/api/board/*` and
`/api/auth/exchange`) and all three WebSockets (`/ws/{sessionID}`, `/ws/board/command`,
`/ws/tasks/events`) before CORS, `OPTIONS`, routing, authentication, and side effects:

- `Sec-Fetch-Site: same-site` or `cross-site` returns `403`.
- When `Origin` is present, it must be a single `http`/`https` origin without credentials, path,
  query, or fragment, whose case-insensitive hostname and effective port match `Host`. IPv6
  literals require brackets and are normalized; unbracketed IPv6 and zone IDs are refused. Distinct
  loopback hostnames and other loopback ports are refused even without Fetch Metadata.
- Omitted `Origin` is allowed for CLI clients only when neither `Referer` nor Fetch Metadata is
  present. An `Origin`-free browser request requires one valid `http`/`https` `Referer` (no
  credentials/fragment) matching `Host` and effective port, and if `Sec-Fetch-Site` is present it
  must be `same-origin`. Direct navigation (`none`), missing/malformed/duplicate headers, and
  unknown `Sec-Fetch-Site` values return `403`. When both `Origin` and `Referer` are present, both
  must match `Host`.
- CORS reflects only an `Origin` passing this policy; allowed `OPTIONS` returns `204`. Default
  ports are 80 (`http`) and 443 (`https`). Scheme is not compared against backend TLS so upstream
  TLS termination works (cross-scheme access on identical host and explicit port is an accepted
  limitation). Forwarded headers never override this guard. This browser-evidence guard is not client
  authentication and alone cannot reject matching rebinding Host/Origin pairs; loopback listeners
  additionally enforce the listener-wide Host restriction above.
- Development proxies must preserve `Host` and `Origin` (Vite sets `changeOrigin: false` on `/api`
  and `/ws`). Fetch Metadata alone is insufficient because Chrome WebSocket upgrades may omit it.
