package agmsg_test

// Tier 2 of docs/backend/agent-board/agmsg.md's agmsg compatibility contract:
// the behaviors panemux depends on, asserted against a REAL agmsg install
// rather than a fake.
//
// Tier 1 (every other test in this package) pins what panemux itself sends
// and parses, using fakes. That catches panemux regressions and nothing
// else: an agmsg release that changed one of these scripts would leave
// every Tier 1 test green while panes silently stopped communicating,
// which is the failure mode the contract exists to make mechanical.
//
// These tests are skipped unless PANEMUX_AGMSG_PATH names an agmsg install
// root, so `make check` stays hermetic. Run them with:
//
//	make test-agmsg-contract AGMSG_PATH=~/.agents/skills/agmsg
//
// The install is copied to a temp directory first. agmsg's scripts write
// into their own install root (teams/, run/, messages store), and a test
// must never mutate the operator's real one.

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"panemux/internal/agmsg"
	"panemux/internal/agmsgwrite"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/board"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostexec"
)

// agmsgPathEnv names the install under test. Absent means skip: a
// contributor without agmsg installed still gets a green `make check`.
const agmsgPathEnv = "PANEMUX_AGMSG_PATH"

// watchProbeTimeout is the hard bound on one watch.sh probe. It is a
// streaming process that never exits on its own, so a deadline is the exit
// condition; the probe normally finishes well inside this.
const watchProbeTimeout = 30 * time.Second

// watchPollInterval is how often the watcher rescans the store, passed via
// agmsg's own AGMSG_WATCH_INTERVAL override. The default is 5 seconds, which
// is also roughly how long a test is willing to wait — so a fixed sleep and
// one scan cycle were the same order of magnitude, and the probe raced the
// watcher. Shortening the interval and waiting on the delivery itself
// (rather than on the clock) is what makes this deterministic.
const watchPollInterval = "1"

// watchSettle is how long to keep reading after the expected message has
// arrived, so "the other pane's message did NOT arrive" is a statement about
// several completed scans rather than about when the test stopped looking.
const watchSettle = 3 * time.Second

// contractInstall copies the agmsg install named by PANEMUX_AGMSG_PATH into
// a temp directory and returns its scripts/ directory, skipping the test
// when the variable is unset or the tools agmsg needs are missing.
func contractInstall(t *testing.T) string {
	t.Helper()

	// The copied install is isolated, but upstream scripts are still free to
	// consult HOME for their own user-level settings. Give every invocation a
	// test-owned home before any script can run.
	home := t.TempDir()
	homedir.SetForTest(t, home)
	t.Setenv("HOME", home)

	src := strings.TrimSpace(os.Getenv(agmsgPathEnv))
	if src == "" {
		t.Skipf("%s is not set; see docs/backend/agent-board/agmsg.md's agmsg compatibility contract", agmsgPathEnv)
	}
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("agmsg's own scripts require sqlite3, which is not on PATH")
	}
	// G703: the path comes from an environment variable a developer sets
	// deliberately to point at their own agmsg install. Test-only, and the
	// value is the whole point of the flag — there is nothing to sanitize it
	// against. DEVELOPMENT.md allows a narrow suppression in test code for
	// exactly this shape.
	//nolint:gosec // developer-supplied install path
	_, err := os.Stat(filepath.Join(src, "scripts", "join.sh"))
	if err != nil {
		t.Fatalf("%s=%q does not look like an agmsg install: %v", agmsgPathEnv, src, err)
	}

	dst := filepath.Join(t.TempDir(), "agmsg")
	// -a preserves the executable bits agmsg's scripts rely on. G702: same
	// developer-supplied path as above, passed as a discrete argv element to
	// a fixed command with no shell involved.
	//nolint:gosec // developer-supplied install path
	out, err := exec.Command("cp", "-a", src, dst).CombinedOutput()
	require.NoError(t, err, "copying the agmsg install: %s", out)
	// The copy inherits whatever teams and locks the real install had, and
	// a leftover team or actas lock would make these assertions read the
	// wrong state. Start from an empty one.
	// db/ holds agmsg's own SQLite message store, which lives inside the
	// install root (scripts/lib/storage.sh resolves it from BASH_SOURCE, so
	// the copy really is a separate world). Clearing it is what makes the
	// message assertions below start from an empty team rather than
	// whatever the developer's own install happened to contain.
	require.NoError(t, os.RemoveAll(filepath.Join(dst, "teams")))
	require.NoError(t, os.RemoveAll(filepath.Join(dst, "run")))
	require.NoError(t, os.RemoveAll(filepath.Join(dst, "db")))

	return dst
}

// contractScripts is contractInstall's scripts/ directory, for the tests
// that invoke agmsg's scripts directly rather than through panemux's own
// client.
func contractScripts(t *testing.T) string {
	t.Helper()
	return filepath.Join(contractInstall(t), "scripts")
}

// agmsgEnv declares which process agmsg should treat as the enclosing agent
// process for an invocation.
//
// This is not incidental plumbing — leaving it unset is what made these
// tests pass locally and fail in CI. agmsg keys its actas exclusivity locks
// on an "instance id" of "<session_id>.<agent pid>", and a lock is live only
// while that pid is (scripts/lib/actas-lock.sh, scripts/lib/instance-id.sh).
// It resolves the pid by walking its own ancestors looking for an agent
// process of the given type, so a test run from inside a real Claude Code
// session silently inherited that session's pid and every lock looked live,
// while the same test on a CI runner — no agent process anywhere in the
// tree — fell back to a bare session id, found no live instance, and treated
// every lock as stale and reclaimable. The assertions were reading the
// harness's own environment rather than agmsg's behavior.
//
// AGMSG_AGENT_PID is agmsg's own documented override for exactly this
// (agmsg_agent_pid in scripts/lib/resolve-project.sh takes any live numeric
// pid without requiring it to look like an agent), so each invocation here
// says which process stands for its session instead of inheriting whatever
// happened to launch the test.
func agmsgEnv(agentPID int) []string {
	return append(os.Environ(), fmt.Sprintf("AGMSG_AGENT_PID=%d", agentPID))
}

// syncBuffer collects a child process's output for reading while that
// process is still running. os/exec copies into an io.Writer from its own
// goroutine, so an unguarded bytes.Buffer read from the test goroutine — as
// the probe below does while waiting — is a data race.
type syncBuffer struct {
	buf bytes.Buffer
	mu  sync.Mutex
}

// Write never fails: bytes.Buffer.Write only ever returns a nil error (it
// panics on an allocation it cannot satisfy), so there is nothing to wrap.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, _ := b.buf.Write(p)
	return n, nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// liveAgentPID starts a placeholder process standing in for another live
// agent session, and returns its pid. It is killed when the test ends, which
// is what makes the lock it owns become reclaimable.
func liveAgentPID(t *testing.T) (pid int, kill func()) {
	t.Helper()

	cmd := exec.Command("sleep", "600")
	require.NoError(t, cmd.Start())

	var once sync.Once
	kill = func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		})
	}
	t.Cleanup(kill)

	return cmd.Process.Pid, kill
}

// runScript runs one agmsg script to completion as the test's own process
// and returns its combined output, failing the test if it exits non-zero.
func runScript(t *testing.T, scripts, name string, args ...string) string {
	t.Helper()
	return runScriptAs(t, scripts, os.Getpid(), name, args...)
}

// runScriptAs is runScript for an invocation that must belong to a specific
// agent process — see agmsgEnv.
func runScriptAs(t *testing.T, scripts string, agentPID int, name string, args ...string) string {
	t.Helper()

	cmd := exec.Command(filepath.Join(scripts, name), args...) //nolint:gosec // fixed script name, test-local paths
	cmd.Env = agmsgEnv(agentPID)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s %v failed: %s", name, args, out)
	return string(out)
}

func runScriptWithStdin(t *testing.T, scripts, name, stdin string, args ...string) (string, error) {
	t.Helper()

	cmd := exec.Command(filepath.Join(scripts, name), args...) //nolint:gosec // fixed script name, test-local paths
	cmd.Env = agmsgEnv(os.Getpid())
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// watchDelivery sends the given messages, then runs watch.sh for one session
// and returns everything it delivered on stdout — one line per message it
// decided this session should receive — alongside its stderr, where it
// reports which pairs it skipped.
//
// Delivery is the observable these tests assert on deliberately. watch.sh
// prints nothing at all about the pairs it resolved when it skips none, so
// "which identities did it subscribe to" cannot be read off its logs in the
// very case that matters; what a person actually experiences — a message for
// another pane arriving in this pane — is visible either way.
//
// The messages are sent BEFORE the watcher starts, and the watcher delivers
// that backlog on its first scan. That is not incidental: sending afterwards
// means racing an unobservable startup (a broad watcher signals readiness
// only in actas mode), which is what an earlier fixed-sleep version of this
// helper did, and it failed in CI while passing locally. Waiting on the
// delivery rather than on the clock removes the race instead of widening it.
func watchDelivery(t *testing.T, scripts, sessionID, project, expect string, send [][]string) (stdout, stderr string) {
	t.Helper()

	for _, args := range send {
		runScript(t, scripts, "send.sh", args...)
	}

	ctx, cancel := context.WithTimeout(context.Background(), watchProbeTimeout)
	defer cancel()

	//nolint:gosec // fixed script name under a test-local copy of the install
	cmd := exec.CommandContext(ctx,
		filepath.Join(scripts, "watch.sh"), sessionID, project, "claude-code")
	// The watcher is this test process's own session, distinct from the
	// separate live process that owns any claim under test.
	cmd.Env = append(agmsgEnv(os.Getpid()), "AGMSG_WATCH_INTERVAL="+watchPollInterval)

	outPipe, err := cmd.StdoutPipe()
	require.NoError(t, err)
	errBuf := &syncBuffer{}
	cmd.Stderr = errBuf
	require.NoError(t, cmd.Start())

	outBuf := &syncBuffer{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(outPipe)
		for scanner.Scan() {
			_, _ = outBuf.Write(append(scanner.Bytes(), '\n'))
		}
	}()

	// Wait for the message this session is definitely entitled to. Anything
	// else it was going to receive arrives in the same scan pass.
	if !assert.Eventually(t, func() bool {
		return strings.Contains(outBuf.String(), expect)
	}, watchProbeTimeout-watchSettle, 200*time.Millisecond) {
		// Read stderr only now: assert.Eventually evaluates its message
		// arguments eagerly, so passing it up front would read the buffer
		// while the child is still writing to it.
		t.Fatalf("the watcher never delivered %q, which this session is entitled to; stderr: %s",
			expect, errBuf.String())
	}

	// Keep reading for several more scans, so "the other pane's message did
	// not arrive" is a statement about the watcher rather than about when
	// the test stopped looking.
	time.Sleep(watchSettle)

	// Kill first, then drain: cmd.Wait closes the stdout pipe, so waiting
	// before the scanner has finished can truncate what it read.
	_ = cmd.Process.Kill()
	<-done
	_ = cmd.Wait()

	return outBuf.String(), errBuf.String()
}

// TestAgmsgContract_TwoAgentsInOneProjectNeedTheClaim verifies the upstream
// participation workflow panemux delegates to: it asserts both the exposure
// that exists without a claim and that the claim closes it.
//
// If a future agmsg release makes identities.sh project-scoped differently,
// or changes watch.sh's exclusivity handling, this test fails — which is
// the entire point. Operators and agents using actas-claim.sh depend on the
// behavior asserted here.
//
//efficacy:exempt documentation-only reference update; implementation behavior is unchanged
func TestAgmsgContract_TwoAgentsInOneProjectNeedTheClaim(t *testing.T) {
	scripts := contractScripts(t)
	project := t.TempDir()

	runScript(t, scripts, "join.sh", "contract", "pane-a", "claude-code", project, "--force")
	runScript(t, scripts, "join.sh", "contract", "pane-b", "claude-code", project, "--force")

	// Precondition, and the reason the claim is needed at all: identities
	// are resolved per (project, type), so one directory holding two panes
	// yields both pairs to whichever session asks.
	identities := runScript(t, scripts, "identities.sh", project, "claude-code")
	assert.Contains(t, identities, "pane-a")
	assert.Contains(t, identities, "pane-b")

	forA := []string{"contract", "pane-x", "pane-a", "message-for-pane-a", "--force"}
	forB := []string{"contract", "pane-x", "pane-b", "message-for-pane-b", "--force"}

	// Without a claim, pane-b's watcher receives pane-a's message too.
	unclaimed, unclaimedErr := watchDelivery(t, scripts, "sid-b", project, "message-for-pane-b", [][]string{forA, forB})
	assert.Contains(t, unclaimed, "message-for-pane-a",
		"with no claim held, pane-b's watcher must still receive pane-a's message — the exposure this guards")
	assert.Contains(t, unclaimed, "message-for-pane-b")
	assert.NotContains(t, unclaimedErr, "contract/pane-a",
		"with nothing claimed there is no dropped pair to report")

	// The claim remedy agmsg's official workflow owns.
	// The claim is taken by a *separate* live process, because that is what
	// agmsg checks: a lock survives only while its owning agent process does.
	ownerPID, _ := liveAgentPID(t)
	claim := runScriptAs(t, scripts, ownerPID, "actas-claim.sh", project, "claude-code", "pane-a", "sid-a")
	assert.Contains(t, claim, "status=ok", "actas-claim.sh must report the claim it took")

	claimed, claimedErr := watchDelivery(t, scripts, "sid-b", project, "message-for-pane-b", [][]string{forA, forB})
	assert.NotContains(t, claimed, "message-for-pane-a",
		"pane-a is claimed by another session, so pane-b's watcher must not receive its messages")
	assert.Contains(t, claimed, "message-for-pane-b",
		"pane-b must still receive its own messages")
	// Asserted as "the watcher names the pair it dropped", not as its exact
	// sentence. agmsg v1.3.1 rewrote this line — "skipping pairs held by other
	// sessions" became "not serving these pairs (held by another session, or
	// unverified)" — because it now folds an unverified pair into the same
	// report. The pair itself is the interoperability evidence this contract
	// keeps, and it is unchanged in both releases; the prose
	// around it is agmsg's UI. If a future release stops naming the pair at
	// all, that is a real change and this must fail.
	assert.Contains(t, claimedErr, "contract/pane-a",
		"the watcher must say which pair it dropped")
}

// TestAgmsgContract_ClaimIsRefusedWhileAnotherSessionHoldsIt covers the
// branch agmsg's official claim workflow reports to the agent: a
// second live session asking for a pane ID that is already owned.
func TestAgmsgContract_ClaimIsRefusedWhileAnotherSessionHoldsIt(t *testing.T) {
	scripts := contractScripts(t)
	project := t.TempDir()

	runScript(t, scripts, "join.sh", "contract", "pane-a", "claude-code", project, "--force")

	ownerPID, killOwner := liveAgentPID(t)
	first := runScriptAs(t, scripts, ownerPID, "actas-claim.sh", project, "claude-code", "pane-a", "sid-a")
	require.Contains(t, first, "status=ok")

	// Not runScript: a refused claim exits non-zero by design (1 = held),
	// and that exit code is part of the contract.
	cmd := exec.Command(filepath.Join(scripts, "actas-claim.sh"), //nolint:gosec // fixed script name, test-local paths
		project, "claude-code", "pane-a", "sid-other")
	cmd.Env = agmsgEnv(os.Getpid())
	out, err := cmd.CombinedOutput()

	assert.Error(t, err, "claiming a pane ID another live session owns must fail")
	assert.Contains(t, string(out), "status=held",
		"the refusal must be reported as status=held, the string the claim workflow exposes")

	// The other half of the same rule, and the proof that the refusal above
	// tracked the owning process rather than anything ambient: once that
	// process is gone, its lock is stale and the same claim succeeds.
	killOwner()
	reclaimed := runScript(t, scripts, "actas-claim.sh", project, "claude-code", "pane-a", "sid-other")
	assert.Contains(t, reclaimed, "status=ok",
		"a lock whose owning session has exited must be reclaimable, or a crashed pane would block its own ID forever")
}

// TestAgmsgContract_JoinUsesThePaneIDVerbatim guards the assumption every
// board address rests on: agmsg registers the agent_id it was given, so a
// pane ID stays a pane ID across join, identities, and delivery.
func TestAgmsgContract_JoinUsesThePaneIDVerbatim(t *testing.T) {
	scripts := contractScripts(t)
	project := t.TempDir()

	// A realistic generated pane ID, not a friendly name: panemux's own IDs
	// carry digits and hyphens, and agmsg's agent-name validation has to
	// accept that shape.
	const paneID = "pane-1787195690568-re241"
	runScript(t, scripts, "join.sh", "contract", paneID, "claude-code", project, "--force")

	identities := runScript(t, scripts, "identities.sh", project, "claude-code")
	assert.Contains(t, identities, paneID, "the registered agent_id must be the pane ID panemux passed")
}

// ── The read/write path: send.sh and api.sh ──────────────────────────────
//
// Everything below drives panemux's OWN client — board.LocalAgmsgClient —
// against the real install, rather than re-deriving the invocations here.
// That is deliberate: a test that rebuilt the command strings itself would
// keep passing after panemux started sending something different, which is
// half of what this contract exists to detect.

// contractClient returns panemux's own local agmsg client, pointed at a
// throwaway copy of a real install with a team already joined.
func contractClient(t *testing.T, team string) (board.MessageClient, string) {
	t.Helper()
	client, _, project := contractClientWithRoot(t, team)
	return client, project
}

func contractClientWithRoot(t *testing.T, team string) (board.MessageClient, string, string) {
	t.Helper()

	root := contractInstall(t)
	scripts := filepath.Join(root, "scripts")
	project := t.TempDir()

	runScript(t, scripts, "join.sh", team, "pane-a", "claude-code", project, "--force")
	runScript(t, scripts, "join.sh", team, "pane-b", "claude-code", project, "--force")

	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	return agmsg.NewRemoteAgmsgClient(host.Local.BoardID(), root, host.Bind(pool, host.Local)), root, project
}

func contractCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// TestAgmsgContract_SendThenSinceRoundTrip is the core of the read/write
// contract: what panemux writes through send.sh must come back out of
// api.sh in the shape panemux parses, with every field intact.
func TestAgmsgContract_SendThenSinceRoundTrip(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)

	require.NoError(t, client.Send(ctx, "contract", "pane-a", "pane-b", "please review my latest commit"))

	rows, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1, "api.sh must return exactly the row send.sh wrote")

	assert.Equal(t, "contract", rows[0].Team)
	assert.Equal(t, "pane-a", rows[0].From)
	assert.Equal(t, "pane-b", rows[0].To)
	assert.Equal(t, "please review my latest commit", rows[0].Body)
	assert.Equal(t, "local", rows[0].Host)
	assert.NotEmpty(t, rows[0].ID, "every row must carry agmsg's own id")
	assert.False(t, rows[0].At.IsZero(),
		"the at timestamp must parse as RFC3339 — parseAgmsgMessageRows silently zeroes it otherwise")
}

func TestAgmsgContract_QualifiedIdentifiersRoundTrip(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)
	const body = "'quoted' $(id) `whoami`\n世界"
	for _, pair := range [][2]string{{"orch.1@local", "worker.2@ssh:build.1"}, {"worker.2@ssh:build.1", "orch.1@local"}} {
		require.NoError(t, client.Send(ctx, "contract", pair[0], pair[1], body))
	}
	rows, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "orch.1@local", rows[0].From)
	assert.Equal(t, "worker.2@ssh:build.1", rows[0].To)
	assert.Equal(t, "worker.2@ssh:build.1", rows[1].From)
	assert.Equal(t, "orch.1@local", rows[1].To)
	for _, row := range rows {
		assert.Equal(t, body, row.Body)
	}
}

// TestAgmsgContract_MessageIDsAreOpaque is the drift check for the
// assumption that broke the relay: panemux used to compare agmsg's ids
// numerically, which no id emitted by the event-log storage driver
// satisfies. The contract panemux now relies on is weaker and is asserted
// directly — ids exist and are distinct, and NOTHING about their ordering
// is assumed.
func TestAgmsgContract_MessageIDsAreOpaque(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)

	for _, body := range []string{"one", "two", "three"} {
		require.NoError(t, client.Send(ctx, "contract", "pane-a", "pane-b", body))
	}

	rows, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 3)

	seen := map[string]bool{}
	for _, r := range rows {
		assert.False(t, seen[r.ID], "ids within one host must be distinct: %q repeated", r.ID)
		seen[r.ID] = true
	}

	// Recorded, not required: today's ids are UUIDv7, not the integers the
	// legacy sqlite driver exposed. panemux works either way now, so this
	// only reports which driver the install under test is using.
	if _, err := strconv.ParseInt(rows[0].ID, 10, 64); err == nil {
		t.Logf("note: this agmsg install still emits integer message ids (%q) — the legacy sqlite driver", rows[0].ID)
	}
}

// TestAgmsgContract_SinceCursorAnchorsOnReturnedOrder walks the relay's
// actual poll cycle against a real store: read, remember the last id, read
// again with it, and get only what arrived in between. This is the test
// that fails against a real install if panemux ever goes back to comparing
// ids — and the one the hand-written integer fixtures could not express.
func TestAgmsgContract_SinceCursorAnchorsOnReturnedOrder(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)

	for _, body := range []string{"one", "two"} {
		require.NoError(t, client.Send(ctx, "contract", "pane-a", "pane-b", body))
	}

	first, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, first, 2)
	cursor := first[len(first)-1].ID

	// A poll with nothing new in between must be silent. Before the fix
	// this returned the whole window again, on every tick, forever.
	quiet, err := client.Since(ctx, "contract", cursor, 100)
	require.NoError(t, err)
	assert.Empty(t, quiet, "a poll with no new rows must report nothing new")

	require.NoError(t, client.Send(ctx, "contract", "pane-b", "pane-a", "three"))

	next, err := client.Since(ctx, "contract", cursor, 100)
	require.NoError(t, err)
	require.Len(t, next, 1, "only the row written after the cursor may come back")
	assert.Equal(t, "three", next[0].Body)
}

// TestAgmsgContract_SinceLimitKeepsTheNewestRows pins the bound the relay's
// truncation tradeoff rests on: --limit returns the NEWEST n rows, oldest
// first. If agmsg ever returned the oldest n instead, the relay would stall
// on ancient rows and never reach current traffic.
func TestAgmsgContract_SinceLimitKeepsTheNewestRows(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)

	for _, body := range []string{"one", "two", "three", "four"} {
		require.NoError(t, client.Send(ctx, "contract", "pane-a", "pane-b", body))
	}

	rows, err := client.Since(ctx, "contract", "", 2)
	require.NoError(t, err)
	require.Len(t, rows, 2, "--limit must bound the response")
	assert.Equal(t, []string{"three", "four"}, []string{rows[0].Body, rows[1].Body},
		"--limit must keep the newest rows and return them oldest-first")
}

// TestAgmsgContract_ShellMetacharacterBodyRoundTrips is the real-install
// counterpart of the escaping unit tests in local_client_test.go /
// remote_client_test.go. Those assert the command string panemux builds;
// this asserts what agmsg actually stores and returns, which is the half a
// fake can never answer.
func TestAgmsgContract_ShellMetacharacterBodyRoundTrips(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)

	// Every character class that would change meaning if any layer between
	// here and the store re-parsed the body as shell or SQL.
	const hostile = `it's ${HOME}; rm -rf /; $(id) ` + "`whoami`" + ` "quoted" 'single' -- DROP TABLE messages;`

	require.NoError(t, client.Send(ctx, "contract", "pane-a", "pane-b", hostile))

	rows, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, hostile, rows[0].Body,
		"the body must round-trip byte for byte: no shell expansion, no SQL interpretation, no quote stripping")
}

// TestAgmsgContract_SystemRowRoundTrips verifies that a JSON body addressed
// to _system survives a real store round trip as opaque transport content.
func TestAgmsgContract_SystemRowRoundTrips(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)

	const body = `{"kind":"board_status","state":"working","cwd":"/tmp/sample-project",` +
		`"branch":"feature/x","summary":"fixing failing tests"}`
	require.NoError(t, client.Send(ctx, "contract", "pane-a", board.SystemID, body))

	rows, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, board.SystemID, rows[0].To,
		"the _system sentinel must survive agmsg's own agent-name handling verbatim")

	assert.Equal(t, body, rows[0].Body, "a status-shaped body is opaque transport content")
}

// TestAgmsgContract_SinceOnEmptyTeamIsEmptyNotAnError covers the cold-start
// read every panemux instance performs before any pane has said anything.
func TestAgmsgContract_SinceOnEmptyTeamIsEmptyNotAnError(t *testing.T) {
	client, _ := contractClient(t, "contract")

	rows, err := client.Since(contractCtx(t), "contract", "", 100)
	require.NoError(t, err, "reading a team with no messages must not be an error")
	assert.Empty(t, rows)
}

// TestAgmsgContract_InstalledVersionDoesNotFalselyWarn asserts what a REAL
// install writes into its VERSION file, which is the whole reason this
// belongs in Tier 2 rather than in a hermetic test.
//
// agmsg's repository carries a bare "1.2.0", but install.sh writes a
// provenance string into the install root instead — "v1.2.0" from a
// checkout on the tag, "v1.2.0-6-g1a2b3c4" past it. panemux compared that
// to its pin verbatim, so a correctly-pinned install was warned as
// untested on every startup. A hermetic test can only assert the forms
// someone believed install.sh emits; this one reads what it actually did.
//
// The canary deliberately runs against agmsg's LATEST tag, which is
// normally outside the pinned line, so a warning there is correct rather
// than a failure — the assertion applies only when the install under test
// is one the pin claims to cover.
func TestAgmsgContract_InstalledVersionDoesNotFalselyWarn(t *testing.T) {
	root := contractInstall(t)

	data, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Skipf("install has no VERSION file: %v", err)
	}
	installed := strings.TrimSpace(string(data))
	t.Logf("install root VERSION reads %q; agmsg.TestedAgmsgVersion pins %q",
		installed, agmsg.TestedAgmsgVersion)

	// Strip only the decoration install.sh adds — a leading "v" and a
	// `git describe` "-<commits>-g<sha>[-dirty]" tail — and see what
	// release is underneath. This is deliberately a few lines of the test's
	// own rather than a call into the parser under test: the claim being
	// made is about what the real installer wrote, not about how panemux
	// reads it.
	bare := strings.TrimPrefix(installed, "v")
	if i := strings.Index(bare, "-"); i >= 0 {
		bare = bare[:i]
	}
	if bare != agmsg.TestedAgmsgVersion {
		t.Skipf("install is %s, not the pinned %s; this assertion is about the pinned version's own provenance forms",
			installed, agmsg.TestedAgmsgVersion)
	}

	assert.Empty(t, agmsg.VersionMismatchWarning("host-a", installed),
		"an install of the pinned version must not be warned about, "+
			"whatever provenance form install.sh wrote into VERSION (found %q)", installed)
}

//efficacy:exempt documents the pinned upstream transport's existing trailing-newline normalization
func TestAgmsgContract_TrailingNewlinesAreNormalized(t *testing.T) {
	client, root, _ := contractClientWithRoot(t, "contract")
	scripts := filepath.Join(root, "scripts")
	ctx := contractCtx(t)
	for _, test := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "multiple trailing LF", input: "payload\n\n", want: "payload"},
		{name: "CR before trailing LF", input: "payload\r\n", want: "payload\r"},
		{name: "leading LF", input: "\npayload\n", want: "\npayload"},
		{name: "embedded LF", input: "first\nsecond\n", want: "first\nsecond"},
		{name: "trailing spaces preserved", input: "payload  \n", want: "payload  "},
		{name: "unicode", input: "first\n世界\n\n", want: "first\n世界"},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, err := runScriptWithStdin(t, scripts, "send.sh", test.input,
				"contract", "pane-a", "pane-b", "--body", "-", "--force")
			require.NoError(t, err, "send.sh failed: %s", out)

			rows, err := client.Since(ctx, "contract", "", 100)
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			assert.Equal(t, test.want, rows[len(rows)-1].Body)
			assert.Equal(t, agmsgwrite.CanonicalMessageBody(test.input), rows[len(rows)-1].Body,
				"the pinned transport must store the same canonical form panemux uses for write verification")
		})
	}

	for _, input := range []string{"", "\n\n"} {
		out, err := runScriptWithStdin(t, scripts, "send.sh", input,
			"contract", "pane-a", "pane-b", "--body", "-", "--force")
		require.Error(t, err, "canonical-empty input %q must not produce a stored message", input)
		assert.Contains(t, out, "the message body is empty")
	}
}

func TestAgmsgContract_OptionLikeBodiesRoundTrip(t *testing.T) {
	client, _ := contractClient(t, "contract")
	ctx := contractCtx(t)
	bodies := []string{"--force", "--body", "--body-file", "--", "--help", "--force\n'quoted' $(id) 世界"}
	for _, body := range bodies {
		require.NoError(t, client.Send(ctx, "contract", "orch@local", "impl@ssh:build", body))
	}
	rows, err := client.Since(ctx, "contract", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, len(bodies))
	for i, row := range rows {
		assert.Equal(t, bodies[i], row.Body)
		assert.Equal(t, "orch@local", row.From)
		assert.Equal(t, "impl@ssh:build", row.To)
	}
}

func TestAgmsgContract_SSHKeyCharactersSendAndHistory(t *testing.T) {
	root := contractInstall(t)
	scripts := filepath.Join(root, "scripts")
	runScript(t, scripts, "join.sh", "contract", "pane-a", "claude-code", t.TempDir(), "--force")
	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	client := agmsg.NewRemoteAgmsgClient("local", root, host.Bind(pool, host.Local))
	for _, key := range []string{"build1", "build.1_x-y", "build+1", "開発機", "開発+1_x-y.dev", "de\u0301v"} {
		t.Run(key, func(t *testing.T) {
			remote := "pane-b@ssh:" + key
			// Establish the public script's transport capability independently of panemux.
			runScript(t, scripts, "send.sh", "contract", remote, "pane-a@local", "public request", "--force")
			runScript(t, scripts, "send.sh", "contract", "pane-a@local", remote, "public reply", "--force")
			history := runScript(t, scripts, "history.sh", "contract", remote, "100")
			require.Contains(t, history, remote)
			require.Contains(t, history, "public request")
			require.Contains(t, history, "public reply")
			t.Logf("public send/history preserve key %q in both directions", key)
			require.NoError(t, client.Send(contractCtx(t), "contract", remote, "pane-a@local", "client request"))
			require.NoError(t, client.Send(contractCtx(t), "contract", "pane-a@local", remote, "client reply"))
			rows, err := client.Since(contractCtx(t), "contract", "", 100)
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(rows), 4)
			require.Equal(t, remote, rows[len(rows)-2].From)
			require.Equal(t, remote, rows[len(rows)-1].To)
		})
	}
}
