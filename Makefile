# Applies before $(shell go env ...) as well as recipes and their children.
override SHELL := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))/scripts/runtime-shell.sh

.PHONY: all build build-frontend build-backend dev clean run install-deps install-deps-ci install-hooks test-install-hooks test-pre-push test-tmpdir-guard test-golangci-lint-cache test-golangci-lint test-golangci-lint-install test-depguard-architecture test-require-pty test-octocov-ci \
        test-node-toolchain test-go-toolchain test test-go test-go-fixture-agent test-frontend test-e2e test-agmsg-contract test-agmsg-contract-upgrade test-sshd test-hooks test-efficacy efficacy \
        proto-deps generate-proto check-proto-generated test-protoc-install \
        test-scenarios-check check-scenarios check-docs-links test-docs-links check-docs-okf test-docs-okf screenshots test-screenshots-check \
        coverage-blocks test-coverage-blocks \
        mutation test-mutation bench \
        model-check model-check-write test-model-check \
        fmt fmt-go fmt-check-go \
        lint lint-go lint-go-deps lint-frontend \
        coverage coverage-go coverage-go-report test-go-ci coverage-frontend \
        check release-snapshot package

GOLANGCI_LINT_VERSION := v2.16.0

# Keep the pinned golangci-lint in this checkout, never at a caller-dependent
# GOBIN/GOPATH path. `make lint-go-deps` installs the official release binary
# there after SHA256 verification; invoking this exact path prevents an
# unrelated golangci-lint earlier on PATH from silently linting with the
# wrong version.
GOLANGCI_LINT_BIN := $(CURDIR)/.cache/tools/golangci-lint/golangci-lint

# protoc cannot be a Go tool because it is a C++ binary. Keep it in a
# versioned checkout-local directory after the same style of verified release
# download as golangci-lint. The two Go plugins are module-pinned Go tools;
# these checkout-local binaries only make them visible to protoc under the
# plugin names it execs.
PROTOC_VERSION := 37.1
PROTOC_ROOT := $(CURDIR)/.cache/tools/protoc/$(PROTOC_VERSION)
PROTOC_BIN := $(PROTOC_ROOT)/bin/protoc
PROTOC_GEN_GO_BIN := $(CURDIR)/.cache/tools/protoc-gen/protoc-gen-go
PROTOC_GEN_GO_GRPC_BIN := $(CURDIR)/.cache/tools/protoc-gen/protoc-gen-go-grpc
HOSTAGENT_PROTO := proto/panemux/hostagent/v1/hostagent.proto

# ── Dependencies ──────────────────────────────────────────────────────────────

install-deps: lint-go-deps proto-deps install-hooks
	cd frontend && npm install
	go mod download

install-deps-ci: lint-go-deps proto-deps
	cd frontend && npm ci
	go mod download

install-hooks:
	sh scripts/install_hooks.sh


# ── Protocol buffers ──────────────────────────────────────────────────────────

proto-deps:
	@sh '$(CURDIR)/scripts/protoc_install.sh' '$(PROTOC_VERSION)' '$(PROTOC_ROOT)'
	@mkdir -p '$(CURDIR)/.cache/tools/protoc-gen'
	go build -o '$(PROTOC_GEN_GO_BIN)' google.golang.org/protobuf/cmd/protoc-gen-go
	go build -o '$(PROTOC_GEN_GO_GRPC_BIN)' google.golang.org/grpc/cmd/protoc-gen-go-grpc

generate-proto: proto-deps
	'$(PROTOC_BIN)' \
		--proto_path=proto \
		--proto_path='$(PROTOC_ROOT)/include' \
		--plugin=protoc-gen-go='$(PROTOC_GEN_GO_BIN)' \
		--plugin=protoc-gen-go-grpc='$(PROTOC_GEN_GO_GRPC_BIN)' \
		--go_out=. --go_opt=module=panemux \
		--go-grpc_out=. --go-grpc_opt=module=panemux \
		'$(HOSTAGENT_PROTO)'

# The generated files are committed so building panemux does not require protoc.
# CI runs this target after regeneration; a difference means the schema and the
# committed generated package drifted.
check-proto-generated: generate-proto
	@git diff --exit-code -- internal/hostagent/hostagentpb >/dev/null || { \
		echo "generated protobuf files are stale; run make generate-proto" >&2; exit 1; \
	}


# ── Tests ─────────────────────────────────────────────────────────────────────

test: test-agmsg-automation test-verify test-node-toolchain test-go-toolchain test-go test-frontend test-hooks test-pre-push test-tmpdir-guard test-install-hooks test-golangci-lint-cache test-golangci-lint test-golangci-lint-install test-protoc-install test-depguard-architecture test-require-pty test-octocov-ci test-efficacy test-scenarios-check test-docs-links test-screenshots-check \
      test-coverage-blocks test-mutation test-model-check test-docs-okf

.PHONY: test-agmsg-automation
test-agmsg-automation:
	@if command -v python3 >/dev/null 2>&1; then \
		python3 -B scripts/agmsg_contract_test.py; \
	elif [ -n "$$CI" ]; then \
		echo "python3 is required for agmsg automation tests in CI" >&2; exit 1; \
	else echo "SKIP agmsg automation tests: python3 unavailable"; fi

test-node-toolchain:
	sh scripts/node_toolchain_test.sh

test-go-toolchain:
	sh scripts/go_toolchain_test.sh

test-go:
	go test ./... -v -race
	@$(MAKE) --no-print-directory test-go-fixture-agent

# The fixture agent (issue #377) is registered only in a build with
# FIXTURE_AGENT_TAG, which no shipped binary has. This run selects the fixture
# agent's own tests and the registry-wide contract tests, and writes the one
# contract fixture only it can capture; the tests that pin the shipped agents
# run untagged above. Each FIXTURE_AGENT_REQUIRED test (<package>:<test>) must
# be among those the pattern selects, so a renamed contract test fails the run
# rather than dropping out of it, and so does a package none of it matches.
# This suite covers internal packages only; it needs no embedded frontend assets.
FIXTURE_AGENT_TAG := panemux_fixture_agent
FIXTURE_AGENT_PKGS := ./internal/agent ./internal/adapters/paneagents ./internal/app ./internal/api ./internal/server ./internal/adapters/drivers/fixture
FIXTURE_AGENT_RUN := ^Test(FixtureAgent|[A-Za-z]+_MatchTheRegistry$$|SummaryAdapters_Contract$$|CollectPrefilter_CoversEveryTaskRule$$|RegisteredDefinitionsAreValid$$|WorkdirAdaptersMatchDeclarations$$|APIContractFixtures_FixtureAgent$$)
FIXTURE_AGENT_REQUIRED := \
	./internal/adapters/paneagents:TestWorkdirAdaptersMatchDeclarations \
	./internal/agent:TestRegisteredDefinitionsAreValid \
	./internal/app:TestCollectAdapters_MatchTheRegistry \
	./internal/app:TestLaunchAdapters_MatchTheRegistry \
	./internal/app:TestSummaryAdapters_MatchTheRegistry \
	./internal/app:TestSummaryAdapters_Contract \
	./internal/app:TestCollectPrefilter_CoversEveryTaskRule \
	./internal/api:TestFixtureAgent_ResumeIsRefusedAndRunsNothing \
	./internal/server:TestAPIContractFixtures_FixtureAgent

test-go-fixture-agent:
	@listed=$$(for pkg in $(FIXTURE_AGENT_PKGS); do \
		go test -tags '$(FIXTURE_AGENT_TAG)' -list '$(FIXTURE_AGENT_RUN)' "$$pkg" | sed -n "s|^Test|$$pkg:Test|p" || exit 1; \
	done) || exit 1; \
	for pkg in $(FIXTURE_AGENT_PKGS); do \
		printf '%s\n' "$$listed" | grep -q "^$$pkg:" || \
			{ echo "test-go-fixture-agent: no test in $$pkg matches $(FIXTURE_AGENT_RUN)" >&2; exit 1; }; \
	done; \
	for required in $(FIXTURE_AGENT_REQUIRED); do \
		printf '%s\n' "$$listed" | grep -qxF "$$required" || \
			{ echo "test-go-fixture-agent: $$required is not among the tests it runs" >&2; exit 1; }; \
	done
	go test -tags '$(FIXTURE_AGENT_TAG)' -race -v -run '$(FIXTURE_AGENT_RUN)' $(FIXTURE_AGENT_PKGS)

test-frontend:
	cd frontend && npm test

# Skipped, with a message, where no pseudo-terminal can be opened (the Claude
# Code sandbox): every pane panemux starts needs one. CI never skips it.
test-e2e:
	@status=0; sh scripts/require_pty.sh skip 'make test-e2e' || status=$$?; \
	if [ "$$status" -eq 3 ]; then exit 0; elif [ "$$status" -ne 0 ]; then exit "$$status"; fi; \
	cd frontend && npm run test:e2e

# ── Documentation screenshots (not a gate) ────────────────────────────────────
#
# Regenerates docs/images/*.png from a real panemux run with placeholder
# content (frontend/screenshots/). Not part of `make check`: it rewrites
# tracked images, and a pixel diff caused by a font or browser update is not
# a failure. Run it after a UI change the README images show, and commit the
# images it writes. It needs a pseudo-terminal and tmux, which the Claude Code
# sandbox denies, so it is run outside the sandbox.
screenshots:
	sh scripts/require_pty.sh fail 'make screenshots'
	cd frontend && npm run screenshots

# Whether a pull request that changes what the screenshots show retook them is
# decided in CI (.github/workflows/screenshots.yml) from the pull request's
# diff, by scripts/screenshots_check.sh. These are that checker's own tests,
# and those of the capture's staging helpers (frontend/screenshots/).
test-screenshots-check:
	sh scripts/screenshots_check_test.sh
	sh frontend/screenshots/screenshots-env_test.sh

# ── Performance observation (not a gate) ──────────────────────────────────────
#
# Performance efficiency is one of the two ISO 25010 characteristics
# docs/engineering/quality-gates.md records as measurement-only. These benchmarks
# are the first measurement of it: terminal output throughput and replay-buffer
# cost (internal/session), and one live host-task collection script run
# (internal/adapters/hostlink).
#
# Deliberately NOT in `make check` and deliberately asserting nothing. Roadmap
# item 7 of issue #180 is explicit that this stage is measure-only — a
# threshold guessed at now would be a number nobody trusts, and an untrusted
# gate is worse than none. Freeze one once a few runs' worth of data exists.
#
# Use -count for anything you intend to read: on a shared container the publish
# rows move by up to 2.9x between runs of the same binary, so a single run says
# almost nothing. The whole suite is ~35s at the default benchtime and ~3min at
# -count 5.
#
#   make bench
#   make bench BENCH_ARGS='-count 5'                 # medians and a spread
#   make bench BENCH_ARGS='-benchtime 3s -count 5'   # slower, steadier
BENCH_ARGS ?=
bench:
	go test ./internal/session/ ./internal/adapters/hostlink/ -run '^$$' -bench . -benchmem $(BENCH_ARGS)

# ── Scenario ledger (gates G0 / G5) ───────────────────────────────────────────
#
# Resolves every path and Go test name that an `auto` row in docs/scenarios.md
# claims, and fails when one does not exist. The ledger's own rule already says
# a silently absent row is not a legitimate answer; this closes the failure that
# rule never anticipated — a row naming a test that has since been renamed,
# moved or deleted. Such a row reads as coverage and is worth nothing.
#
# Hermetic and fast, so it sits inside `make check`.
check-scenarios:
	sh scripts/scenarios_check.sh

# The checker's own tests. Its value rests on its false-positive rate — it
# reads prose, which is full of things shaped like paths that are not — so both
# directions are asserted.
test-scenarios-check:
	sh scripts/scenarios_check_test.sh

# ── Documentation links (gate G0) ─────────────────────────────────────────────
#
# Every relative link in this repository's markdown must reach something that
# exists, its `#fragment` must match a real heading, and its label must not
# name a file other than the one it opens.
#
# The third is what a plain link checker leaves out and what a documentation
# split actually breaks: the rewrite changes targets and leaves labels behind,
# so a reader is told to open security.md and lands in security/auth.md, and
# nothing about the rendered page looks wrong. #248 shipped 41 of those and two
# broken anchors, in a pull request whose description said every link had been
# checked by hand. That is the measurement this gate exists on.
#
# Hermetic, needs only sh/awk/find, under a second, so it sits inside
# `make check`.
check-docs-links:
	sh scripts/docs_links_check.sh

# The checker's own tests, including the multi-line-label case that is the
# reason it reads whole files rather than lines.
test-docs-links:
	sh scripts/docs_links_check_test.sh

# OKF metadata and index structure use the existing YAML parser; relative
# links and anchors remain the responsibility of check-docs-links.
check-docs-okf:
	go run ./scripts/docsokf/cmd

test-docs-okf:
	go test ./scripts/docsokf -v

# ── Efficacy: red-check (gate G4(b)) ──────────────────────────────────────────
#
# Asserts decision D4 (docs/decisions/quality-gateway.md): a test this branch changed must FAIL when this branch's
# implementation diff is reverted. That is the strongest possible mutation —
# remove the implementation entirely — and it catches the two shapes the other
# gates are blind to: a tautological test, and a test written after the fact.
#
# Every changed test is judged on its own, in two phases: pass at HEAD, then
# fail against the revert. One invocation over the whole set would be a weaker
# rule, since `go test` goes red if any single member does.
#
# Deliberately OUTSIDE `make check`. It needs the base branch, a scratch
# worktree and a second test run, which is a pull-request-shaped cost rather
# than an every-turn one — the same reasoning that keeps mutation testing (D2)
# and the agmsg contract out of the local gate. It runs as its own PR CI job.
#
#   make efficacy                          # against origin/main
#   EFFICACY_BASE=origin/develop make efficacy
#   EFFICACY_EXEMPT=1 make efficacy        # documented escape hatch; say why in the PR
efficacy:
	sh scripts/efficacy.sh

# The red-check's own tests. Unlike `make efficacy` these are hermetic — they
# drive the script against throwaway git repositories — so they belong in
# `make test` alongside everything else.
test-efficacy:
	sh scripts/efficacy_test.sh

# ── Per-block coverage (gate G4(d), issue #164) ───────────────────────────────
#
# The statement percentage below cannot see a whole `if err != nil { ... }`
# body that no test ever enters: the happy path around it carries the function
# past 80% on its own. Issue #164 found 28 such branches by hand. This reads
# the same coverage.out and reports every block whose execution count, SUMMED
# across the profile's duplicate entries for it, is zero.
#
# Two shapes, and the difference matters:
#
#   make coverage-blocks                                  # report, exits 0
#   COVERAGE_BLOCKS_BASE=origin/main make coverage-blocks # gate, exits 1 on a finding
#
# The gate speaks only about blocks covering a line the branch changed. The
# repository has ~275 unexecuted blocks today, so a gate over all of them would
# start red — and docs/engineering/quality-gates.md principle 4 is that a gate which
# starts red gets routed around, taking the working gates with it. Diff-scoped,
# it starts green and stays cheap. Same reasoning as decision D2 (docs/decisions/quality-gateway.md).
#
# Outside `make check` for the reason `make efficacy` is: it needs the base
# branch. It runs as its own pull-request CI job.
coverage-blocks: coverage-go
	sh scripts/coverage_blocks.sh

# The reporter's own tests, hermetic like the red-check's: fixture profiles and
# throwaway git repositories, no `go test` run needed.
test-coverage-blocks:
	sh scripts/coverage_blocks_test.sh

# ── Mutation: would the tests notice? (gate G4(c)) ────────────────────────────
#
# The last of the four G4 questions, and the one the other three cannot answer.
# (a) asks what percentage of statements ran, (d) asks whether a block on a
# changed line ran at all, (b) asks whether a CHANGED TEST fails without its
# implementation. This asks whether the tests would notice changed code
# behaving differently — and #180's measurement found 108 mutants in this
# repository that survive every test, all of them in code (d) reports as
# covered.
#
# A GATE: a mutant on a changed line that survives, or that reaches no verdict,
# exits 1. Stage 4 of item 6's four, and it warned through the first three.
# 34% of the measured survivors are ones nobody should "fix" — buffer sizes and
# timeout constants whose killing test would be a tautology — so failing on
# them from the start would have made this wrong more often than right, which
# is how a gate loses the credibility the working ones depend on (principle 4).
# What changed is that those survivors now have a per-type waiver to go to
# (#236), a mutant with no verdict can no longer be dropped silently (#235),
# and the size of a red run is known — about 5 mutants per 317 changed lines
# (#237). Decision D9 in docs/decisions/quality-gateway.md carries the
# measurements.
#
# SKIPPED is the exception and does not fail on its own: gremlins sets it from
# its own diff, whose changed-line arithmetic is an approximation, so it is two
# diff implementations disagreeing rather than anything about the tests. A run
# in which NOTHING reached a verdict does fail.
#
# Needs gremlins, which `make install-deps` does not install:
#   go install github.com/go-gremlins/gremlins/cmd/gremlins@v0.6.0
#
# PINNED, to the version mutation.yml installs — scripts/mutation_test.sh fails
# if the three places that name a version drift apart. Being a gate is what
# raised the stakes: a developer running a different gremlins than CI can now
# get a different VERDICT rather than merely different advice, which is a build
# that passes locally and fails in CI with nothing in the diff to explain it.
#
# Outside `make check` for the reason `make efficacy` and `make coverage-blocks`
# are: it needs the base branch. It runs as its own pull-request CI job.
#
#   MUTATION_BASE=origin/main make mutation
#
# Depends on build-frontend for the same reason coverage-go does, and the
# reason is not obvious from here: gremlins gathers coverage over the WHOLE
# module before it mutates anything, so cmd/panemux and the frontend embed
# package have to compile, and that package embeds frontend/dist. Without this,
# gremlins exits non-zero with `pattern dist: no matching files found` and the
# script correctly reports that it could not run. This went unnoticed until #190
# because every earlier branch exited at "no Go implementation changed" before
# gremlins was ever invoked.
mutation: build-frontend
	sh scripts/mutation.sh

# The reporter's own tests. Hermetic, and deliberately so: they drive the
# script through `--report <file>` against fixture reports, so `make check`
# never needs gremlins installed.
test-mutation:
	sh scripts/mutation_test.sh

# The agent-side gates themselves (docs/engineering/quality-gates.md's G1 and G2, run as
# Claude Code hooks from .claude/). Included in `make test` because a hook that
# silently stops working reports the discipline as enforced while enforcing
# nothing — and because a hook that blocks a healthy change is worse still, so
# Every script that makes a temporary directory makes it under $TMPDIR and stops,
# touching nothing, when it cannot (issue #315).
test-tmpdir-guard:
	sh scripts/tmpdir_guard_test.sh

# install-hooks writes .git/config only when the installed pre-push differs
# (issue #315: the Claude Code sandbox refuses that write).
test-install-hooks:
	sh scripts/install_hooks_test.sh

# The pre-push hook runs only the checks the pushed change touches, falling
# back to `make check` when it cannot narrow them (issue #335).
test-pre-push:
	sh scripts/pre_push_check_test.sh

# Each checkout keeps its own golangci-lint cache, whatever the cwd or an
# inherited GOLANGCI_LINT_CACHE says (issue #325).
test-golangci-lint-cache:
	sh scripts/golangci_lint_cache_test.sh

# The two production lint passes must control their build tags, GOFLAGS, cache
# selection, and packages consistently in `make lint-go` and the pre-push hook.
test-golangci-lint:
	sh scripts/golangci_lint_test.sh

# The pinned lint binary must come only from the verified official release
# archive, fail closed on bad checksums or platforms, and publish atomically.
test-golangci-lint-install:
	sh scripts/golangci_lint_install_test.sh

# The pinned protoc compiler must come only from the verified official release
# archive, fail closed on bad checksums, incomplete archives or platforms, and
# publish atomically even when installers race.
test-protoc-install:
	sh scripts/protoc_install_test.sh

# The depguard architecture rules are only a gate if violating fixture trees
# fail and compliant ones pass under this repository's real .golangci.yml.
test-depguard-architecture: lint-go-deps
	sh scripts/depguard_architecture_test.sh

test-require-pty:
	sh scripts/require_pty_test.sh

test-octocov-ci:
	sh scripts/octocov_ci_test.sh
	@if command -v python3 >/dev/null 2>&1; then \
		python3 -B scripts/octocov_metrics_test.py; \
		python3 -B scripts/octocov_metrics_validate_test.py; \
	elif [ -n "$$CI" ]; then \
		echo "python3 is required for octocov metrics tests in CI" >&2; exit 1; \
	else echo "SKIP octocov metrics tests: python3 unavailable"; fi

# both directions are asserted. Hermetic: it drives the scripts against temp
# files and throwaway git repositories, never this checkout.
test-hooks:
	sh .claude/hooks/hooks_test.sh

# Tier 2 of docs/backend/relay/agmsg.md's agmsg compatibility contract: asserts the
# agmsg script behaviors panemux depends on against a REAL agmsg install.
# Deliberately outside `make check`, which must stay hermetic — the tests
# skip themselves when AGMSG_PATH is unset.
#
#   make test-agmsg-contract AGMSG_PATH=~/.agents/skills/agmsg
AGMSG_PATH ?=
# cmd/panemux embeds frontend/dist, so compiling the relay end-to-end test
# requires the same frontend build as the other whole-module Go gates.
test-sshd: build-frontend
	bash scripts/test-sshd.sh

test-agmsg-contract:
	PANEMUX_AGMSG_PATH="$(AGMSG_PATH)" go test ./internal/agmsg/ -run 'TestAgmsgContract' -v -count=1

# The upgraded-store contract is opt-in through PANEMUX_AGMSG_BASE_SOURCE,
# PANEMUX_AGMSG_BASE_SHA, PANEMUX_AGMSG_TARGET_SOURCE, and
# PANEMUX_AGMSG_TARGET_SHA. CI sets all four to exact verified commits.
test-agmsg-contract-upgrade:
	go test ./internal/agmsg/ -run '^TestAgmsgContract_UpgradedStore' -v -count=1

# ── Model checking: TLA+ / TLC (issue #168, Tier 2) ───────────────────────────
#
# Tier 2 of the model-checking split. Runs TLC over spec/agentboard/*.tla,
# checking every invariant and temporal property over the full state space,
# then exports each state graph and diffs it against the transition table
# committed under internal/board/testdata/.
#
# That table is the whole point of the split. Model checking alone proves the
# MODEL correct, never the Go code that is supposed to implement it — so Tier 1
# (hermetic, inside `make check`, internal/board/ledger_conformance_test.go)
# replays the real implementation against the committed table on every commit,
# and this target is what keeps the table honest about the spec.
#
# Outside `make check` for the same reason `make test-agmsg-contract` is: it
# needs an external toolchain (a JDK and tla2tools.jar) that `make install-deps`
# does not install, and `make check` must stay hermetic.
#
#   curl -fsSL -o /tmp/tla2tools.jar \
#     https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
#   TLA_TOOLS_JAR=/tmp/tla2tools.jar make model-check
model-check:
	sh scripts/model_check.sh

# Regenerate the committed transition tables from the specs. Run this whenever
# a .tla or .cfg changes, and commit the table diff alongside it — that diff is
# the change a reviewer reads.
model-check-write:
	sh scripts/model_check.sh --write

# The exporter's own tests, hermetic like every other checker's in scripts/:
# they drive scripts/tla_transitions.py against committed dot fixtures under
# scripts/testdata/model-check/, so `make check` never needs a JDK or the jar —
# the same shape as `make test-mutation` driving its checker through fixture
# reports rather than installing gremlins.
#
# It earns its place more than the others do. The table the exporter writes IS
# the reference model every Tier 1 assertion is compared against, so an
# exporter that quietly writes a SMALLER table than the .cfg asked for makes
# the hermetic gate shrink to match — and a shrunken gate looks green. That is
# not hypothetical: the first revision of the exporter derived the bound from
# the states it was handed rather than from the .cfg, so its own completeness
# check could not fail. One fixture asserting "a truncated dump is rejected"
# is what catches it.
#
# python3 is OPTIONAL here, the way jq is for make test-hooks: without it the
# exporter checks report themselves as skipped rather than passing or failing,
# so `make check` still works without a Python
# interpreter installed.
test-model-check:
	sh scripts/model_check_test.sh

# ── Coverage (≥ 80 %) ─────────────────────────────────────────────────────────
#
# The threshold is deliberately NOT raised above 80 %: see decision D1 in
# docs/decisions/quality-gateway.md (D1). Coverage is only meaningful as a lower bound, and
# the cheapest way to satisfy a higher one is to generate tautological tests,
# which lowers protection against regressions and resistance to refactoring at
# the same time. What gets strengthened is the SCOPE below, never the number.
#
# Go: measures every package that holds a decision — config, api, ws, server,
#     board, portforward, tasks, and cmd/panemux
#     (startup, board wiring, and relay lifecycle).
#
#     Deliberately excluded, with reasons rather than by omission:
#
#       internal/session   its SSH/ssh_tmux protocol lifecycle (PTY, shell or
#                          exec, resize, I/O, remote exit and close) now runs
#                          hermetically against an in-process SSH server, and
#                          tmux-local startup runs through an injected command
#                          in the package tests. The package still contains
#                          the real host-dial, local-shell PTY and OS process
#                          inspection boundaries, so including the whole mixed
#                          package in the 80% decision-coverage denominator
#                          would measure environment adapters rather than the
#                          decisions this gate is scoped to. Those decisions
#                          (validateShell, validRemotePath,
#                          classifySSHWaitError …) remain unit-tested in place.
#       internal/sshconfig  a parser over the user's own ~/.ssh/config; it has
#                          its own tests and no gate-worthy branching that the
#                          packages above do not already drive.
#       frontend         the embed-only owner of the built assets; it carries
#                          no branching, and internal/server measures what is
#                          done with those assets.
#       internal/hostagent/hostagentpb
#                          generated protobuf code committed so users do not
#                          need protoc; the hand-written wire decisions that
#                          use it remain gated in internal/hostagent.
#
#     Within the measured set, main()/runServer() stay
#     uncovered for the same reason: they install signal handlers, start the
#     listener and run poll loops for the life of the process. Every decision
#     they used to embed has been extracted into the injectable units around
#     them (parseOptions, loadConfig, startSessionsFromConfig,
#     browserOpenArgv), which is where the gate applies.
#
# Frontend: measured over src/hooks/, src/schemas/ and src/utils/.
#           UI components (App, SplitContainer, TerminalPane …) require a real
#           browser renderer and are covered by integration / E2E tests.

COVERAGE_PKGS_FILE := coverage_packages.txt

coverage: coverage-go coverage-frontend

# COVERAGE_PKGS_SH sets $$pkgs to coverage_packages.txt's patterns and
# $$coverpkg to the same list comma-joined, and fails on an empty file. It is
# the one place both coverage recipes below take their package list from;
# TestCoverageRecipeUsesCoveragePackagesFile checks that each of them does.
COVERAGE_PKGS_SH = pkgs=$$(awk '!/^[ \t]*(\#|$$)/ { print $$1 }' '$(COVERAGE_PKGS_FILE)'); \
	coverpkg=$$(printf '%s\n' "$$pkgs" | paste -sd, -); \
	[ -n "$$pkgs" ] || { echo "FAIL: $(COVERAGE_PKGS_FILE) has no packages" >&2; exit 1; }

# build-frontend is a real prerequisite, not tidiness: cmd/panemux is in the
# gate above and imports the frontend package, which carries `//go:embed dist`,
# so compiling it needs that directory to exist. Without this, `make coverage-go`
# on a clean tree fails with "pattern dist: no matching files found" — an error
# that gives no hint the fix is to build the frontend first. `make check` and
# CI already build it, so this costs them nothing and only makes the
# standalone command DEVELOPMENT.md documents work on its own.
coverage-go: build-frontend
	@$(COVERAGE_PKGS_SH); \
	go test $$pkgs \
	  -coverprofile=coverage.out \
	  -coverpkg="$$coverpkg" \
	  -count=1 -timeout 120s
	@$(MAKE) --no-print-directory coverage-go-report

# The gate over a coverage.out already written: by coverage-go above, or by
# test-go-ci, which writes it from the same packages and -coverpkg while
# running every Go test once with -race.
coverage-go-report:
	@pct=$$(go tool cover -func=coverage.out | grep "^total:" | awk '{gsub(/%/,""); print $$3}'); \
	  printf "Go coverage (gated packages): %s%%\n" "$$pct"; \
	  awk -v p="$$pct" 'BEGIN { if (p+0 < 80) { print "FAIL: coverage "p"% is below 80%"; exit 1 } }'
	@sh scripts/coverage_blocks.sh --summary

# CI's one Go test run: every package with -race and -v, the gated packages
# with the same -coverprofile and -coverpkg as coverage-go, so CI need not run
# them a second time for coverage. Its output goes to go-junit-report, so it
# has no prerequisites that print: build the frontend first (the frontend
# package embeds dist). -race makes the coverage mode atomic, and slows each package,
# so the timeout is 5 minutes rather than coverage-go's 120 s.
test-go-ci:
	@$(COVERAGE_PKGS_SH); \
	gated=$$(go list $$pkgs) || exit 1; \
	rest=$$(go list ./... | grep -vxF "$$gated"); \
	rc=0; \
	go test -v -race -count=1 -timeout 5m $$pkgs \
	  -coverprofile=coverage.out \
	  -coverpkg="$$coverpkg" || rc=1; \
	if [ -n "$$rest" ]; then go test -v -race -count=1 -timeout 5m $$rest || rc=1; fi; \
	exit $$rc

coverage-frontend:
	cd frontend && npm run coverage

# ── Format ────────────────────────────────────────────────────────────────────

fmt: fmt-go

fmt-go:
	gofmt -s -w .

fmt-check-go:
	@files=$$(gofmt -s -l .); \
	if [ -n "$$files" ]; then \
	  echo "Unformatted Go files (run 'make fmt'):"; \
	  echo "$$files"; \
	  exit 1; \
	fi

# ── Lint ──────────────────────────────────────────────────────────────────────

lint: lint-go lint-frontend

lint-go-deps:
	@sh '$(CURDIR)/scripts/golangci_lint_install.sh' '$(GOLANGCI_LINT_VERSION)' '$(GOLANGCI_LINT_BIN)'

# golangci-lint caches in this checkout's own ignored .cache/golangci-lint/,
# never in the user cache directory or another worktree's; an inherited
# GOLANGCI_LINT_CACHE is overridden (issue #325). The shared wrapper selects the
# fixture-agent and untagged builds explicitly, empties inherited GOFLAGS, and
# shares the cache root; golangci-lint v2.16.0 distinguishes entries for the
# files each build selection compiles or ignores.
lint-go: fmt-check-go lint-go-deps
	go vet ./...
	go vet -tags '$(FIXTURE_AGENT_TAG)' ./...
	go run ./scripts/vendorlint
	cache="$$(sh '$(CURDIR)/scripts/golangci_lint_cache.sh')" && \
	sh '$(CURDIR)/scripts/golangci_lint.sh' '$(GOLANGCI_LINT_BIN)' "$$cache" '$(FIXTURE_AGENT_TAG)' ./...

lint-frontend:
	cd frontend && npx tsc --noEmit

# ── Quality gate (lint + test + coverage) ─────────────────────────────────────

check: build-frontend lint test coverage check-scenarios check-docs-links check-docs-okf

# ── Build ─────────────────────────────────────────────────────────────────────

# build requires check (build-frontend + lint + test + coverage) to pass first.
build: check build-backend

build-frontend:
	cd frontend && npm run build

LDFLAGS := -X main.version=$(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

build-backend:
	go build -ldflags "$(LDFLAGS)" -o bin/panemux ./cmd/panemux

# ── Release packaging ─────────────────────────────────────────────────────────

release-snapshot:
	GITHUB_REPOSITORY_OWNER=$${GITHUB_REPOSITORY_OWNER:-local} \
	GITHUB_REPOSITORY_NAME=$${GITHUB_REPOSITORY_NAME:-panemux} \
	goreleaser release --snapshot --clean

release-check:
	GITHUB_REPOSITORY_OWNER=$${GITHUB_REPOSITORY_OWNER:-local} \
	GITHUB_REPOSITORY_NAME=$${GITHUB_REPOSITORY_NAME:-panemux} \
	goreleaser check

package: release-snapshot

# ── Dev ───────────────────────────────────────────────────────────────────────

dev-backend:
	go run ./cmd/panemux --port 8080

dev-frontend:
	cd frontend && npm run dev

# ── Run ───────────────────────────────────────────────────────────────────────

run: build
	./bin/panemux

run-config: build
	./bin/panemux --config config.example.yaml --open

# ── Clean ─────────────────────────────────────────────────────────────────────

clean:
	rm -rf bin/ frontend/dist/ coverage.out

# Stable command shapes for Codex approvals; the child keeps the original gates.
.PHONY: verify-install-deps verify-test-go verify-lint-go verify-check verify-efficacy verify-coverage-blocks verify-mutation test-verify
verify-install-deps verify-test-go verify-lint-go verify-check verify-efficacy verify-coverage-blocks verify-mutation:
	@sh scripts/verify.sh $(@:verify-%=%)

test-verify:
	sh scripts/verify_test.sh
