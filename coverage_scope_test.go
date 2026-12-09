package main

import (
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The coverage gate's scope is a hand-written list in coverage_packages.txt,
// which makes it exactly the kind of duplicated knowledge principle P1 warns
// about (docs/engineering/quality-gates.md): a package added to this repository
// later is silently outside the gate, and — worse than the failure this scope
// widening was closing — the reported percentage goes UP, because the new,
// untested code is invisible to the measurement rather than dragging it down.
//
// So the list is checked against the source of truth instead of trusted. This
// is the same move internal/server/route_table_test.go makes for the HTTP
// route table, deriving it from chi.Walk rather than restating it.
//
// A package that genuinely should not be gated is excluded BY NAME below, with
// its reason. That is the point: skipping a package stays possible, but only
// as a visible edit to this file, never by forgetting coverage_packages.txt.

// ungatedPackages are deliberately outside the coverage gate. Keep the reasons
// here in step with the comment block above coverage-go in the Makefile.
var ungatedPackages = map[string]string{
	// Its lifecycle methods drive a real PTY (local, tmux), a live SSH
	// connection (ssh, ssh_tmux) and a real tmux server. `make check` is
	// hermetic — design principle 5 — so these are covered by the package's
	// own tests and by E2E, not gated here. The pure decisions extracted out
	// of them (validateShell, validRemotePath, classifySSHWaitError) are
	// unit-tested in place.
	"panemux/internal/session": "needs a real PTY, SSH connection and tmux server",

	// A parser over the user's own ~/.ssh/config, with its own tests and no
	// gate-worthy branching the measured packages do not already drive.
	"panemux/internal/sshconfig": "a self-contained parser with its own tests",
}

func TestCoverageScopeCoversEveryPackage(t *testing.T) {
	covered := coveragePkgsFromFile(t)
	all := modulePackages(t)

	var want []string
	for _, pkg := range all {
		if _, skip := ungatedPackages[pkg]; skip {
			continue
		}
		want = append(want, pkg)
	}
	sort.Strings(want)

	got := make([]string, 0, len(covered))
	for _, pattern := range covered {
		got = append(got, packagesMatching(t, pattern, all)...)
	}
	sort.Strings(got)

	assert.Equal(t, want, got,
		"coverage_packages.txt no longer matches this module's packages.\n"+
			"Add the new package to coverage_packages.txt, or, if it genuinely\n"+
			"should not be gated, add it to ungatedPackages above with the reason.")
}

// The coverage-go recipe in the Makefile must derive both its `go test` package
// arguments and its `-coverpkg` list from coverage_packages.txt, never from a
// second hand-written list that could drift.
func TestCoverageRecipeUsesCoveragePackagesFile(t *testing.T) {
	raw := makefile(t)
	assert.Contains(t, raw, "COVERAGE_PKGS_FILE := coverage_packages.txt",
		"Makefile must point COVERAGE_PKGS_FILE at coverage_packages.txt")

	var (
		recipeLines []string
		inRecipe    bool
	)
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "coverage-go:") {
			inRecipe = true
			continue
		}
		if !inRecipe {
			continue
		}
		if line != "" && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "#") {
			break
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(line, "\t") || trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		recipeLines = append(recipeLines, trimmed)
	}
	recipe := strings.Join(recipeLines, "\n")
	require.NotEmpty(t, recipe, "coverage-go recipe not found in Makefile")
	assert.Contains(t, recipe, "pkgs=$$(awk",
		"coverage-go recipe must load pkgs from $(COVERAGE_PKGS_FILE)")
	assert.Contains(t, recipe, "'$(COVERAGE_PKGS_FILE)'",
		"coverage-go recipe must read $(COVERAGE_PKGS_FILE)")
	assert.Contains(t, recipe, `coverpkg=$$(printf '%s\n' "$$pkgs" | paste -sd, -)`,
		"coverage-go recipe must derive coverpkg from $$pkgs")
	assert.Contains(t, recipe, "go test $$pkgs",
		"coverage-go recipe must pass $$pkgs to go test")
	assert.Contains(t, recipe, `-coverpkg="$$coverpkg"`,
		"coverage-go recipe must pass $$coverpkg to -coverpkg")
	for _, line := range recipeLines {
		field := strings.TrimSpace(strings.TrimSuffix(line, "\\"))
		assert.NotEqual(t, ".", field, "coverage-go recipe must not list hand-written package arguments")
		assert.False(t, strings.HasPrefix(field, "./"),
			"coverage-go recipe must not list hand-written package argument %q", field)
	}
}

func makefile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("Makefile")
	require.NoError(t, err)
	return string(raw)
}

// coveragePkgsFromFile reads non-empty, non-comment package patterns from
// coverage_packages.txt.
func coveragePkgsFromFile(t *testing.T) []string {
	t.Helper()

	raw, err := os.ReadFile("coverage_packages.txt")
	require.NoError(t, err)

	var out []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		_, dup := seen[trimmed]
		require.False(t, dup, "duplicate entry %q in coverage_packages.txt", trimmed)
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	require.NotEmpty(t, out, "coverage_packages.txt has no package entries")
	sort.Strings(out)
	return out
}

// modulePackages is every package in this module, from go list — the source of
// truth the Makefile's list is checked against.
func modulePackages(t *testing.T) []string {
	t.Helper()

	out, err := exec.Command("go", "list", "./...").Output()
	require.NoError(t, err, "go list ./... must succeed for this gate to mean anything")

	var pkgs []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			pkgs = append(pkgs, line)
		}
	}
	require.NotEmpty(t, pkgs)
	return pkgs
}

// packagesMatching expands one coverage_packages.txt pattern ("." or "./x/...")
// against the module's real package list.
func packagesMatching(t *testing.T, pattern string, all []string) []string {
	t.Helper()

	const module = "panemux"

	if pattern == "." {
		return []string{module}
	}

	require.True(t, strings.HasPrefix(pattern, "./"),
		"unexpected coverage_packages.txt entry %q: expected \".\" or a \"./…\" pattern", pattern)
	prefix := module + "/" + strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/...")

	var out []string
	for _, pkg := range all {
		if pkg == prefix || strings.HasPrefix(pkg, prefix+"/") {
			out = append(out, pkg)
		}
	}
	require.NotEmpty(t, out, "coverage_packages.txt names %q, which matches no package in this module", pattern)
	return out
}
