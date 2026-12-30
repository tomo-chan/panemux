---
type: Specification
title: "Runtime and sandbox"
description: "Exact Go, Node, and protobuf toolchain selection, bootstrap rules, and Claude Code sandbox permissions and limits."
---

# Runtime and sandbox

## Runtime toolchain contract

`go.mod` and `.node-version` are the sole exact Go and Node version sources for local work and CI
(Node 24.21.0 LTS shipping npm 11.19.0; official support through 2028-04-30 per
[Node release index](https://nodejs.org/dist/index.json) and
[release schedule](https://github.com/nodejs/Release/blob/main/schedule.json)). Do not add parallel
version pins or require per-command environment overrides.

- **Automatic selection**: Ordinary `make` commands, hooks, efficacy/mutation scripts, browser
  fixtures, and `npm run` select both exact SDKs through `scripts/runtime-shell.sh`, overriding
  `GOTOOLCHAIN`, using SDK `go`/`gofmt` and bundled `npm`/`npx`, and preserving `NODE_OPTIONS`.
  Newer ambient SDKs do not change selection; bare interactive `go`/`node` follow the caller's shell.
- **Acquisition and locking**: Go requires a toolchain-capable launcher (Go 1.21+) and uses its
  normal module cache. Node reuses a matching SDK on `PATH` or in `nvm`; otherwise commands
  (including `make install-deps`) download verified official HTTPS archives (SHA256-checked) into
  ignored checkout-local `.cache/runtimes/` using an exclusive lock and atomic publication.
  Supported platforms: macOS/Linux x64 and arm64 (Windows via WSL2); bootstrap needs `curl`, `tar`,
  and `sha256sum` or `shasum`. Offline commands reuse cached SDKs.
- **Fail-closed behavior**: Invalid pins, unavailable SDKs, corrupt caches/archives, and
  unsupported platforms stop the command without overwriting a bad published SDK. Exclusive
  non-recursive `mkdir` is required for the Node lock (Ubuntu 26.04 uutils `mkdir` 0.10.0 can admit
  concurrent creators; CI/releases use Ubuntu 24.04 GNU coreutils; portable locking is tracked in
  [#480](https://github.com/tomo-chan/panemux/issues/480)).
- **Ad hoc commands**: Use `scripts/runtime-shell.sh -c 'node --version; go version'` or, from
  `frontend/`, `../scripts/npm.sh install` / `../scripts/npm.sh ci` (avoid bare `npm` when ambient
  Node differs). The Stop hook handles `stop_hook_active` retries before SDK selection.
- **Verification**: Go workflows use `go-version-file: go.mod`; Node workflows use
  `node-version-file: .node-version`. Run `make test-go-toolchain`, `make test-node-toolchain`, and
  `make check` when changing pins (CI runs both runtime suites explicitly).

## golangci-lint bootstrap

`Makefile` pins the lint tool with `GOLANGCI_LINT_VERSION`. This is not a second Go runtime for
panemux: the Go runtime remains the exact `go.mod` toolchain, while golangci-lint is an
independently distributed executable. `make lint-go-deps` runs `scripts/golangci_lint_install.sh`,
which accepts only macOS/Linux x64 and arm64, downloads only the pinned archive and its checksums
from the official golangci/golangci-lint GitHub release over HTTPS, verifies the archive's official SHA256
before extraction, requires the extracted binary to be a regular non-symlink file that starts with
the requested version, and publishes it atomically at `.cache/tools/golangci-lint/golangci-lint`
under an exclusive `mkdir` lock.

An exact cached binary is reusable offline. A runnable older binary may be replaced by the pin,
but any destination symlink, including a dangling one, or an installed file that cannot start with
a parseable version fails closed and is left for inspection. Invalid pins, unsupported platforms,
missing or invalid checksums, checksum mismatches, archive binaries that are not regular files,
downloaded binaries with the wrong version, unavailable locks, and corrupt archives stop
installation without publishing. The pin uses the official binary because
golangci-lint v2.16.0 requires a newer Go toolchain to compile from source than panemux's exact Go
1.25.0 runtime, and the
[golangci-lint install documentation](https://golangci-lint.run/docs/welcome/install/local/)
recommends the binary distribution rather than guaranteeing `go install`. Run
`make test-golangci-lint-install` when changing this acquisition path.

## Protocol buffer toolchain

`proto/panemux/hostagent/v1/hostagent.proto` is the host-agent wire schema's source of truth. The
committed `internal/hostagent/hostagentpb/*.pb.go` files are the generated Go bindings, so an
ordinary panemux or panemux-agent build does not need protoc. Change the schema, regenerate, and
commit the generated diff in the same change; never hand-edit the generated files.

`Makefile` pins the protoc compiler with `PROTOC_VERSION`. `make proto-deps` (part of
`make install-deps` and `make install-deps-ci`) runs `scripts/protoc_install.sh`, installs the
compiler below `.cache/tools/protoc/<version>/`, and builds checkout-local `protoc-gen-go` and
`protoc-gen-go-grpc` binaries from the module-pinned Go `tool` directives. protoc itself cannot be
a Go tool because it is a C++ binary distributed independently of this module. The compiler pin
and the SHA256 digest in `scripts/protoc_install.sh` must change together; the acquisition and
fail-closed requirements are in
[Development runtime bootstrap](../security/overview.md#development-runtime-bootstrap).

Use `make generate-proto` after editing the schema and `make check-proto-generated` to prove the
committed bindings are fresh. Run `make test-protoc-install` when changing acquisition, locking,
archive validation, platform selection, or publication. Both generation and the installer test use
checkout-local tools and fixture networks; they do not use a caller's protoc.

## Claude Code sandbox

Shared `.claude/settings.json` sets `sandbox.network.allowLocalBinding: true` on **macOS** so
HTTP/WebSocket tests and Playwright can reach local servers without per-developer settings.

- **macOS scope**: Grants access to **any localhost port**, including services outside the sandbox.
  All contributors inherit this setting; domain allowlists and filesystem restrictions for
  downloads, Git config, and caches remain unchanged.
- **Linux and WSL2**: Sandboxed commands already have a private localhost; `allowLocalBinding` has
  no effect and is not needed.
- **Admin-required sandboxes**: Claude Code ignores repository-level `allowLocalBinding` in
  `.claude/settings.json` and `.claude/settings.local.json`; configure via user, CLI, or managed
  settings as policy permits (see
  [Claude Code sandboxing documentation](https://code.claude.com/docs/en/sandboxing#a-command-fails-to-reach-a-server-on-localhost)).
- **Remaining limits and probes**: Per
  [development sandbox permissions](../security/overview.md#development-sandbox-permissions), macOS still
  denies PTYs, tmux servers, `ps`, `dscl`, and writes to Git config and user caches. Tests needing
  these probe via `internal/testcap` (skip locally, fail when `CI` is set;
  [D13](../decisions/quality-gateway.md#d13-capability-probes-skip-locally-and-fail-in-ci)).
  - Fresh clones need `make install-hooks` once outside the sandbox (npm `.idea/` EPERM warnings
    are harmless).
  - E2E skips without a PTY; `make screenshots` fails closed and runs outside the sandbox.
  - Use `git push origin <branch>` (without `-u`, which writes Git config).

### Protected hook files and worktree switching

Claude Code protects the session checkout's `.claude/hooks/` (and `.claude/skills/`) from sandbox
writes; `.claude/settings.json` cannot disable this. Switching branches across hook edits with
`git switch`/`git checkout` can advance `HEAD` while leaving hook files at the old revision (`M` in
`git status`, [#370](https://github.com/tomo-chan/panemux/issues/370)).

- Always verify `HEAD` and `git status` after switching across hook changes.
- For review/verification of hook changes, unpack `git archive <PR HEAD>` into a unique
  `mktemp -d "${TMPDIR:-/tmp}/panemux-review.XXXXXX"` directory (stopping on allocation failure).
- Edit hooks and remove worktrees (`git worktree remove`) outside the sandbox with normal approval.
- After changing sandbox settings, verify `make check`, `make test-e2e`, and `make test-hooks`
  inside Claude Code with sandboxing active (runs outside the sandbox do not verify sandbox rules).
