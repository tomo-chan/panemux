package main

import (
	"os"
	"os/exec"
	"path/filepath"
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

	// The embed-only asset owner carries no decisions; behavior built from
	// those assets is measured in internal/server and cmd/panemux.
	"panemux/frontend": "an embed-only asset package with no branching",

	// Generated protobuf code is committed so users do not need protoc; the
	// hand-written wire decisions that use it remain gated in internal/hostagent.
	"panemux/internal/hostagent/hostagentpb": "generated protobuf code",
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

// Both coverage recipes in the Makefile — coverage-go, run by hand and by
// coverage-blocks, and test-go-ci, which CI's gate reads — must derive their
// `go test` package arguments and their `-coverpkg` list from
// coverage_packages.txt through the one COVERAGE_PKGS_SH fragment, never from
// a second hand-written list or a copy of the fragment that could drift.
func TestCoverageRecipeUsesCoveragePackagesFile(t *testing.T) {
	raw := makefile(t)
	assert.Contains(t, raw, "COVERAGE_PKGS_FILE := coverage_packages.txt",
		"Makefile must point COVERAGE_PKGS_FILE at coverage_packages.txt")

	fragment := makeVariable(raw, "COVERAGE_PKGS_SH")
	require.NotEmpty(t, fragment, "COVERAGE_PKGS_SH not found in Makefile")
	assert.Contains(t, fragment, "pkgs=$$(awk", "COVERAGE_PKGS_SH must load pkgs with awk")
	assert.Contains(t, fragment, "'$(COVERAGE_PKGS_FILE)'", "COVERAGE_PKGS_SH must read $(COVERAGE_PKGS_FILE)")
	assert.Contains(t, fragment, `coverpkg=$$(printf '%s\n' "$$pkgs" | paste -sd, -)`,
		"COVERAGE_PKGS_SH must derive coverpkg from $$pkgs")
	assert.Equal(t, 1, strings.Count(raw, "pkgs=$$(awk"),
		"the package list must be built in COVERAGE_PKGS_SH alone, not copied into a recipe")

	for _, target := range []string{"coverage-go", "test-go-ci"} {
		recipeLines := makeRecipe(raw, target)
		recipe := strings.Join(recipeLines, "\n")
		require.NotEmpty(t, recipe, "%s recipe not found in Makefile", target)
		assert.Contains(t, recipe, "$(COVERAGE_PKGS_SH)", "%s must take its packages from COVERAGE_PKGS_SH", target)
		assert.Regexp(t, `go test [^
]*\$\$pkgs`, recipe, "%s must pass $$pkgs to go test", target)
		assert.Contains(t, recipe, `-coverpkg="$$coverpkg"`, "%s must pass $$coverpkg to -coverpkg", target)
		assert.Contains(t, recipe, "-coverprofile=coverage.out", "%s must write coverage.out", target)
		assert.Contains(t, recipe, "-timeout", "%s must bound a hanging package", target)
		for _, line := range recipeLines {
			field := strings.TrimSpace(strings.TrimSuffix(line, "\\"))
			assert.NotEqual(t, ".", field, "%s recipe must not list hand-written package arguments", target)
			assert.False(t, strings.HasPrefix(field, "./"),
				"%s recipe must not list hand-written package argument %q", target, field)
		}
	}
}

// makeRecipe returns the trimmed, non-comment recipe lines of target.
func makeRecipe(raw, target string) []string {
	var (
		lines    []string
		inRecipe bool
	)
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, target+":") {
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
		lines = append(lines, trimmed)
	}
	return lines
}

// makeVariable returns a recursively expanded variable's value, joining its
// backslash-continued lines.
func makeVariable(raw, name string) string {
	var value []string
	in := false
	for _, line := range strings.Split(raw, "\n") {
		if !in {
			if !strings.HasPrefix(line, name+" = ") {
				continue
			}
			in = true
			line = strings.TrimPrefix(line, name+" = ")
		}
		value = append(value, strings.TrimSpace(strings.TrimSuffix(line, "\\")))
		if !strings.HasSuffix(line, "\\") {
			break
		}
	}
	return strings.Join(value, " ")
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	return root
}

func makefile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "Makefile"))
	require.NoError(t, err)
	return string(raw)
}

// coveragePkgsFromFile reads non-empty, non-comment package patterns from
// coverage_packages.txt.
func coveragePkgsFromFile(t *testing.T) []string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "coverage_packages.txt"))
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

	cmd := exec.Command("go", "list", "./...")
	cmd.Dir = repoRoot(t)
	out, err := cmd.Output()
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

// packagesMatching expands one coverage_packages.txt entry ("./x" or
// "./x/...") against the module's real package list.
func packagesMatching(t *testing.T, pattern string, all []string) []string {
	t.Helper()

	const module = "panemux"

	require.True(t, strings.HasPrefix(pattern, "./"),
		"unexpected coverage_packages.txt entry %q: expected a \"./…\" pattern", pattern)
	entry := strings.TrimPrefix(pattern, "./")
	if !strings.HasSuffix(entry, "/...") {
		exact := module + "/" + entry
		for _, pkg := range all {
			if pkg == exact {
				return []string{pkg}
			}
		}
		require.Fail(t, "coverage_packages.txt names a package outside this module", "entry %q", pattern)
		return nil
	}

	prefix := module + "/" + strings.TrimSuffix(entry, "/...")
	var out []string
	for _, pkg := range all {
		if pkg == prefix || strings.HasPrefix(pkg, prefix+"/") {
			out = append(out, pkg)
		}
	}
	require.NotEmpty(t, out, "coverage_packages.txt names %q, which matches no package in this module", pattern)
	return out
}
