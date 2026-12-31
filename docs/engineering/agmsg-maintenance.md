---
type: Runbook
title: "agmsg compatibility maintenance"
description: "Running the agmsg compatibility workflow and reviewing automated pin bump proposals."
---

# agmsg compatibility maintenance

## The agmsg Compatibility Contract Job

`.github/workflows/agmsg-contract.yml` runs Tier 2 of the
[agmsg compatibility contract](../backend/agent-board/agmsg.md#agmsg-compatibility-contract), which
hermetic `make check` cannot run. Every verified run covers three real installation shapes: the
supported floor `v1.3.0` (tag resolution pinned to commit
`3fc7d2b2512e08fde606a52538a34f8d97b0b85c`), the resolved target version, and a store created at the
floor then upgraded to the target through `install.sh --update`. The upgraded-store check first
requires the installed `VERSION` to match exactly the provenance `install.sh` derives from the
verified target checkout (the same git-describe shape for release tags and untagged full-SHA
targets), so a silently no-oping target installer cannot pass.

- **Daily (06:00 UTC / 15:00 JST)**: Resolves the newest stable `vN.N.N` tag via
  `git ls-remote --tags` (excluding `app-v*` and prereleases, peeling annotated tags with `^{}`).
  All subsequent target checkout, install, capture, and upgrade verification use that full SHA;
  failure leaves the pin intact.
- **On every pull request**: `scope` selects changes to `internal/agmsg/`, `scripts/agmsg_contract*`,
  `Makefile`, or this workflow. Relevant PRs use `TestedAgmsgCommit` from the PR checkout as the
  target and run the same floor/target/upgraded-store checks; others report success without
  installation.
- **Manual dispatch**: Accepts a stable tag or full SHA (defaulting to the pinned SHA), resolves
  tags once before installation, runs the same floor/target/upgraded-store checks, and never creates
  a PR.

Successful verification is cached by **target tag, target commit SHA, and supported-floor SHA**
(moved tags recheck; failures are never cached; cached successes still retry proposal creation after
transient GitHub errors; proposal runs only after contract success). Before that cache lookup,
`scope` resolves the floor tag upstream on every run and fails when it no longer matches the pinned
floor commit; the cache key embeds the resolved floor SHA. The PR trigger intentionally
has no `paths:` filter—`scope` and
`contract` always run and report real success/failure (never `skipped`) so `agmsg-contract /
contract` can be configured as a required branch-protection check.

### Bumping the pinned agmsg version

The pin is `agmsg.TestedAgmsgVersion` (`internal/agmsg/agmsg_version.go`) paired with
`agmsg.TestedAgmsgCommit` (`internal/agmsg/tool.go`). After scheduled verification passes,
`scripts/agmsg_contract.py` prepares a `fix: bump pinned agmsg to vN.N.N` PR against `main`:

1. Update both constants for a newer stable release only (never downgrade or follow upstream `main`).
2. Run `capture.sh` against the checked-out SHA in an isolated `HOME` (sanitizing project paths to
   `/tmp/sample-project`), recording raw JSONL, `VERSION`, and `COMMIT`.
3. Fixture tests derive paths and IDs from `TestedAgmsgVersion` and captured data; run full `agmsg`
   and `board` tests while preserving the original `v1.2.0` capture for the ID-order regression.
4. Push `automation/agmsg-vN.N.N` and open its PR with a GitHub App token so PR CI rechecks the
   recorded SHA independently of later tag movement. For newer releases within the same major version
   as `main`'s pin (minor and patch bumps), `open_pr` attaches the `agmsg-automerge` label; major
   releases (such as `v2.0.0`) omit the label and stay manual-review only.

One tag gets at most one proposal (open, closed, and merged PRs deduplicate; a previously pushed
branch whose PR creation failed is reused without force-pushing; deliberately closed proposals are
not reopened; moved tags reverify without rewriting existing proposals; older open proposals are not
auto-closed). A failed canary requires investigation, not an unverified bump.

### Automated merging for same-major bump PRs

`.github/workflows/agmsg-automerge.yml` squash-merges verified same-major agmsg bump PRs without
enabling repository-wide auto-merge or changing branch rulesets for other pull requests:

- Triggered on `workflow_run` (`ci`, `agmsg-contract`, `coverage-blocks`, `efficacy`, `mutation`,
  `scenarios`, `screenshots`, `pr-title`) and `check_suite` completion, filtered at the job level to
  successful events on same-repository `automation/agmsg-v*` branches so unrelated PRs never start a
  runner.
- `agmsg-automerge-verify` runs read-only against trusted `main` code with `GITHUB_TOKEN` (no App
  secrets, never checking out PR code). It verifies that the PR is open, non-draft, targeting `main`,
  bot-authored, labeled `agmsg-automerge`, cleanly mergeable, a newer same-major release, limited to
  the exact 9 pin/fixture files (1-line constant updates in `agmsg_version.go` and `tool.go` matching
  `VERSION.txt` and `COMMIT.txt`), and that all 10 required checks (`ci`, `contract`,
  `coverage-blocks`, `efficacy`, `mutation`, `ledger`, `links`, `retaken`, `validate`, `CodeQL`)
  succeeded with zero pending or failing checks or commit statuses.
- Only when verification returns `eligible=true` does `agmsg-automerge-merge` mint the short-lived
  App token and run `gh pr merge --squash --delete-branch --match-head-commit <SHA>` (so
  `release-please.yml` runs normally on the resulting `main` push and TOCTOU head changes fail
  closed).
- Removing the `agmsg-automerge` label or converting the PR to draft opts out immediately; the
  automation never re-applies the label to an existing PR.

### GitHub App setup (repository owner)

Create a GitHub App with **Contents: read and write** and **Pull requests: read and write**
(Actions/Workflows write and Issues write are not needed: proposals touch only `internal/agmsg/`,
and the `agmsg-automerge` label is pre-created once on the repository), install it on the
repository, and set secrets `AGMSG_BUMP_APP_ID` and `AGMSG_BUMP_APP_PRIVATE_KEY`.

Upstream installation and capture run in a read-only job without App secrets. A separate
publication runner checks out trusted code, validates one bounded JSON artifact (names, regular
files, sizes, JSON shape, and provenance against the independently resolved tag/SHA—applying no
uploaded scripts or executable modes), writes constants/captures, runs full `agmsg` and `board`
tests, and only then mints the short-lived App token (`actions/create-github-app-token`, which
triggers normal PR CI unlike `GITHUB_TOKEN`). Missing secrets report no proposal without failing
contract verification.

### Running it locally

```sh
make test-agmsg-contract AGMSG_PATH=/tmp/agmsg-home/.agents/skills/agmsg
make test-agmsg-contract-upgrade
make test-agmsg-automation
```

For the first command, clone agmsg into a temporary directory, check out the target full SHA, and
install with a throwaway `HOME` and cleared XDG/agent overrides (never into your own skills or
settings; requires `sqlite3`). The upgrade command is opt-in through `PANEMUX_AGMSG_BASE_SOURCE`,
`PANEMUX_AGMSG_BASE_SHA`, `PANEMUX_AGMSG_TARGET_SOURCE`, and `PANEMUX_AGMSG_TARGET_SHA`, each naming
an exact source checkout or full commit; CI sets all four. The last command runs offline Python 3
tests with fake process boundaries and temporary git repositories.
