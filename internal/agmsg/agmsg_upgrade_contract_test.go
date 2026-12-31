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

	"panemux/internal/agmsg"
	"panemux/internal/board"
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
	data, err := os.ReadFile(filepath.Join(source, "VERSION"))
	require.NoError(t, err, "the verified target checkout must carry agmsg's release VERSION")
	version := strings.TrimSpace(string(data))
	require.NotEmpty(t, version, "the verified target checkout must carry agmsg's release VERSION")
	return version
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

func upgradeRowBodies(rows []board.Row) []string {
	bodies := make([]string, len(rows))
	for i, row := range rows {
		bodies[i] = row.Body
	}
	return bodies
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

	preRows, err := client.Since(ctx, "upgrade-contract", "", 100)
	require.NoError(t, err)
	require.Equal(t, preBodies, upgradeRowBodies(preRows), "the floor install must write the seed rows before update")
	cursor := preRows[len(preRows)-1].ID
	require.NotEmpty(t, cursor)

	expectedTargetVersion := upgradeSourceVersion(t, targetSource)
	runUpgradeInstaller(t, targetSource, "--cmd", "agmsg", "--update")
	installedVersion, err := os.ReadFile(filepath.Join(root, "VERSION"))
	require.NoError(t, err, "the target installer must leave agmsg's VERSION provenance")
	require.True(t, agmsg.SameAgmsgRelease(string(installedVersion), expectedTargetVersion),
		"the upgraded install must run the verified target release: installed %q, target source VERSION %q",
		strings.TrimSpace(string(installedVersion)), expectedTargetVersion)
	for _, body := range postBodies {
		contractWrite(ctx, t, client, "upgrade-contract", "pane-a", "pane-b", body)
	}

	allRows, err := client.Since(ctx, "upgrade-contract", "", 100)
	require.NoError(t, err)
	require.Equal(t, append(preBodies, postBodies...), upgradeRowBodies(allRows),
		"api.sh must return pre-update and post-update rows in send order")

	seen := map[string]bool{}
	for _, row := range allRows {
		assert.False(t, seen[row.ID], "message id %q repeated across the upgrade", row.ID)
		seen[row.ID] = true
	}

	afterCursor, err := client.Since(ctx, "upgrade-contract", cursor, 100)
	require.NoError(t, err)
	assert.Equal(t, postBodies, upgradeRowBodies(afterCursor),
		"a cursor copied from a pre-update row must not miss or replay post-update rows")

	limited, err := client.Since(ctx, "upgrade-contract", "", 2)
	require.NoError(t, err)
	assert.Equal(t, postBodies[len(postBodies)-2:], upgradeRowBodies(limited),
		"--limit must keep the newest rows after the store upgrade")
}
