---
type: Runbook
title: "CI and releases"
description: "GitHub Actions pinning, runner image constraints, Renovate schedules, model-checking and E2E trace jobs, and release recovery runbooks."
---

# CI and releases

For runtime version pins and local toolchain behavior, see
[Runtime and sandbox](runtime-and-sandbox.md). For agmsg compatibility CI and pin proposals, see
[agmsg compatibility maintenance](agmsg-maintenance.md).

## CI workflows and verification wiring

- **Stacked pull requests**: The `pull_request` triggers have no branch filter, so a pull request
  whose base is another feature branch runs `ci`, `sshd`, `mutation`, `efficacy`, `coverage-blocks`,
  `scenarios`, `screenshots`, `model-check`, and `agmsg-contract` like one based on `main`. The
  diff-scoped gates compare against `origin/<base.ref>` (the pull request's own base) from a
  full-history checkout, so a stacked pull request is judged on its own diff.
- **When the pull request below merges**: GitHub retargets the next one to `main`, which sends only
  an `edited` event, and no workflow reruns on it; the results on its head commit were computed
  against the old base. Rebase it onto `main` and push, so `synchronize` reruns every gate against
  `main`, and merge on that run's results. The workflows do not listen to `edited`: each workflow
  cancels its own runs in progress for the same pull request (its concurrency group is the workflow
  name and the pull request number), so an `edited` run started by a description or title change
  would cancel the real gates, and a job skipped on it would count as a passing required check on
  the same head commit.
- **One test run per suite in `ci`**: `make test-go-ci` runs every Go package once with `-race`,
  and the packages in `coverage_packages.txt` with the same `-coverprofile`/`-coverpkg` as
  `make coverage-go`; the `Coverage (Go)` step then only applies the threshold with
  `make coverage-go-report`. The frontend's `test:ci` script measures coverage in the same Vitest
  run and fails below the thresholds `make coverage-frontend` enforces.
- **Code metrics reporting (`octocov`)**: `.octocov.yml` configures Go coverage (`coverage.out`),
  code-to-test ratio, and test execution time across all test steps in the `ci` job (`Test (Go)`,
  `Test (Go, fixture agent)`, `Test (Frontend)`, `Test (runtime contracts)`,
  `Test (agent hooks)`, `Test (sandbox-safe scripts)`,
  `Test and validate the OKF documentation bundle`,
  `Test (pre-push selector, red-check, model-check exporter)`, and `Test (E2E)`). In addition,
  `scripts/octocov_metrics.py` builds four informational custom-metric JSON sets: the Frontend
  coverage summary's Lines/Branches/Functions/Statements percentages, the Go coverage profile's
  unexecuted-block totals (reusing `scripts/coverage_blocks.sh`), per-page-state and total axe
  violation node counts, and Go/Frontend test counts with per-JUnit-suite execution times. The axe
  counts are decoded from the attachments `frontend/e2e/a11y.spec.ts` already writes, so CI's
  Playwright invocation keeps the same `github` and `html` reporters while adding `json`
  (`--reporter=github,html,json` with `PLAYWRIGHT_JSON_OUTPUT_FILE`). Each metric set is
  independent: when its input is absent or malformed (for example because an earlier test step
  failed before writing the Playwright JSON), the generator logs a warning, omits only that set,
  and still exits successfully. If Go/Frontend JUnit input produces more suite-duration rows than
  fit with the fixed count rows in the 256-metric limit, the generator keeps the complete fixed
  counts plus the longest duration rows up to that limit (ties ordered by ecosystem and suite name)
  and logs the omitted-row count as a warning. Generated-set validation is also per set, so one
  invalid set cannot suppress the other valid sets. Before generation it removes the four fixed
  output filenames, so an omitted set cannot reuse a pre-existing file, and it normalizes
  input-derived JUnit suite display names to bounded single-line strings without control or
  Markdown-structure characters. The
  workflow step is also `continue-on-error`, so even an unexpected generator failure leaves
  informational reporting out of the quality gates; its own offline fixtures run through
  `make test-octocov-ci`. `ci` stays at
  `contents: read` (with `persist-credentials: false`), records `outputs.run_attempt` from
  `GITHUB_RUN_ATTEMPT`, and stages an attempt-scoped `octocov-coverage-input-<attempt>` artifact
  via `scripts/octocov_ci.sh stage` (`make test-octocov-ci` covers the helper and workflow
  invariants), copying `coverage.out` only when `Test (Go)` succeeded and emitting a `no-coverage`
  sentinel on failed or skipped `Test (Go)` runs rather than publishing a partial profile. When the
  generator succeeds, staging copies whichever of `frontend-coverage.json`,
  `go-coverage-blocks.json`, `a11y-violations.json`, and `test-suites.json` it wrote under
  `custom-metrics/`; each copied file must be a regular file rather than a symlink, at most
  256 KiB, and valid under `scripts/octocov_metrics_validate.py`. Validation parses the JSON before
  staging or selection, requires the exact fixed top-level metric-set key for the filename, allows
  only the `key`/`name`/`metrics` object and exact metric fields, rejects duplicate object or metric
  keys, `acceptables`, unknown fields, non-numeric or non-finite values, empty or oversized metric
  collections, and unbounded/control/Markdown-structure display or unit strings. Invalid entries are
  omitted individually with a warning, and no other filenames are copied.
  A separate `octocov` job (`needs: ci`, `persist-credentials: false`, `pull-requests: write` and
  `actions: write` for artifact replacement/cleanup on re-runs) downloads and selects strictly
  `needs.ci.outputs.run_attempt` via `scripts/octocov_ci.sh select` (refusing to fall back to an
  older attempt if the latest `ci` attempt missed staging or upload). Selection copies the coverage
  profile and whichever of the same four fixed custom-metrics files are present and valid. Because
  these metrics are informational, neither a successful nor a failed `ci` run requires them, and
  missing, symlinked, oversized, malformed, or schema-invalid entries are skipped rather than
  failing the `octocov` job. The
  preparation step exports only the files present as
  `OCTOCOV_CUSTOM_METRICS_FRONTEND_COVERAGE`, `OCTOCOV_CUSTOM_METRICS_GO_COVERAGE_BLOCKS`,
  `OCTOCOV_CUSTOM_METRICS_A11Y_VIOLATIONS`, and `OCTOCOV_CUSTOM_METRICS_TEST_SUITES`, then downloads
  and verifies pinned `octocov` `v0.83.5` (`OCTOCOV_TARBALL_SHA256`, following the same
  SHA256-verified binary download pattern used in `model-check.yml`), and invokes the binary through
  SHA-pinned GitHub-owned `actions/github-script` (without adding third-party `k1LoW/octocov-action`)
  so the Actions runner injects `ACTIONS_RUNTIME_TOKEN` and `ACTIONS_RESULTS_URL` required for
  `artifact://` storage and viewer page uploads. Event-based
  conditions (`report.if: github.event_name == 'push' && is_default_branch` and
  `comment.if: github.event_name == 'pull_request'`) prevent inverse pull requests from blocking
  `main` baseline writes or receiving `push` comments. On `push` to `main`, `octocov` runs only
  when `ci` succeeds; on `pull_request`, it runs only for same-repository PRs (`fork` PRs skip the
  `octocov` job while `ci` still checks `.octocov.yml` via `make test-octocov-ci`, which requires
  `ruby` and `node` when `CI=true` so YAML parsing and workflow filter checks cannot skip
  silently), still executes after another `ci` step fails so PR comments report coverage whenever
  `Test (Go)` succeeded, and updates a single PR comment (`updatePrevious: true`). Both `push` and
  same-repository `pull_request` runs pass the checked-out `.octocov.yml` through
  `scripts/octocov_ci.sh sanitize-config` (expanding `${GITHUB_REPOSITORY}` and rejecting any
  remaining `$` expansion or `env` reference) so PR changes to `.octocov.yml` are exercised by
  `octocov` for config loading, metric collection, and PR commenting before merge; because
  `report.if` is false on pull requests and `octocov` treats missing metrics as non-fatal without
  `acceptable:`, `make test-octocov-ci` explicitly checks `report.datastores`, `diff.datastores`,
  `coverage.paths`, `codeToTestRatio`, and `testExecutionTime.steps` (against `ci` step names). The
  `Run octocov` step invokes the binary with an explicit `env` allowlist (`CI`, `ALLOWED_PREFIXES`
  `GITHUB_`/`RUNNER_`/`OCTOCOV_CUSTOM_METRICS_`, and required runtime/token keys) inside
  `actions/github-script` while keeping
  `GITHUB_TOKEN` out of the shell preparation step. Note the trust boundaries of keeping `octocov`
  in `ci.yml`
  (`workflow_run` would disconnect `GITHUB_RUN_ID` needed by `testExecutionTime.steps` and the
  `pull_request` event metadata): first, because `pull_request` executes workflow definitions and
  `scripts/octocov_ci.sh` from the pull request merge ref, a same-repository pull request author (who
  already holds branch-push access) controls the steps running with `pull-requests: write` and
  `actions: write`, so `sanitize-config` and the subprocess `env` allowlist limit unintended
  `.octocov.yml` expansion and inherited environment variables rather than isolating credentials
  against workflow or script edits. Second, because `actions/upload-artifact` authenticates with job
  runtime credentials rather than `GITHUB_TOKEN` repository write permissions and GitHub Actions
  Artifacts carry no workflow-run provenance check in `octocov` `v0.83.5`, any pull request
  (including forked pull requests running `ci`) or workflow run able to upload artifacts in the
  repository can plant spoofed `octocov` metadata or baseline artifacts that alter subsequent PR
  diff comments until the next `push` to `main`; accordingly, `octocov` remains informational-only
  with no `acceptable:` gates in `.octocov.yml` and no `acceptables` in generated custom-metric JSON.
  The fixed-schema artifact validation above limits what a crafted input artifact can turn into
  failing gates, malformed metric collections, or multi-line Markdown table content, but it is not
  artifact provenance authentication; the existing `Generate summary` job summary and
  `Makefile`/Vitest coverage gates stay authoritative.
- **One failure does not hide the rest**: after `Build frontend`, every check step in `ci` runs
  even when an earlier one failed (`if: !cancelled()` and a successful build); the job still
  fails.
- **Generated protobuf freshness**: The `ci` job runs `make check-proto-generated` immediately
  after dependency installation. `proto/**` is in the push/pull-request path filter, so a
  schema-only change cannot skip CI.
- **Explicit script and OKF jobs**: Because `ci.yml` and `scenarios.yml` do not invoke `make test`
  or `make check`, CI runs `make test-verify`, `make test-go-toolchain`, `make test-node-toolchain`,
  `make test-golangci-lint`, `make test-golangci-lint-install`, `make test-protoc-install`,
  `make test-depguard-architecture`, `make check-docs-okf`, and
  `make test-docs-okf` explicitly.
  `scripts/docsokf` is included in
  coverage, red-check, and mutation (its package name matches its directory for gremlins v0.6.0,
  with a thin CLI entrypoint in `scripts/docsokf/cmd`).
- **GitHub Actions pinning**: Pin every workflow `uses:` entry to a full commit SHA, never floating
  tags (`@v4`, `@v5`). Resolve tags to exact SHAs before committing; Renovate updates SHA pins in
  explicit reviewable PRs.
- **Dependency updates (Renovate)**: Weekly update PRs run before 09:00 Monday (`Asia/Tokyo`);
  monthly lockfile maintenance runs before 09:00 on the 1st. Covers Go modules, npm dependencies,
  GitHub Actions, and `GOLANGCI_LINT_VERSION` in `Makefile`. Keep automerge disabled unless policy
  changes.
- **Relay tools**: Instance-wide enablement and automatic-update settings live in
  `config.yaml` under `relay`; `TestedAgmsgVersion` and `TestedAgmsgCommit` must stay paired
  ([agmsg maintenance](agmsg-maintenance.md#bumping-the-pinned-agmsg-version),
  [agmsg automatic updating](../backend/relay/agmsg.md#global-automatic-updating-post-apihostsagmsgauto-update)).
- **OpenSSH integration job (`sshd`)**: `ci.yml` sets up the pinned Go and Node versions,
  installs CI dependencies, and runs `make test-sshd` on `ubuntu-24.04` against a Docker container
  (`internal/agmsg/testdata/sshd/Dockerfile`) with real `openssh-server`, `dash` as `/bin/sh`, a
  chatty `~/.bashrc`, and `node` only on the login profile `PATH`. Besides remote installation and
  exec-channel checks, the job runs the real-sshd relay end-to-end test described in
  [testing](testing.md#relay-testing-plan). The target builds the frontend first because compiling
  `cmd/panemux` requires the embedded `frontend/dist`. Locally the Go tests skip when
  `PANEMUX_SSHD_ADDR` is unset so `make check` stays hermetic without Docker.

## Runner images

Workflows run on `ubuntu-latest` (Ubuntu 26.04), except `ci.yml` and `release-please.yml`'s
`goreleaser` job, which stay pinned to `ubuntu-24.04`:

- **Playwright Chromium**: Pinned Playwright 1.59.1 rejects Ubuntu 26.04 (`Playwright does not
  support chromium on ubuntu26.04-x64`; 1.62+ supports it). Do not add Playwright jobs on
  `ubuntu-latest` until upgraded ([#425](https://github.com/tomo-chan/panemux/issues/425)).
- **GNU coreutils `mkdir`**: Ubuntu 26.04's uutils `mkdir` 0.10.0 can report success to concurrent
  creators of a lock directory, breaking Node bootstrap's install lock and `test-node-toolchain` in
  GoReleaser's before-hook. Keep release builds on 24.04 until corrected ([#480](https://github.com/tomo-chan/panemux/issues/480)).
  (uutils multicall `sleep`/`mkdir` issues affecting unit tests were fixed in #423, so
  `coverage-blocks.yml`, `efficacy.yml`, and `mutation.yml` run on 26.04.)
- **`zsh` prerequisite**: Neither image includes `zsh`, required by `internal/app` login-shell
  launch tests under `CI=true` (#445). Every workflow running `internal/app` tests (`ci.yml`,
  `coverage-blocks.yml`, `efficacy.yml`, `mutation.yml`, and `release-please.yml`'s `goreleaser`
  job) must install `zsh` via `apt-get` first.

## Model-checking job

`.github/workflows/model-check.yml` is path-filtered (not a branch-protection required check) and
runs two formal-verification jobs outside `make check`:

- **`alloy`**: Checks every `docs/models/*.als` model and requires all `check` commands to return `UNSAT`.
- **`tlc`**: Runs Tier 2 (`make model-check`) over `spec/agentboard/*.tla` and verifies zero diff
  against committed transition tables under `internal/board/testdata/`
  ([State-machine model checking](testing.md#state-machine-model-checking)).

Both jars are version-pinned and SHA256-checksummed (`TLA_TOOLS_VERSION`, `TLA_TOOLS_JAR_SHA256`).
A TLC invariant violation indicates a spec or design defect; a non-empty table diff means the spec
and committed table drifted—regenerate with `make model-check-write` and commit (never hand-edit).
`make test-model-check` runs on every PR in `ci.yml` to verify the exporter offline.

## E2E failure traces

CI runs Playwright with one retry (`trace: 'on-first-retry'`). When `Test (E2E)` fails, CI uploads
`frontend/test-results/` and `frontend/playwright-report/` as the `e2e-traces` artifact (7-day
retention; no upload on pass or first-attempt-only flakes; warns rather than fails if directories
are absent):

```sh
gh run download <run-id> -n e2e-traces -D /tmp/e2e-traces
cd frontend && npx playwright show-report /tmp/e2e-traces/playwright-report
cd frontend && npx playwright show-trace /tmp/e2e-traces/test-results/<test>-retry1/trace.zip
```

## Release workflow

### Recovering a failed release build

Dispatch `release-please.yml` manually with `release_tag` after merging any workflow fix to `main`:

```sh
gh workflow run release-please.yml --ref main -f release_tag=v0.27.0
```

- Both push and manual recovery resolve the existing draft release inside the `goreleaser` job
  (`contents: write`), requiring matching name/tag, an empty asset list, and a full commit SHA in
  `target_commitish`. Both check out that recorded SHA, verify `HEAD`, refuse moved tags, and
  serialize per tag via concurrency group (a newer pending dispatch can supersede an older pending
  one; active uploads are not cancelled).
- The current workflow supplies runner setup; the recorded release SHA supplies source, runtime
  pins, GoReleaser config, and full `make check`. Recovery does not re-run release-please.
- Manual recovery passes `--draft`: inspect the four panemux archives, four panemux-agent archives and `checksums.txt`, then
  publish manually (push releases publish automatically).
- If a prior run partially uploaded assets, confirm the release is still a draft and delete every
  asset (including `checksums.txt`) with `gh release delete-asset <tag> <asset-name>` before
  retrying; GoReleaser does not replace existing assets, and never move an already-published tag.

### release-please handling

- Releases start as drafts (`"draft": true`), and GitHub tags a draft only when it is published,
  so `release-please-config.json` sets `"force-tag-creation": true` (release-please 17.2.0 or later)
  to tag at creation. Without it, the run that creates a draft cannot find the previous release and
  opens a release PR listing the whole history.
- Never manually close a release-please PR; doing so leaves `release-please--branches--main` stale
  and causes future PRs to include historical commits.
- Version bumps update `.release-please-manifest.json` plus `extra-files` in
  `release-please-config.json` (`frontend/package.json` `$.version`, `frontend/package-lock.json`
  `$.version` and `$.packages[""].version`). Add any new version-bearing file to `extra-files`.

### Overriding a proposed version

Add label `release-as: x.y.z` to the open release PR before merging, or include `Release-As: x.y.z`
in a commit footer on `main`.

### Recovering from a stale internal branch

Close the incorrect release PR first, then reset the tracking branch:

```sh
gh pr close <release-pr-number>
git push origin origin/main:refs/heads/release-please--branches--main --force
```
