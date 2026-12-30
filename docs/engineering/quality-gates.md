---
type: Guide
title: "Quality gates"
description: "Quality model, testability principles, verification gates, coverage, mutation, red-check, pre-push selection, and accessibility ceilings."
---

# Quality gates

This guide defines panemux's quality model, verification gates, and enforcement rules. Use
[DEVELOPMENT.md](../../DEVELOPMENT.md) for daily commands, [Scenario coverage](../scenarios.md) for
the user-facing acceptance ledger, and [Quality gateway decisions](../decisions/quality-gateway.md)
for the rationale behind decisions D1–D16.

## Quality model and principles

Panemux treats product quality and test quality as separate axes. Passing tests must protect the
observable product contract while resisting refactoring churn. Coverage alone is never treated as
proof that assertions detect defects.

| Product characteristic | Primary protection |
|---|---|
| Functional suitability | Scenario ledger, Go/frontend tests, and browser E2E |
| Reliability | Session/WebSocket lifecycle tests, replay tests, and state-machine conformance |
| Security | Per-sink security requirements, regression tests, `gosec`, and lint |
| Compatibility | Config migration tests, Go-to-Zod contract fixtures, and the two-tier agmsg contract |
| Maintainability | Lint, typed seams, single-source wiring, coverage scope, red-check, and mutation testing |
| Interaction capability | Component tests, keyboard/focus E2E, and axe-core ceilings |
| Performance efficiency | `make bench` observations (no timing gate; prefer allocation/shape unit tests) |
| Flexibility | Config compatibility and platform-aware session tests; some environment coverage remains manual |
| Safety | Tests around PTY writes, background-service lifecycle, persistence, and remote side effects |

| Principle | Current rule |
|---|---|
| **P1 — Single source of truth** | Production wiring is defined once. Tests drive that wiring instead of reconstructing it. |
| **P2 — Humble side-effect boundary** | PTY, SSH, process, filesystem, and network boundaries stay thin; decisions move into deterministic functions. |
| **P3 — Typed injection points** | Global lookups and effects use constructor fields or named seams (`internal/homedir`, `internal/cachedir`, `internal/fileops`). |
| **P4 — Observable behavior** | Tests assert HTTP responses, WebSocket frames, persisted files, rendered UI, and other published behavior rather than helper call order. |
| **P5 — Explicit implementation pinning** | A test may pin an implementation shape only when a security or compatibility document explains why that exact shape is part of the contract. |

## Gates and enforcement ladder

Cheaper checks reject defects before expensive checks run:

| # | Gate | Checks | Enforcement |
|---|---|---|---|
| **G0** | Spec | User-visible changes update `scenarios.md`; screenshot-visible UI changes retake images; links/anchors resolve; OKF metadata/indexes are valid | Scenario & screenshots CI, `make check-docs-links`, `make check-docs-okf` |
| **G1** | Edit | `gofmt -s`, targeted `go vet`, or `tsc --noEmit` for an edited file | `.claude` post-edit hook |
| **G2** | Unit | Go and frontend unit/integration suites | `make check` and CI; pre-push runs changed packages/modules only (D14) |
| **G3** | Contract | Real-router HTTP/WS tests, exhaustive route expectations, Go-produced Zod fixtures, agmsg contract, and model-to-code transition replay | Always-on tests in `make check`; real agmsg and TLC in dedicated CI/opt-in jobs |
| **G4** | Efficacy | Coverage scope and 80% threshold, changed-test red-check, diff-scoped mutation, and changed-block coverage | `make check` plus pull-request CI jobs |
| **G5** | Scenario | Playwright workflows, scenario-reference validation, and accessibility ceilings | `make test-e2e`, `make check-scenarios`, and CI |
| **G6** | Adversarial review | Fresh-context review of the diff for correctness and stated requirements | Review agent plus human review; advisory, not a merge gate |

Enforcement levels: **L0** Documentation (advisory) → **L1** Make target → **L2** Agent hook →
**L3** Git hook (`pre-push`) → **L4** CI job → **L5** Branch protection. `make check` remains
hermetic; checks needing real SSH/tmux/agmsg, network access, or a JDK use opt-in targets or CI.
Capability probes (`internal/testcap`) skip locally when a sandbox denies PTY/tmux/`ps`/`dscl` and
fail when `CI` is set ([D13](../decisions/quality-gateway.md#d13-capability-probes-skip-locally-and-fail-in-ci)).

- **Toolchain consistency**: Gates use exact versions from `go.mod` and `.node-version`
  ([Runtime and sandbox](runtime-and-sandbox.md)); `make test-go-toolchain` and
  `make test-node-toolchain` run in `make check` and CI.
- **Error-constructor wrapcheck waivers**: `fileops.AtomicWrite` and `session.NewGitContextError`
  already construct contextual errors (the latter preserving its cause for `Unwrap`), so callers
  must not add a redundant wrapper.
- **Local verification wrappers**: `make verify-*` preserves original gate exit codes, stores
  checkout-local logs, and requires a valid saved PR base for diff gates (`make test-verify`;
  [Codex verification](codex-verification.md)).
- **agmsg proposal automation**: `make test-agmsg-automation` runs offline Python tests in
  `make check` and CI; live App publishing stays an operational check
  ([agmsg maintenance](agmsg-maintenance.md#the-agmsg-compatibility-contract-job)).

### The architecture dependency lint

`make lint-go` vets both build configurations through `scripts/golangci_lint.sh`, the same wrapper
the pre-push hook uses. The wrapper runs the full pinned golangci-lint with the fixture-agent tag
passed explicitly, then a depguard-only pass without that tag; both passes are needed because
`panemux_fixture_agent` and `!panemux_fixture_agent` select disjoint adapter files. It passes a
non-empty `GOFLAGS` to both invocations — `-tags=panemux_fixture_agent` for the tagged pass and
`-tags=` for the untagged pass — because Go treats an empty process `GOFLAGS` as unspecified and
then still reads a persistent `GOENV` value. Neither exported nor persistent tag flags can change
the build selections the gate intends to make. Both invocations share the checkout-local lint cache;
golangci-lint v2.16.0 distinguishes entries for the files each build selection compiles or
ignores, so a caller-controlled selection does not poison another selection's cached result. The
`depguard` rules enforce the Go package
dependency boundaries documented in
[Architecture](../architecture.md#go-dependency-boundaries). The adapter rule is intentionally lax
about lower-level machinery while denying the HTTP and WebSocket entry packages; the domain, ports,
application, and API rules remain allowlists.

`make test-golangci-lint` runs in `make test` and CI's sandbox-safe scripts step, and protects the
production wiring itself. A stand-in golangci-lint records the wrapper's two invocations, proving
their order, build-tag arguments, explicit tagged/empty-tag `GOFLAGS` values, shared cache root,
package arguments, and failure propagation; the same test asserts that both `make lint-go` and
the pre-push hook call the wrapper. `make test-golangci-lint-install` drives the release installer with fixture archives and
a mock network, covering the allowlisted platforms, official URLs, checksum verification,
regular-file and startup version checks, destination symlink refusal, offline reuse, fail-closed
corruption handling, and concurrent atomic publication.
`make test-depguard-architecture` proves that the lint configuration is itself effective. It first
proves that the real `.golangci.yml` enables depguard, because the rule cases use
`--enable-only depguard` to isolate depguard from the other linters. It then builds throwaway Go
module trees, runs the pinned golangci-lint with this repository's real `.golangci.yml` in both
fixture-tag build configurations, uses one checkout-local lint cache for both selections, and
selects the throwaway modules with `GOWORK=off` plus explicit tagged or empty-tag `GOFLAGS`.
A compliant tree must pass, while a domain file importing ports, an application file importing an
adapter, and adapter files importing `internal/api`, `internal/ws`, `internal/server`, or a
subpackage of any of them must each fail with a depguard finding. Adapter violations constrained to
either side of the fixture-agent build tag must also fail, so the boundary cannot disappear with
the files one build configuration excludes. One fixture runs the production wrapper itself with a
hostile caller `GOFLAGS` and then without it against the same cache root; both runs must report the
untagged violation, proving that exported tag flags cannot change the intended selections and that
the shared cache does not hide the untagged violation. Another fixture points `GOENV` at a file
containing `GOFLAGS=-tags=panemux_fixture_agent`: `-tags=` must still select the untagged violation
file, and the production wrapper must report the depguard finding instead of running both passes as
tagged. The fixture trees exercise the lint rule
without changing production code or weakening the boundary for tests.

### Protocol buffer generation gates

`proto/panemux/hostagent/v1/hostagent.proto` is the authoritative host-agent wire schema. `make
generate-proto` regenerates the committed `internal/hostagent/hostagentpb/*.pb.go` bindings with
the pinned compiler and module-pinned Go plugins; `.gitattributes` marks those bindings as generated.
`make check-proto-generated` regenerates them and fails when the committed files differ. CI runs
that check immediately after dependency installation, and `proto/**` is part of the CI path filter
so a schema-only change still runs the workflow.

`make test-protoc-install` runs in `make test` and CI's sandbox-safe scripts step. It drives the
installer with fixture archives and a mock network, covering exact pins, official URLs, checksum
verification, offline reuse, partial-destination and destination-symlink refusal, archive symlinks,
missing well-known-type includes, tampering, wrong compiler versions, unsupported platforms, and
concurrent installers. See [Protocol buffer toolchain](runtime-and-sandbox.md#protocol-buffer-toolchain)
for the operational contract.

The generated `internal/hostagent/hostagentpb` package is excluded from coverage because it is
committed generated code and users do not need protoc; the hand-written wire conversion and protocol
admission remain in the coverage gate through exact package `./internal/hostagent`, and
`internal/hostagent/wire.go` is in `mutation_scope.txt`.

### The vendor identifier boundary

`make lint-go` runs `go run ./scripts/vendorlint`, and CI reaches it through `make lint`. The
checker parses production Go files, splits identifiers at camelCase, underscore, and letter/digit
transition boundaries, and rejects words equal to `agy`, `antigravity`, `claude`, `codex`, or
`devin`, case-insensitively, outside `internal/adapters/drivers`. It checks declarations, uses, and
explicit import aliases; comments, string literals, test files, and package clauses are outside
this identifier boundary. Direct imports of the Antigravity CLI, Claude, Codex, or Devin driver
packages are also rejected outside `internal/adapters/drivers`, whether unaliased, renamed,
dot-imported, or blank-imported. That import rule has no inventory exception and is decided from
the import path alone; the checker does not resolve whether an identifier denotes an imported
package. The scan
intentionally does not scan `testdata` trees or follow symlinked directories.

Imports are also checked inside the driver tree, while vendor identifiers remain outside the rule
there. A vendor driver may import its own vendor's driver packages and common non-driver packages,
but importing another vendor's driver fails. The catalog composition files in
`internal/adapters/drivers` are the exception and may import every vendor's driver to build the
registry list.

`scripts/vendorlint/allowlist.txt` is the generated, audited inventory of identifier exceptions.
Each non-comment line names one existing production Go file, one exact identifier spelling, its
exact occurrence count, and the reason that exception is allowed: a stable public ID or
compatibility alias, wire vocabulary, the separate Codex hook or agmsg feature, or an explicitly reviewed compatibility boundary. Do not list driver files: their vendor
identifiers are outside the identifier rule, and cross-vendor driver imports are hard failures
rather than inventory exceptions. Do not list test files, directories, or ordinary identifier
symbols with no vendor-name word. Driver imports are never inventory entries. An identifier outside
the inventory fails; a changed occurrence count or an inventory row whose symbol has disappeared
also fails, so stale rows must be removed rather than kept as dead exceptions.

Regenerate the inventory with `go run ./scripts/vendorlint -write-allowlist` rather than writing
entries by hand. The command rebuilds the file and occurrence counts and preserves the reason for
each unchanged file-and-symbol pair. A genuinely new exception receives a `TODO` reason that fails
the lint until a reviewer supplies the architectural reason. Treat every new entry as an
architecture review point, not as a routine way to silence the check.

### The fixture agent's tagged build

A third agent (`panemux-fixture-agent`) is registered only with `-tags panemux_fixture_agent`,
never in shipped binaries (issue #377). `make test-go-fixture-agent` (in `make test-go` and CI)
runs its tests, registry-wide adapter contract tests (`*_MatchTheRegistry`, workdir, summary,
collection prefilter), HTTP route handling, and captures `tasks-fixture-agent.json`. It fails if
any test named in `FIXTURE_AGENT_REQUIRED` does not run or a package matches none.

`make lint-go` vets both builds; its full golangci-lint pass reads tagged files through an explicit
build-tag argument, and its depguard pass also covers the untagged build. `pre-push` vets and tests
touched tagged packages and mirrors the two golangci-lint passes. Coverage, red-check, mutation
(which names ignored tagged files), and the Claude Code `PostToolUse` hook operate on the untagged
build. Task-dashboard E2E runs the tagged
build with a fixture `HOME` and stand-in `ps`/`lsof`/`claude`/`codex` commands that expose only
fixture descendants and verify a detached simulated developer session is never listed
(`make test-screenshots-check`). See [Adding an agent](../backend/agent-registry.md#adding-an-agent).

## Coverage gates

- `make coverage-go` enforces ≥80% combined statement coverage across the packages listed in
  `coverage_packages.txt` (building the frontend first because `cmd/panemux` imports the package
  embedding `frontend/dist`). An entry ending in `/...` includes that package tree; any other
  `./x` entry is exact and does not include child packages. The gate uses a 120-second timeout
  per Go package. CI applies the same threshold to the profile its one
  Go test run writes (`make test-go-ci`, then `make coverage-go-report`): the same packages and
  `-coverpkg`, but under `-race`, so the coverage mode is `atomic` and the timeout is 5 minutes
  per package. Both recipes take the package list from the Makefile's `COVERAGE_PKGS_SH`, which
  `TestCoverageRecipeUsesCoveragePackagesFile` checks. `make coverage-frontend` enforces ≥80% across
  `frontend/src/hooks/`, `schemas/`, and `utils/`.
- The threshold stays at 80% ([D1](../decisions/quality-gateway.md#d1-do-not-raise-the-coverage-threshold-above-80));
  `TestCoverageScopeCoversEveryPackage` fails whenever a new Go package is neither listed in
  `coverage_packages.txt` nor explicitly excluded with a recorded reason in
  `coverage_scope_test.go` (kept in step with the `Makefile` comment above `coverage-go`).
  `TestCoverageRecipeUsesCoveragePackagesFile` verifies that `Makefile`'s `coverage-go` recipe reads
  `coverage_packages.txt` as its single source of truth.
- `COVERAGE_BLOCKS_BASE=origin/main make coverage-blocks` (PR-only, [D8](../decisions/quality-gateway.md#d8-per-block-coverage-gates-the-diff-not-a-baseline))
  re-reads `make coverage-go`'s profile and fails on any unexecuted block covering a changed line.
  Unreachable blocks require `//coverage:exempt <reason>` on the opening line or line above (prefer
  the inline marker over the `coverage-blocks-exempt` label). Excluded packages report **not
  measured**, never covered.
- Same-repository pull request coverage and custom-metric diff comments, plus `main` baseline
  tracking, are reported by `octocov` via `.octocov.yml`; this reporting is informational only and
  does not replace the 80% gates. The custom metrics cover the Frontend coverage breakdown, Go
  unexecuted coverage blocks, axe violation node counts, and Go/Frontend test counts with suite
  execution times; missing inputs omit the affected metric set rather than failing reporting,
  oversized suite-duration input is deterministically capped within only that metric set with a
  warning, and fixed-schema validation plus display-string normalization keep crafted artifacts
  informational
  rather than letting them add `acceptables` or inject multi-line Markdown table content (see
  [CI and releases](ci-and-releases.md#ci-workflows-and-verification-wiring) for the artifact
  contract, `pull_request` trust boundaries, config sanitization, and forked-PR behavior).

## Red-check (`make efficacy`)

- Changed tests must pass at `HEAD` and fail when the branch's implementation diff for their stack
  is reverted ([D4](../decisions/quality-gateway.md#d4-verify-the-test-came-first-after-the-fact-red-check)).
- CI runs it only on pull requests whose title is a `fix` type (`fix:`, `fix(scope):`, `fix!:`),
  read when the run starts
  ([D16](../decisions/quality-gateway.md#d16-mutation-and-red-check-cover-where-a-miss-costs-most)):
  a bug fix claims a test that failed before it. A new title takes effect at the next run (a push,
  a label change, or a reopen), not when it is edited; a title that is no longer `fix` is a
  declaration about the change, reviewed like the `efficacy-exempt` label. Run locally with
  `make efficacy` (defaults to `origin/main`; override with `EFFICACY_BASE`). Not in `make check`
  because it requires a base branch and second run.
- Branches changing no implementation, or changing implementation with no tests (including
  benchmark-only changes), warn/skip rather than failing.
- Legitimate non-red tests (pure refactors, renames, tests pinning unchanged behavior) use
  `//efficacy:exempt <reason>` directly above the test (**reason required**; prefer per-test
  markers over the `efficacy-exempt` PR label).
- The fail-closed check for an implementation move git does not pair runs before per-test
  exemption selection. That stop can be waived only with the PR-level `efficacy-exempt` label
  (`EFFICACY_EXEMPT=1` locally), or avoided by splitting the move into a separate pull request.

## Mutation testing (`make mutation`)

- `MUTATION_BASE=origin/main make mutation` runs pinned `gremlins` (`v0.6.0`, installed separately
  via `go install github.com/go-gremlins/gremlins/cmd/gremlins@v0.6.0`)
  scoped to changed Go lines ([D2](../decisions/quality-gateway.md#d2-mutation-testing-is-scoped-to-the-diff-and-to-pull-requests),
  [D9](../decisions/quality-gateway.md#d9-mutation-findings-require-complete-actionable-verdicts)),
  building `frontend/dist` first and pinning `--timeout-coefficient` and `--workers` to avoid
  contention hiding survivors. `make test-mutation` (in `make check`) tests the script offline with
  fixture reports.
- **Scope**: only changed files under a directory, or equal to a file, listed in
  `mutation_scope.txt` are reported (the domain, the use cases, and the security boundaries;
  [D16](../decisions/quality-gateway.md#d16-mutation-and-red-check-cover-where-a-miss-costs-most));
  files outside it are named and left out. An entry that names no existing path fails the gate.
  gremlins still mutates every changed file, so the scope cuts noise, not run time. Without that
  file every directory is in scope.
- **Verdict handling**: `LIVED` fails; `KILLED` counts decided coverage; `NOT COVERED` and
  `NOT VIABLE` are silent individually; `SKIPPED` (gremlins diff-window approximation) is reported
  without failing individually; `TIMED OUT`, `RUNNABLE`, and any unknown status are **undecided**
  and fail. A run with scoped mutants where zero reached `LIVED`/`KILLED` fails unless every scoped
  mutant has a complete typed waiver. A diff with zero scoped mutants reports `"nothing was
  measured"` without failing. Tagged `panemux_fixture_agent` files ignored by the default build are
  dropped from scope and named.
- **Resolving failures** (in order): add the missing assertion, waive with
  `//mutation:exempt[<TYPE>] <reason>` on the mutated line or line above (kept within 120 chars;
  both `<TYPE>` and `<reason>` are required; multiple types comma-separated; `[*]` is flagged as
  line-wide), or last apply the `mutation-exempt` PR label. Re-running is valid only for `TIMED OUT`.
- **Equivalent vs. unreachable**: Ask *"if the mutant were reachable, would anything be wrong?"*
  `equivalent` survives that test (identical on all possible inputs); `unreachable` does not
  (differs on inputs callers cannot produce, and warrants checking whether the guard is load-bearing).

## Pre-push check selection

`.githooks/pre-push` compares the pushed branch to its remote counterpart (or merge-base with
`origin/main` on first push; deletions select nothing) and checks changed packages/modules
([D14](../decisions/quality-gateway.md#d14-selective-pre-push-checks-and-full-ci)):

| Change | Checks |
|---|---|
| Go (including package `testdata`) | `gofmt -s`, `vet`, pinned `golangci-lint` (checkout cache), the vendor identifier lint, package tests (`-short`, no `-race`; real-tmux tests skip in `-short` and run in `make check` and CI) |
| `coverage_packages.txt` | `cmd/panemux` (`vet`, `golangci-lint`, tests including `TestCoverageScopeCoversEveryPackage`, without falling back to `make check`) |
| `scripts/vendorlint/allowlist.txt` | Vendor identifier lint |
| Package with fixture-agent files | Also tagged `vet` and `make test-go-fixture-agent` over `FIXTURE_AGENT_PKGS` |
| `frontend/src` TypeScript | `tsc --noEmit` and `vitest related` |
| `testdata/api-contract` | Frontend contract test |
| `testdata/autolink-url-validation.json` | `internal/config` package checks and the frontend schema test |
| Shell (`*.sh`) | Matching `scripts/<name>_test.sh` and `TMPDIR` guard |
| `.claude/` | Hook tests (`make test-hooks`) |
| `frontend/screenshots/` or `frontend/e2e/*.sh` | Screenshot fixture tests (`make test-screenshots-check`) |
| `docs/` Markdown or `scripts/docsokf/` | OKF checker and tests (checker Go edits also run vet/lint/tests) |
| Any Markdown | Link check (`make check-docs-links`); `docs/scenarios.md` also runs `make check-scenarios` |

Shared dependencies/config (`go.mod`, `go.sum`, `Makefile`, `.golangci.yml`, `.node-version`,
frontend package/build config, runtime selectors, `.githooks/`), shared root `testdata` outside the
two rows above, or an unknown diff range fall back to full `make check`. The hook clears
repository-scoped Git env vars before nested fixture repos; `make test-pre-push` verifies selection
in CI.

## Accessibility ceilings

`frontend/e2e/a11y.spec.ts` enforces per-rule node ceilings via `frontend/e2e/a11y-ceiling.ts`
against its own isolated fixture (`frontend/e2e/a11y.yml`, port 4178), excluding `.xterm`
([D11](../decisions/quality-gateway.md#d11-the-accessibility-ceiling-is-per-rule-counts-nodes-and-is-lowered-by-hand)).
The task dashboard and its host connection menu are also scanned with every rule held at ceiling 0.

| Page state | Rule | Impact | Ceiling (nodes) |
|---|---|---|---|
| Dashboard | `aria-required-children` | critical | 1 |
| Dashboard | `color-contrast` | serious | 2 |
| Dashboard | `region` | moderate | 7 |
| Pane settings dialog open | `aria-required-children` | critical | 1 |
| Pane settings dialog open | `select-name` | critical | 1 |
| Pane settings dialog open | `color-contrast` | serious | 10 |
| Pane settings dialog open | `region` | moderate | 7 |

Listed rows are existing violations, not approvals: counts may fall and must not rise; unlisted
rules have ceiling 0. To lower a ceiling after a fix:

1. Run `make test-e2e` and read the `a11y[<page state>] ceiling can be lowered` output (also saved
   in `axe-<page state>.txt`).
2. Update `CEILINGS` in `frontend/e2e/a11y-ceiling.ts` and the table above in the same commit.

## Performance benchmarks

`make bench` reports indicative timings without a regression gate (container timings vary up to
~2.9× across identical runs). When a performance issue reflects algorithmic work or allocations
(such as the ring replay buffer), protect it with a deterministic allocation/shape unit test rather
than a wall-clock threshold.

## Sources

- [ISO/IEC 25010:2023 product quality model](https://www.iso.org/standard/78176.html)
- Vladimir Khorikov, *Unit Testing: Principles, Practices, and Patterns*
- [DORA 2025 State of AI-assisted Software Development](https://cloud.google.com/blog/products/ai-machine-learning/announcing-the-2025-dora-report)
- [Claude Code best practices](https://code.claude.com/docs/en/best-practices)
- [gremlins mutation testing for Go](https://github.com/go-gremlins/gremlins)
