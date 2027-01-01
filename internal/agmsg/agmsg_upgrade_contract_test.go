package agmsg_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/relay"
)

const (
	upgradeBaseSourceEnv   = "PANEMUX_AGMSG_BASE_SOURCE"
	upgradeBaseSHAEnv      = "PANEMUX_AGMSG_BASE_SHA"
	upgradeTargetSourceEnv = "PANEMUX_AGMSG_TARGET_SOURCE"
	upgradeTargetSHAEnv    = "PANEMUX_AGMSG_TARGET_SHA"
)

// upgradeContractSources names the two upstream source checkouts the upgrade
// contract installs from. The test skips only when none of the four values is
// set; a partial setting is a harness error rather than a silent pass.
func upgradeContractSources(t *testing.T) (base, target string) {
	t.Helper()
	values := map[string]string{
		upgradeBaseSourceEnv:   strings.TrimSpace(os.Getenv(upgradeBaseSourceEnv)),
		upgradeBaseSHAEnv:      strings.TrimSpace(os.Getenv(upgradeBaseSHAEnv)),
		upgradeTargetSourceEnv: strings.TrimSpace(os.Getenv(upgradeTargetSourceEnv)),
		upgradeTargetSHAEnv:    strings.TrimSpace(os.Getenv(upgradeTargetSHAEnv)),
	}
	set := 0
	for _, value := range values {
		if value != "" {
			set++
		}
	}
	if set == 0 {
		t.Skip("upgrade source contract is opt-in; set PANEMUX_AGMSG_BASE_SOURCE, " +
			"PANEMUX_AGMSG_BASE_SHA, PANEMUX_AGMSG_TARGET_SOURCE, and PANEMUX_AGMSG_TARGET_SHA")
	}
	for name, value := range values {
		require.NotEmpty(t, value, "%s must be set when the upgrade source contract is enabled", name)
	}
	verifyUpgradeSource(t, values[upgradeBaseSourceEnv], values[upgradeBaseSHAEnv])
	verifyUpgradeSource(t, values[upgradeTargetSourceEnv], values[upgradeTargetSHAEnv])
	return values[upgradeBaseSourceEnv], values[upgradeTargetSourceEnv]
}

func verifyUpgradeSource(t *testing.T, source, expectedSHA string) {
	t.Helper()
	_, err := os.Stat(filepath.Join(source, "install.sh"))
	require.NoError(t, err, "%q does not look like an agmsg source checkout", source)
	//nolint:gosec // fixed git operands in an opt-in test harness
	cmd := exec.Command("git", "-C", source, "rev-parse", "HEAD")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "verifying the upstream source commit: %s", out)
	require.Equal(t, expectedSHA, strings.TrimSpace(string(out)),
		"the upgrade contract must run against the commit its workflow resolved")
}

func upgradeSourceVersion(t *testing.T, source string) string {
	t.Helper()
	// install.sh records this exact git-describe provenance when installing
	// from agmsg's own checkout, falling back to VERSION only for non-git
	// sources. The upgrade contract's verified source is always a checkout.
	args := []string{
		"-C", source, "describe",
		"--tags", "--always", "--dirty", "--abbrev=7", "--match", "v[0-9]*",
	}
	cmd := exec.Command("git", args...) //nolint:gosec // fixed git operands in an opt-in test harness
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "deriving the target provenance the way install.sh does: %s", out)
	version := strings.TrimSpace(string(out))
	require.NotEmpty(t, version, "git describe returned empty target provenance")
	return version
}

func TestUpgradeSourceVersionUsesInstallerGitDescribeProvenance(t *testing.T) {
	source := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		argv := append([]string{"-C", source}, args...)
		cmd := exec.Command("git", argv...) //nolint:gosec // fixed git operands in a test-local repository
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	commit := func(message string) {
		t.Helper()
		runGit("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", message)
	}

	runGit("init", "--quiet")
	require.NoError(t, os.WriteFile(filepath.Join(source, "VERSION"), []byte("1.10.1\n"), 0600))
	runGit("add", "VERSION")
	commit("release")
	runGit("tag", "v1.10.1")
	require.Equal(t, "v1.10.1", upgradeSourceVersion(t, source),
		"the installer records git describe provenance, not the bare VERSION file, at a release tag")

	require.NoError(t, os.WriteFile(filepath.Join(source, "after-release.txt"), []byte("after\n"), 0600))
	runGit("add", "after-release.txt")
	commit("after release")
	head := runGit("rev-parse", "HEAD")
	require.Len(t, head, 40)
	untagged := "v1.10.1-1-g" + head[:7]
	require.Equal(t, untagged, upgradeSourceVersion(t, source),
		"an untagged commit must expect the same provenance install.sh writes")

	require.NoError(t, os.WriteFile(filepath.Join(source, "after-release.txt"), []byte("dirty\n"), 0600))
	require.Equal(t, untagged+"-dirty", upgradeSourceVersion(t, source),
		"the expected provenance keeps install.sh's dirty-tree marker")
}

// isolatedUpgradeEnvironment keeps every installer and script write inside
// this checkout's ignored .cache tree. XDG_STATE_HOME is unique to this test
// run, so an update cannot reuse another run's migrated store.
func isolatedUpgradeEnvironment(t *testing.T) (home, project string) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	cacheRoot := filepath.Join(repoRoot, ".cache", "agmsg-contract-upgrade")
	require.NoError(t, os.MkdirAll(cacheRoot, 0700))
	dir, err := os.MkdirTemp(cacheRoot, "run-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	home = filepath.Join(dir, "home")
	project = filepath.Join(dir, "project")
	xdg := map[string]string{
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"),
		"XDG_DATA_HOME":   filepath.Join(dir, "data"),
		"XDG_CACHE_HOME":  filepath.Join(dir, "cache"),
	}
	paths := []string{
		home, project,
		xdg["XDG_STATE_HOME"], xdg["XDG_CONFIG_HOME"], xdg["XDG_DATA_HOME"], xdg["XDG_CACHE_HOME"],
	}
	for _, path := range paths {
		require.NoError(t, os.MkdirAll(path, 0700))
	}
	t.Setenv("HOME", home)
	for name, path := range xdg {
		t.Setenv(name, path)
	}
	for _, name := range []string{
		"AGMSG_STORAGE_PATH", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "BASH_ENV", "ENV",
		"TMUX", "TMUX_PANE", "HERDR_ENV", "HERDR_SOCKET_PATH", "HERDR_PANE_ID",
		"ORCA_TERMINAL_HANDLE", "CLAUDE_CODE_ENTRYPOINT", "CODEX_THREAD_ID",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("AGMSG_SELF_NAME", "off")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return home, project
}

func runUpgradeInstaller(t *testing.T, source string, args ...string) string {
	t.Helper()
	argv := append([]string{filepath.Join(source, "install.sh")}, args...)
	cmd := exec.Command("bash", argv...) //nolint:gosec // opt-in test executes the upstream installer it is verifying
	cmd.Dir = source
	cmd.Stdin = bytes.NewReader(nil)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "install.sh %v failed: %s", args, out)
	return string(out)
}

func upgradeRowBodies(rows []relay.HistoryRow) []string {
	bodies := make([]string, len(rows))
	for i, row := range rows {
		bodies[i] = row.Body
	}
	return bodies
}

func upgradeRowsAfter(rows []relay.HistoryRow, id string) []relay.HistoryRow {
	for i, row := range rows {
		if row.ID == id {
			return rows[i+1:]
		}
	}
	return nil
}

// TestAgmsgContract_UpgradedStoreKeepsHistoryAndCursors upgrades one real
// store from the supported floor to the version under test, using only the
// public installer and api.sh surface. It deliberately never opens agmsg's
// database or migration state: the compatibility promise panemux needs is
// what a consumer can observe after install.sh --update finishes.
func TestAgmsgContract_UpgradedStoreKeepsHistoryAndCursors(t *testing.T) {
	baseSource, targetSource := upgradeContractSources(t)
	home, project := isolatedUpgradeEnvironment(t)

	runUpgradeInstaller(t, baseSource, "--cmd", "agmsg")
	root := filepath.Join(home, ".agents", "skills", "agmsg")
	scripts := filepath.Join(root, "scripts")
	runScript(t, scripts, "join.sh", "upgrade-contract", "pane-a", "claude-code", project, "--force")

	client := contractClientAtRoot(t, root)
	ctx := contractCtx(t)
	preBodies := []string{"before-one", "repeat-body"}
	postBodies := []string{"after-one", "repeat-body", "after-two"}
	for _, body := range preBodies {
		contractWrite(ctx, t, client, "upgrade-contract", "pane-a", "pane-b", body)
	}

	preRows, err := client.Messages(ctx, "upgrade-contract", "", 100)
	require.NoError(t, err)
	require.Equal(t, preBodies, upgradeRowBodies(preRows), "the floor install must write the seed rows before update")
	cursor := preRows[len(preRows)-1].ID
	require.NotEmpty(t, cursor)

	expectedTargetVersion := upgradeSourceVersion(t, targetSource)
	runUpgradeInstaller(t, targetSource, "--cmd", "agmsg", "--update")
	installedVersion, err := os.ReadFile(filepath.Join(root, "VERSION"))
	require.NoError(t, err, "the target installer must leave agmsg's VERSION provenance")
	require.Equal(t, expectedTargetVersion, strings.TrimSpace(string(installedVersion)),
		"the upgraded install must run the verified target provenance")
	for _, body := range postBodies {
		contractWrite(ctx, t, client, "upgrade-contract", "pane-a", "pane-b", body)
	}

	allRows, err := client.Messages(ctx, "upgrade-contract", "", 100)
	require.NoError(t, err)
	require.Equal(t, append(preBodies, postBodies...), upgradeRowBodies(allRows),
		"api.sh must return pre-update and post-update rows in send order")

	seen := map[string]bool{}
	for _, row := range allRows {
		assert.False(t, seen[row.ID], "message id %q repeated across the upgrade", row.ID)
		seen[row.ID] = true
	}

	afterCursor := upgradeRowsAfter(allRows, cursor)
	require.NotNil(t, afterCursor, "the pre-update cursor row must remain visible after the upgrade")
	assert.Equal(t, postBodies, upgradeRowBodies(afterCursor),
		"a cursor copied from a pre-update row must not miss or replay post-update rows")

	limited, err := client.Messages(ctx, "upgrade-contract", "", 2)
	require.NoError(t, err)
	assert.Equal(t, postBodies[len(postBodies)-2:], upgradeRowBodies(limited),
		"--limit must keep the newest rows after the store upgrade")
}
