---
type: Decision
title: "Quality gateway decisions"
description: "Design rationale for quality gateway decisions D1–D16, checkout-local lint caches, lint binary acquisition, and worktree-aware agent hooks."
---

# Quality gateway decisions

Current gates and contracts live in [Quality gates](../engineering/quality-gates.md) and
[DEVELOPMENT.md](../../DEVELOPMENT.md).

## D1: Do not raise the coverage threshold above 80%

Recorded 2026-08-28. Raising coverage invites tautological tests that meet a number while reducing
regression protection and refactoring resistance. Keep 80% as a lower bound and strengthen measured
scope. See [Coverage gates](../engineering/quality-gates.md#coverage-gates).

## D2: Mutation testing is scoped to the diff and to pull requests

Recorded 2026-08-28. Whole-repository mutation gates start red on existing survivors and false
positives. Diff and PR scope asks authors about changes they can act on. Faster tooling (a
whole-module run took ~14 minutes, not hours) does not eliminate the existing-survivor problem.
See [Mutation testing](../engineering/quality-gates.md#mutation-testing-make-mutation).

## D3: Consolidate gates rather than adding them

Recorded 2026-08-28. Independent route-test inventories let new routes be forgotten in several
places. One route authority plus an exhaustive integration check removes the forgetting path instead
of adding another gate.

## D4: Verify "the test came first" after the fact (red-check)

Recorded 2026-08-28. TDD chronology cannot be reconstructed reliably, so changed tests are verified
by passing at `HEAD` and failing when the implementation diff for their stack is reverted. Per-case
verdicts (via Go test names and frontend JSON reports) stop one honest test from vouching for
tautological siblings. Benchmarks are excluded (a branch with only benchmarks warns rather than
proving anything); unbuildable `HEAD`, runs where every selected test is skipped or unrunnable,
missing prerequisites, and unavailable worktrees fail; implementation-only refactors warn; per-test
and PR-label exemptions remain explicit and visible. See [Red-check](../engineering/quality-gates.md#red-check-make-efficacy).

## D5: The author does not grade its own work

Recorded 2026-08-28. Authors retain discarded approaches in context; fresh reviewers read the diff
without that bias. Review stays non-blocking because adversarial reviewers can invent gaps and
encourage unnecessary abstraction or impossible-case tests.

## D6: The Stop hook does not run everything

Recorded 2026-08-28. Running all of `make check` on every Stop sacrifices fast feedback and
encourages bypass. Keep turn-local formatting and targeted tests in the Stop hook; full-suite
verification belongs to CI or an explicit manual run (see [D14](#d14-selective-pre-push-checks-and-full-ci)).

## D7: The ledger is cross-checked, not just required

Recorded 2026-08-30. A required scenario row can still go stale when its test moves or disappears.
`make check-scenarios` resolves claimed paths and Go test names to catch stale coverage, with
regression tests for path-like false positives. See [Scenario coverage](../scenarios.md).

## D8: Per-block coverage gates the diff, not a baseline

Recorded 2026-08-30. Repository-wide zero-block gates start red on existing uncovered blocks and
flake on concurrent blocks. Diff-scoped per-block coverage starts green without maintaining a
baseline ceiling; excluded packages report not measured rather than covered, and inline exemptions
require reasons. See [Coverage gates](../engineering/quality-gates.md#coverage-gates).

## D9: Mutation findings require complete, actionable verdicts

Recorded 2026-09-15. Mutation became blocking after three warning stages established typed,
reasoned waivers (so tuning constants and unreachable error paths do not force tautologies),
explicit classification of every status (`KILLED`, `NOT COVERED`, `NOT VIABLE`, `SKIPPED`,
`TIMED OUT`, `RUNNABLE`), an explicit measured denominator, and pinned workers/timeouts to prevent
contention from hiding survivors. When scoped mutants exist and every one is undecided, uncovered,
or skipped, the run fails unless every scoped mutant carries a complete typed, reasoned waiver;
having no changed implementation or zero scoped mutants is a legitimate no-measurement outcome and
is reported explicitly without failing.

The initial whole-module measurement (`d42e406`) found 108 surviving mutants in code reported as
covered by per-block coverage (45 boundary values, 26 other logic, 25 error branches, 12 tuning
constants), proving execution coverage and mutation testing are complementary. Clearing boundary
survivors (issue #190) established the equivalent-versus-unreachable check (*"if the mutant were
reachable, would anything be wrong?"*) after an `endConn` guard (`active > 0`) initially marked
equivalent turned out to protect a real defect, and motivated type-scoped waivers because marked
lines routinely carry additional mutant types. See
[Mutation testing](../engineering/quality-gates.md#mutation-testing-make-mutation).

## D10: Contract fixtures are rewritten on every run, not diffed against

Recorded 2026-09-03. Golden comparison in Go stops before stale frontend schemas see a changed
response. Go rewrites captured fixtures before frontend Zod validation, and parsed output must
equal the capture so renamed optional keys are not silently stripped. Re-capture tests verify
absence of machine paths and deterministic ordering.
See [API contract fixtures](../engineering/testing.md#api-contract-fixtures-testdataapi-contract).

## D11: The accessibility ceiling is per rule, counts nodes, and is lowered by hand

Recorded 2026-09-03. Total violation counts let one fix hide a new violation kind. Per-rule node
ceilings run against an isolated server/fixture so other E2E tests cannot perturb counts, and lower
counts pass with manual lowering instructions rather than failing on improvements.
See [Accessibility ceilings](../engineering/quality-gates.md#accessibility-ceilings).

## D12: A model checker's output is checked in; the checker itself is not in `make check`

Recorded 2026-09-21. Checking in TLC's full transition table lets hermetic Go tests replay
implementation conformance without requiring a JDK/jar in `make check`, while avoiding a
handwritten reference model that could drift. A separate job checks spec/export drift, and the
per-key bound comes from configuration (not observed states) so truncated exports are rejected.
See [State-machine model checking](../engineering/testing.md#state-machine-model-checking).

## D13: Capability probes skip locally and fail in CI

Recorded 2026-10-08, issue #315. The macOS Claude sandbox can deny PTYs, sockets/tmux, `ps`, and
`dscl`, while broad socket or git-config permissions were rejected as unsafe. Tests probe
capabilities once and skip with actual errors locally, while CI fails on the same missing
capability. Screenshot capture and temporary-file allocation fail closed everywhere.
See [Claude Code sandbox](../engineering/runtime-and-sandbox.md#claude-code-sandbox) and
[Temporary-file discipline](../../DEVELOPMENT.md#temporary-file-discipline).

## D14: Selective pre-push checks and full CI

Recorded 2026-10-09, issue #335; refined 2026-12-09, issue #597. Running the full suite on every push
penalized small changes. The pre-push hook checks only the pushed range (falling back to
`make check` whenever scope cannot be narrowed safely), while CI and manual `make check` own the
full suite, race detection, and importers. Pre-push runs `go test -short` so slow,
environment-dependent real-tmux integration tests skip locally during push while still running in
`make check` and CI. The Go coverage package list lives in `coverage_packages.txt` rather than
inline in `Makefile`, so adding a package updates that file and triggers cmd/panemux's scope
tests instead of forcing a full `make check` fallback on `Makefile` edits. See
[Pre-push check selection](../engineering/quality-gates.md#pre-push-check-selection).

## D15: Every pull request runs CI, stacked ones included

Recorded 2026-12-10. The workflows ran on `pull_request` only for pull requests based on `main`, so
in a stack of pull requests every one after the first got no gate run, and the gates first saw its
change after the lower ones merged. The branch filter is gone from every `pull_request` trigger;
the diff-scoped gates already compared against the pull request's own `base.ref`. A base change
(the pull request below merging) sends only `edited`, and the workflows deliberately do not listen
to it: each workflow cancels its own runs in progress for the same pull request (its group is the
workflow and the pull request number), so an `edited` run from a description edit would cancel the
real gates or leave a skipped job that counts as a passing required check, turning a failing gate
green. Instead, a retargeted pull request is rebased onto `main` and pushed before it merges, and
merges on that run. In the same change `ci` runs each suite once: the Go tests with `-race` also
write the coverage profile, and Vitest measures coverage in its one run. The coverage packages,
`-coverpkg`, and thresholds are unchanged. Two things differ from `make coverage-go`: `-race` makes
the coverage mode `atomic` rather than `set`, which records the same statements as executed, and
the per-package timeout is 5 minutes for the slower race build. The cost removed was a second full
run of both suites in every `ci` job. See
[CI workflows and verification wiring](../engineering/ci-and-releases.md#ci-workflows-and-verification-wiring).

## D16: Mutation and red-check cover where a miss costs most

Recorded 2026-12-10. A refactoring that moves code onto new layers changes many lines without
changing behavior. Run over every changed line, mutation reports each moved adapter's constants and
error paths again (D9 measured a third of survivors as ones nobody should fix), and the red-check
asks moved tests to fail without an implementation that only moved. Both gates stay, narrowed to
where they answer a real question. Mutation reports on the directories and files listed in
`mutation_scope.txt`: the domain and use-case layers as they are created, and the security
boundaries `docs/security/overview.md` maps (request guard and bearer auth, configuration
validation, shell and tmux handling, SSH paths, `known_hosts`, `ssh_config` and host execution,
loopback forwarding, URL opening, task launch, the Codex hook, preview serving, and the Agent
Board's relay and agmsg writes). `internal/commandcenter`, also on that map, is left out: stage 1.5
of the architecture plan removes it whole, so a survivor there would be fixed in code about to be
deleted. An entry that names no existing path fails the gate, so a rename cannot quietly empty it.
This narrows what is reported, not what gremlins runs: gremlins still mutates every changed Go
file, so the time a run takes does not fall. The red-check runs on pull requests whose title is a
`fix` type (`fix:`, `fix(scope):`, `fix!:`), where a test that failed before the change is the
claim being made. The title is read when a run starts. Following D15 no `edited` event starts one,
so a new title takes effect at the next run, whatever starts it: a push, a label change, or a
reopen. A title that is not `fix` at that run takes the pull request out of scope, so a failed
red-check can turn green without a push; that is a declaration about the change, as heavy as the
`efficacy-exempt` label, and reviewed the same way. Elsewhere `coverage-blocks` still requires
every changed block to run, and the unit and E2E suites still run in full. See
[Red-check](../engineering/quality-gates.md#red-check-make-efficacy) and
[Mutation testing](../engineering/quality-gates.md#mutation-testing-make-mutation).

## Benchmark measurements inform allocation tests rather than timing gates (2026-09, issue #193)

Repeated `make bench` runs on identical binaries varied by up to ~2.9× on shared containers, so
wall-clock timing thresholds would create a noisy gate. Replacing the slice replay buffer with a
ring (`internal/session/replay_buffer.go`) eliminated ~598 KB/op of steady-state copy allocations;
regression protection relies on deterministic zero-allocation unit tests
(`TestManagedSession_Publish_SteadyStateDoesNotCopyTheReplayWindow`,
`TestReplayBuffer_SteadyStateAppendDoesNotAllocate`) rather than timing baselines. See
[Performance benchmarks](../engineering/quality-gates.md#performance-benchmarks).

## golangci-lint caches inside each checkout (2026-10-09, issue #325)

`make lint-go` derives its cache root from the checkout's own `.cache/golangci-lint/` and
overrides any inherited environment variable so concurrent worktrees cannot share stale findings or
rely on unpredictable sandbox fallbacks. The fixture-tag and untagged lint passes share that root,
and the shared invocation wrapper passes explicit non-empty `GOFLAGS` values so neither exported nor
persistent tag flags can change the two build selections the gate intends to run. Failure to create
the cache directory errors out.

## golangci-lint uses golangci/golangci-lint's cache fix and binary distribution (2026-12-25, PR #660)

The earlier per-build cache directories separated only the fixture-tag dimension. They did not
cover persistent `GOENV` settings or the `CGO_ENABLED`, `GOOS`/`GOARCH`, and `GOEXPERIMENT` file
selection dimensions. golangci/golangci-lint fixed the underlying cache aliasing in v2.16.0
(#6918 salts the cache with `GOOS`/`GOARCH`; #6919 hashes compiled and ignored files separately),
so panemux uses v2.16.0 and no longer adds its own cache partitioning. Shared-cache probes covered
persistent `GOENV` `GOFLAGS`, `CGO_ENABLED`, `GOOS`/`GOARCH`, and `GOEXPERIMENT=jsonv2`; after a
selection without the violation, the selection including it reported the depguard finding from the
same cache in every probe. The two lint passes remain because they control which build selections
the gate runs, not because the cache needs them. Their `GOFLAGS` values are explicit and non-empty
(`-tags=panemux_fixture_agent` and `-tags=`): Go treats an empty process `GOFLAGS` as unspecified,
so merely clearing it still allowed a persistent `GOENV` file to retag the untagged pass.

v2.16.0 requires Go 1.26 or newer to compile from source, while panemux's exact runtime remains Go
1.25.0. The
[golangci-lint installation guide](https://golangci-lint.run/docs/welcome/install/local/)
recommends official binary releases and does not guarantee `go install`, so `make lint-go-deps`
downloads the pinned official archive instead. The installer verifies the release SHA256 before
extraction, requires the extracted binary to be a regular non-symlink file, checks its startup
version, refuses every destination symlink including a dangling one, and publishes atomically inside
the checkout; it does not add a parallel Go toolchain pin or override.

## Agent hooks check the checkout that holds the change (2026-10-11, issue #350)

Hooks may run from `main` while edits belong to a worktree. Git top-level/prefix resolution selects
the edited checkout (requiring the same common `.git` directory; unrelated repositories get
formatting only), and streaming `gofmt` avoids treating a worktree `.git` file as a directory.
Branch-owned hook delegation was rejected so checks cannot be altered by the branch under review.
