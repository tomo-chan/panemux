#!/bin/sh
# Tests that .golangci.yml's depguard rules really reject imports across the
# architecture boundaries, and that a tree respecting them still lints clean.
#
# Each case is a throwaway module whose packages are just large enough to
# compile. The pinned golangci-lint reads this repository's real .golangci.yml
# with every linter except depguard disabled, so a failure proves the lint gate
# — not a compile error or another linter — caught the violation. The lint
# cache is the checkout-local one shared with `make lint-go`.
#
# Run with: make test-depguard-architecture

set -u

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
root=$(CDPATH='' cd -- "$here/.." && pwd -P)

work=$(mktemp -d "${TMPDIR:-/tmp}/panemux-depguard-architecture.XXXXXX") || exit 1
trap 'rm -r "$work"' EXIT

lint_bin=$(go env GOBIN)
if [ -z "$lint_bin" ]; then
	lint_bin=$(go env GOPATH)/bin
fi
lint="$lint_bin/golangci-lint"
if [ ! -x "$lint" ]; then
	echo "depguard architecture tests: pinned golangci-lint is missing at $lint" >&2
	echo "run make lint-go-deps first" >&2
	exit 1
fi
cache=$(sh "$root/scripts/golangci_lint_cache.sh") || exit 1
config="$root/.golangci.yml"

write_base_tree() {
	tree=$1
	mkdir -p \
		"$tree/internal/domain/agent" \
		"$tree/internal/domain/events" \
		"$tree/internal/ports" \
		"$tree/internal/hostexec" \
		"$tree/internal/app" \
		"$tree/internal/adapters/hostlink" \
		"$tree/internal/adapters/store" \
		"$tree/internal/api" \
		"$tree/internal/api/sub" \
		"$tree/internal/apiserver" \
		"$tree/internal/ws" \
		"$tree/internal/server"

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

	cat > "$tree/internal/server/server.go" <<'EOF'
package server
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

add_adapter_violation() {
	cat > "$1/internal/adapters/hostlink/violation.go" <<EOF
package hostlink

import _ "$2"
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

run_lint() {
	tree=$1
	out=$2
	(
		cd "$tree" && \
		GOLANGCI_LINT_CACHE="$cache" "$lint" run --config "$config" --enable-only depguard ./...
	) > "$out" 2>&1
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
	adapter) add_adapter_violation "$tree" "$bad_import" ;;
	adapter-alias) add_adapter_alias_violation "$tree" ;;
	adapter-dot) add_adapter_dot_violation "$tree" ;;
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

write_base_tree "$work/base"

check_case clean clean
check_case domain-imports-ports domain panemux/internal/ports
check_case app-imports-adapter app panemux/internal/adapters/store
check_case adapter-imports-api adapter panemux/internal/api
check_case adapter-imports-api-with-alias adapter-alias panemux/internal/api
check_case adapter-imports-api-with-dot adapter-dot panemux/internal/api
check_case adapter-imports-api-subpackage adapter panemux/internal/api/sub
check_case adapter-imports-ws adapter panemux/internal/ws
check_case adapter-imports-server adapter panemux/internal/server

if [ "$failures" -ne 0 ]; then
	echo "depguard architecture tests: $failures of $checks failed"
	exit 1
fi
echo "depguard architecture tests: all $checks passed"
