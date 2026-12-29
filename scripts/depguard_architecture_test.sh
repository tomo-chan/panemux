#!/bin/sh
# Tests that .golangci.yml's depguard rules really reject imports across the
# architecture boundaries, and that a tree respecting them still lints clean.
#
# Each case is a throwaway module whose packages are just large enough to
# compile. The pinned golangci-lint reads this repository's real .golangci.yml
# with every linter except depguard disabled, so a failure proves the lint gate
# — not a compile error or another linter — caught the violation. Every fixture
# is linted in both build configurations that this repository selects: once
# with panemux_fixture_agent and once without it, because those tags select
# disjoint adapter files. Both selections share the checkout-local cache root
# with `make lint-go`; golangci-lint v2.16.0 distinguishes entries for the
# files each build selection compiles or ignores. One fixture runs
# scripts/golangci_lint.sh itself with a hostile caller GOFLAGS and then
# without it, reusing the same cache root, so the production wrapper cannot
# let the first run hide an untagged adapter violation from the second. Another
# fixture keeps that tag in a persistent GOENV file; the wrapper's explicit
# empty-tag GOFLAGS must still select and report the untagged violation.
#
# Run with: make test-depguard-architecture

set -u

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
root=$(CDPATH='' cd -- "$here/.." && pwd -P)

work=$(mktemp -d "${TMPDIR:-/tmp}/panemux-depguard-architecture.XXXXXX") || exit 1
trap 'rm -r "$work"' EXIT

lint="$root/.cache/tools/golangci-lint/golangci-lint"
if [ ! -x "$lint" ]; then
	echo "depguard architecture tests: pinned golangci-lint is missing at $lint" >&2
	echo "run make lint-go-deps first" >&2
	exit 1
fi
cache=$(sh "$root/scripts/golangci_lint_cache.sh") || exit 1
config="$root/.golangci.yml"
fixture_tag=panemux_fixture_agent

write_base_tree() {
	tree=$1
	mkdir -p \
		"$tree/internal/domain/agent" \
		"$tree/internal/domain/events" \
		"$tree/internal/ports" \
		"$tree/internal/hostexec" \
		"$tree/internal/hosttools" \
		"$tree/internal/fileops" \
		"$tree/internal/homedir" \
		"$tree/internal/cachedir" \
		"$tree/internal/board" \
		"$tree/internal/agmsg" \
		"$tree/internal/agmsgwrite" \
		"$tree/internal/config" \
		"$tree/internal/agent" \
		"$tree/internal/app" \
		"$tree/internal/adapters/hostlink" \
		"$tree/internal/adapters/paneagents" \
		"$tree/internal/adapters/store" \
		"$tree/internal/adapters/drivers/claude" \
		"$tree/internal/hostagent" \
		"$tree/internal/preview" \
		"$tree/internal/session" \
		"$tree/internal/api" \
		"$tree/internal/api/sub" \
		"$tree/internal/apiserver" \
		"$tree/internal/ws" \
		"$tree/internal/ws/sub" \
		"$tree/internal/server" \
		"$tree/internal/server/sub"

	cat > "$tree/go.mod" <<'EOF'
module panemux

go 1.25.0
EOF

	cat > "$tree/internal/domain/agent/agent.go" <<'EOF'
package agent

type Kind struct{}
EOF

	cat > "$tree/internal/domain/events/events.go" <<'EOF'
package events

import domainagent "panemux/internal/domain/agent"

var _ = domainagent.Kind{}
EOF

	cat > "$tree/internal/ports/ports.go" <<'EOF'
package ports

type Port struct{}
EOF

	cat > "$tree/internal/hostexec/hostexec.go" <<'EOF'
package hostexec

type Executor struct{}
EOF

	cat > "$tree/internal/agent/agent.go" <<'EOF'
package agent

type Definition struct{}
EOF

	cat > "$tree/internal/hosttools/hosttools.go" <<'EOF'
package hosttools

type Tools struct{}
EOF

	cat > "$tree/internal/fileops/fileops.go" <<'EOF'
package fileops

type Files struct{}
EOF

	cat > "$tree/internal/homedir/homedir.go" <<'EOF'
package homedir

type Home struct{}
EOF

	cat > "$tree/internal/cachedir/cachedir.go" <<'EOF'
package cachedir

type Cache struct{}
EOF

	cat > "$tree/internal/config/config.go" <<'EOF'
package config

type Config struct{}
EOF

	cat > "$tree/internal/board/board.go" <<'EOF'
package board

import (
	"panemux/internal/cachedir"
	"panemux/internal/fileops"
	"panemux/internal/homedir"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
)

var (
	_ = cachedir.Cache{}
	_ = fileops.Files{}
	_ = homedir.Home{}
	_ = hostexec.Executor{}
	_ = hosttools.Tools{}
)

type Relay struct{}
EOF

	cat > "$tree/internal/agmsgwrite/agmsgwrite.go" <<'EOF'
package agmsgwrite

import _ "panemux/internal/board"
EOF

	cat > "$tree/internal/agmsg/agmsg.go" <<'EOF'
package agmsg

import (
	_ "panemux/internal/agmsgwrite"
	"panemux/internal/board"
	"panemux/internal/cachedir"
	"panemux/internal/fileops"
	"panemux/internal/homedir"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
)

var (
	_ = board.Relay{}
	_ = cachedir.Cache{}
	_ = fileops.Files{}
	_ = homedir.Home{}
	_ = hostexec.Executor{}
	_ = hosttools.Tools{}
)
EOF

	cat > "$tree/internal/app/app.go" <<'EOF'
package app

import (
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

var _ = domainagent.Kind{}
var _ = ports.Port{}
EOF

	cat > "$tree/internal/adapters/hostlink/hostlink.go" <<'EOF'
package hostlink

import (
	"panemux/internal/apiserver"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
)

var _ = apiserver.Endpoint{}
var _ = hostexec.Executor{}
var _ = ports.Port{}
EOF

	cat > "$tree/internal/adapters/store/store.go" <<'EOF'
package store
EOF

	cat > "$tree/internal/adapters/drivers/claude/claude.go" <<'EOF'
package claude

type Driver struct{}
EOF

	cat > "$tree/internal/adapters/paneagents/paneagents.go" <<'EOF'
package paneagents

import _ "panemux/internal/ports"
EOF

	cat > "$tree/internal/preview/preview.go" <<'EOF'
package preview

import _ "panemux/internal/session"

type Remote struct{}
EOF

	cat > "$tree/internal/hostagent/hostagent.go" <<'EOF'
package hostagent
EOF

	cat > "$tree/internal/hostagent/cli.go" <<'EOF'
package hostagent

import (
	_ "panemux/internal/adapters/hostlink"
	_ "panemux/internal/app"
	_ "panemux/internal/session"
)
EOF

	cat > "$tree/internal/session/session.go" <<'EOF'
package session

type Export struct{}
EOF

	cat > "$tree/internal/api/api.go" <<'EOF'
package api

type Export struct{}
EOF

	cat > "$tree/internal/api/sub/sub.go" <<'EOF'
package sub
EOF

	cat > "$tree/internal/apiserver/apiserver.go" <<'EOF'
package apiserver

type Endpoint struct{}
EOF

	cat > "$tree/internal/ws/ws.go" <<'EOF'
package ws
EOF

	cat > "$tree/internal/ws/sub/sub.go" <<'EOF'
package sub
EOF

	cat > "$tree/internal/server/server.go" <<'EOF'
package server
EOF

	cat > "$tree/internal/server/sub/sub.go" <<'EOF'
package sub
EOF
}

copy_base_tree() {
	tree=$1
	mkdir -p "$tree"
	cp -R "$work/base/." "$tree/"
}

add_domain_violation() {
	mkdir -p "$1/internal/domain/violation"
	cat > "$1/internal/domain/violation/violation.go" <<'EOF'
package violation

import _ "panemux/internal/ports"
EOF
}

add_app_violation() {
	cat > "$1/internal/app/violation.go" <<'EOF'
package app

import _ "panemux/internal/adapters/store"
EOF
}

add_api_violation() {
	cat > "$1/internal/api/violation.go" <<EOF
package api

import _ "$2"
EOF
}

add_api_process_violation() {
	cat > "$1/internal/api/process_violation.go" <<'EOF'
package api

import (
	"os"
	"syscall"
)

var (
	_ = os.StartProcess
	_ = syscall.ForkExec
	_ = syscall.Exec
)
EOF
}

add_hostagent_violation() {
	cat > "$1/internal/hostagent/violation.go" <<EOF
package hostagent

import _ "$2"
EOF
}

add_board_violation() {
	cat > "$1/internal/board/violation.go" <<EOF
package board

import _ "$2"
EOF
}

add_agmsg_violation() {
	cat > "$1/internal/agmsg/violation.go" <<EOF
package agmsg

import _ "$2"
EOF
}


add_agmsgwrite_violation() {
	cat > "$1/internal/agmsgwrite/violation.go" <<EOF
package agmsgwrite

import _ "$2"
EOF
}

add_adapter_violation() {
	cat > "$1/internal/adapters/hostlink/violation.go" <<EOF
package hostlink

import _ "$2"
EOF
}

add_session_violation() {
	cat > "$1/internal/session/violation.go" <<EOF
package session

import _ "$2"
EOF
}

add_paneagents_violation() {
	cat > "$1/internal/adapters/paneagents/violation.go" <<EOF
package paneagents

import _ "$2"
EOF
}

add_preview_violation() {
	cat > "$1/internal/preview/violation.go" <<EOF
package preview

import _ "$2"
EOF
}

add_paneagents_alias_violation() {
	cat > "$1/internal/adapters/paneagents/violation.go" <<'EOF'
package paneagents

import termsession "panemux/internal/session"

var _ = termsession.Export{}
EOF
}

add_paneagents_dot_violation() {
	cat > "$1/internal/adapters/paneagents/violation.go" <<'EOF'
package paneagents

import . "panemux/internal/session"

var _ = Export{}
EOF
}

add_preview_alias_violation() {
	cat > "$1/internal/preview/violation.go" <<'EOF'
package preview

import registry "panemux/internal/agent"

var _ = registry.Definition{}
EOF
}

add_adapter_alias_violation() {
	cat > "$1/internal/adapters/hostlink/violation.go" <<'EOF'
package hostlink

import transportapi "panemux/internal/api"

var _ = transportapi.Export{}
EOF
}

add_adapter_dot_violation() {
	cat > "$1/internal/adapters/hostlink/violation.go" <<'EOF'
package hostlink

import . "panemux/internal/api"

var _ = Export{}
EOF
}

add_adapter_fixture_tagged_violation() {
	cat > "$1/internal/adapters/hostlink/violation.go" <<EOF
//go:build $fixture_tag

package hostlink

import transportapi "panemux/internal/api"

var _ = transportapi.Export{}
EOF
}

add_adapter_fixture_untagged_violation() {
	cat > "$1/internal/adapters/hostlink/violation.go" <<EOF
//go:build !$fixture_tag

package hostlink

import transportapi "panemux/internal/api"

var _ = transportapi.Export{}
EOF
}

write_wrapper_tree() {
	tree=$1
	mkdir -p "$tree/internal/api" "$tree/internal/adapters/probe"
	cp "$config" "$tree/.golangci.yml"
	cat > "$tree/go.mod" <<'EOF'
module panemux

go 1.25.0
EOF
	cat > "$tree/internal/api/api.go" <<'EOF'
// Package api is a fixture transport package.
package api

// Export is a fixture export.
type Export struct{}
EOF
	cat > "$tree/internal/adapters/probe/base.go" <<'EOF'
// Package probe is a fixture adapter package.
package probe

// Base is a fixture export.
type Base struct{}
EOF
	cat > "$tree/internal/adapters/probe/violation.go" <<'EOF'
//go:build !panemux_fixture_agent

package probe

import transportapi "panemux/internal/api"

var _ = transportapi.Export{}
EOF
}

write_process_tree() {
	tree=$1
	mkdir -p "$tree/internal/api"
	cat > "$tree/go.mod" <<'EOF'
module panemux

go 1.25.0
EOF
	cat > "$tree/internal/api/api.go" <<'EOF'
// Package api is a fixture transport package.
package api

// Export is a fixture export.
type Export struct{}
EOF
}

run_golangci() {
	tree=$1
	lint_cache=$2
	goflags=$3
	shift 3
	(
		cd "$tree" && \
		GOFLAGS="$goflags" GOWORK=off GOLANGCI_LINT_CACHE="$lint_cache" \
			"$lint" run --config "$config" "$@" ./...
	)
}

run_lint() {
	tree=$1
	out=$2
	cache_root=${3:-$cache}
	mkdir -p "$cache_root" || exit 1
	tagged_out="$out.tagged"
	untagged_out="$out.untagged"

	run_golangci "$tree" "$cache_root" "-tags=$fixture_tag" --build-tags "$fixture_tag" --enable-only depguard \
		> "$tagged_out" 2>&1
	tagged_status=$?
	run_golangci "$tree" "$cache_root" "-tags=" --enable-only depguard \
		> "$untagged_out" 2>&1
	untagged_status=$?

	: > "$out"
	echo "--- $fixture_tag build ---" >> "$out"
	cat "$tagged_out" >> "$out"
	echo "--- untagged build ---" >> "$out"
	cat "$untagged_out" >> "$out"

	if [ "$tagged_status" -ne 0 ] || [ "$untagged_status" -ne 0 ]; then
		return 1
	fi
	return 0
}

failures=0
checks=0

report_failure() {
	failures=$((failures + 1))
	echo "FAIL: $1"
	echo "--- golangci-lint output ---"
	cat "$2"
	echo "--- end output ---"
}

check_case() {
	name=$1
	kind=$2
	bad_import=${3:-}
	tree="$work/case-$name"
	out="$work/$name.out"

	copy_base_tree "$tree"
	case "$kind" in
	clean) ;;
	domain) add_domain_violation "$tree" ;;
	app) add_app_violation "$tree" ;;
	api) add_api_violation "$tree" "$bad_import" ;;
	hostagent) add_hostagent_violation "$tree" "$bad_import" ;;
	adapter) add_adapter_violation "$tree" "$bad_import" ;;
	board) add_board_violation "$tree" "$bad_import" ;;
	agmsg) add_agmsg_violation "$tree" "$bad_import" ;;
	agmsgwrite) add_agmsgwrite_violation "$tree" "$bad_import" ;;
	paneagents) add_paneagents_violation "$tree" "$bad_import" ;;
	paneagents-alias) add_paneagents_alias_violation "$tree" ;;
	paneagents-dot) add_paneagents_dot_violation "$tree" ;;
	preview) add_preview_violation "$tree" "$bad_import" ;;
	preview-alias) add_preview_alias_violation "$tree" ;;
	session) add_session_violation "$tree" "$bad_import" ;;
	adapter-alias) add_adapter_alias_violation "$tree" ;;
	adapter-dot) add_adapter_dot_violation "$tree" ;;
	adapter-fixture-tagged) add_adapter_fixture_tagged_violation "$tree" ;;
	adapter-fixture-untagged) add_adapter_fixture_untagged_violation "$tree" ;;
	esac

	run_lint "$tree" "$out"
	status=$?
	checks=$((checks + 1))
	if [ -z "$bad_import" ]; then
		if [ "$status" -eq 0 ]; then
			echo "ok   $name"
		else
			report_failure "$name: a compliant tree did not lint clean" "$out"
		fi
		return
	fi

	if [ "$status" -ne 0 ] && grep -Fq 'depguard' "$out" && grep -Fq "$bad_import" "$out"; then
		echo "ok   $name"
	else
		report_failure "$name: depguard did not reject $bad_import" "$out"
	fi
}

check_shared_cache_build_selection() {
	name=adapter-imports-api-shared-cache
	tree="$work/case-$name"
	cache_root="$work/shared-cache"
	first_out="$work/$name.with-goflags.out"
	second_out="$work/$name.after-goflags.out"
	combined="$work/$name.out"

	write_wrapper_tree "$tree"

	(
		cd "$tree" || exit 1
		GOFLAGS='-tags=panemux_fixture_agent' GOWORK=off \
			sh "$root/scripts/golangci_lint.sh" "$lint" "$cache_root" "$fixture_tag" ./...
	) > "$first_out" 2>&1
	first_status=$?
	(
		cd "$tree" || exit 1
		unset GOFLAGS
		GOWORK=off \
			sh "$root/scripts/golangci_lint.sh" "$lint" "$cache_root" "$fixture_tag" ./...
	) > "$second_out" 2>&1
	second_status=$?

	: > "$combined"
	echo "--- with caller GOFLAGS ---" >> "$combined"
	cat "$first_out" >> "$combined"
	echo "--- after caller GOFLAGS ---" >> "$combined"
	cat "$second_out" >> "$combined"

	checks=$((checks + 1))
	if [ "$first_status" -ne 0 ] && [ "$second_status" -ne 0 ] &&
		[ "$(grep -c '^0 issues\.' "$first_out")" -eq 1 ] &&
		grep -Fq 'depguard' "$first_out" && grep -Fq 'panemux/internal/api' "$first_out" &&
		[ "$(grep -c '^0 issues\.' "$second_out")" -eq 1 ] &&
		grep -Fq 'depguard' "$second_out" && grep -Fq 'panemux/internal/api' "$second_out"; then
		echo "ok   $name"
	else
		report_failure "$name: an untagged violation disappeared through GOFLAGS or the shared lint cache" "$combined"
	fi
}

check_api_process_execution_full_lint() {
	name=api-process-execution-full-lint
	tree="$work/case-$name"
	out="$work/$name.out"
	tagged_out="$out.tagged"
	untagged_out="$out.untagged"

	write_process_tree "$tree"
	add_api_process_violation "$tree"

	run_golangci "$tree" "$cache" "-tags=$fixture_tag" --build-tags "$fixture_tag" \
		> "$tagged_out" 2>&1
	tagged_status=$?
	run_golangci "$tree" "$cache" "-tags=" \
		> "$untagged_out" 2>&1
	untagged_status=$?

	: > "$out"
	echo "--- $fixture_tag build ---" >> "$out"
	cat "$tagged_out" >> "$out"
	echo "--- untagged build ---" >> "$out"
	cat "$untagged_out" >> "$out"

	checks=$((checks + 1))
	if [ "$tagged_status" -ne 0 ] && [ "$untagged_status" -ne 0 ] &&
		grep -Fq 'forbidigo' "$out" &&
		grep -Fq 'os.StartProcess' "$out" &&
		grep -Fq 'syscall.ForkExec' "$out" &&
		grep -Fq 'syscall.Exec' "$out"; then
		echo "ok   $name"
	else
		report_failure "$name: the full lint did not reject direct process-spawning symbols" "$out"
	fi
}

check_persistent_goenv_build_selection() {
	name=adapter-imports-api-persistent-goenv
	tree="$work/case-$name"
	cache_root="$work/persistent-goenv-cache"
	goenv_file="$work/persistent-goenv"
	out="$work/$name.out"
	selection_out="$work/$name.selection.out"
	combined="$work/$name.combined.out"

	write_wrapper_tree "$tree"
	printf '%s\n' 'GOFLAGS=-tags=panemux_fixture_agent' > "$goenv_file"

	(
		cd "$tree" || exit 1
		GOENV="$goenv_file" GOWORK=off GOFLAGS='-tags=' \
			go list -f '{{.GoFiles}}' ./internal/adapters/probe
	) > "$selection_out" 2>&1
	selection_status=$?
	(
		cd "$tree" || exit 1
		GOENV="$goenv_file" GOWORK=off \
			sh "$root/scripts/golangci_lint.sh" "$lint" "$cache_root" "$fixture_tag" ./...
	) > "$out" 2>&1
	lint_status=$?

	: > "$combined"
	echo "--- explicit empty tags selection ---" >> "$combined"
	cat "$selection_out" >> "$combined"
	echo "--- wrapper with persistent tagged GOENV ---" >> "$combined"
	cat "$out" >> "$combined"

	checks=$((checks + 1))
	if [ "$selection_status" -eq 0 ] && grep -Fq 'violation.go' "$selection_out" &&
		[ "$lint_status" -ne 0 ] && [ "$(grep -c '^0 issues\.' "$out")" -eq 1 ] &&
		grep -Fq 'depguard' "$out" && grep -Fq 'panemux/internal/api' "$out"; then
		echo "ok   $name"
	else
		report_failure "$name: persistent GOENV GOFLAGS kept the untagged pass tagged" "$combined"
	fi
}

write_base_tree "$work/base"

# --enable-only isolates depguard's rule behavior below, so first prove that
# the real configuration still enables depguard on the ordinary lint path.
checks=$((checks + 1))
if awk '
/^linters:/ { in_linters=1; next }
in_linters && /^  enable:/ { in_enable=1; next }
in_enable && /^  [^ -]/ { in_enable=0 }
in_enable && /^    - depguard$/ { found=1 }
END { exit(found ? 0 : 1) }
' "$config"; then
	echo "ok   depguard-enabled-in-real-config"
else
	failures=$((failures + 1))
	echo "FAIL: depguard-enabled-in-real-config: .golangci.yml does not enable depguard"
fi

# The throwaway modules are deliberately outside this valid workspace. The
# lint invocation must therefore select them with GOWORK=off rather than
# inheriting a caller's workspace and reporting that their module is missing.
mkdir -p "$work/workspace-member"
cat > "$work/workspace-member/go.mod" <<'EOF'
module panemuxworkspacemember

go 1.25.0
EOF
cat > "$work/go.work" <<'EOF'
go 1.25.0

use ./workspace-member
EOF
GOWORK="$work/go.work"
export GOWORK

check_case clean clean
check_case domain-imports-ports domain panemux/internal/ports
check_case app-imports-adapter app panemux/internal/adapters/store
check_case api-imports-adapter api panemux/internal/adapters/store
check_case board-imports-ports board panemux/internal/ports
check_case board-imports-session board panemux/internal/session
check_case agmsg-imports-ports agmsg panemux/internal/ports
check_case agmsg-imports-api agmsg panemux/internal/api
check_case agmsg-imports-hostagent agmsg panemux/internal/hostagent
check_case agmsgwrite-imports-hostexec agmsgwrite panemux/internal/hostexec
check_case api-imports-os-exec api os/exec
check_case hostagent-imports-app hostagent panemux/internal/app
check_case hostagent-imports-session hostagent panemux/internal/session
check_case adapter-imports-api adapter panemux/internal/api
check_case adapter-imports-api-with-alias adapter-alias panemux/internal/api
check_case adapter-imports-api-with-dot adapter-dot panemux/internal/api
check_case adapter-imports-api-subpackage adapter panemux/internal/api/sub
check_case adapter-imports-ws adapter panemux/internal/ws
check_case adapter-imports-ws-subpackage adapter panemux/internal/ws/sub
check_case adapter-imports-server adapter panemux/internal/server
check_case adapter-imports-server-subpackage adapter panemux/internal/server/sub
check_case adapter-imports-api-with-fixture-tag adapter-fixture-tagged panemux/internal/api
check_case adapter-imports-api-without-fixture-tag adapter-fixture-untagged panemux/internal/api
check_case session-imports-agent session panemux/internal/agent
check_case session-imports-driver session panemux/internal/adapters/drivers/claude
check_case session-imports-paneagents session panemux/internal/adapters/paneagents
check_case session-imports-preview session panemux/internal/preview
check_case paneagents-imports-session paneagents panemux/internal/session
check_case paneagents-imports-session-with-alias paneagents-alias panemux/internal/session
check_case paneagents-imports-session-with-dot paneagents-dot panemux/internal/session
check_case paneagents-imports-preview paneagents panemux/internal/preview
check_case preview-imports-agent preview panemux/internal/agent
check_case preview-imports-agent-with-alias preview-alias panemux/internal/agent
check_case preview-imports-driver preview panemux/internal/adapters/drivers/claude
check_shared_cache_build_selection
check_persistent_goenv_build_selection
check_api_process_execution_full_lint

if [ "$failures" -ne 0 ]; then
	echo "depguard architecture tests: $failures of $checks failed"
	exit 1
fi
echo "depguard architecture tests: all $checks passed"
