package agmsg_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostexec"
)

const e2eFixtureMembers = `{"name":"pane-a","types":[],"project":null}
{"name":"pane-b","types":[],"project":null}
{"name":"board-worker","types":[],"project":null}
{"name":"board-main","types":[],"project":null}
{"name":"local-worker","types":[],"project":null}
{"name":"remote-worker","types":[],"project":null}
{"name":"orch","types":[],"project":null}
{"name":"worker","types":[],"project":null}
`

func e2eFixtureClient(t *testing.T) (*agmsg.Client, string) {
	t.Helper()
	home := t.TempDir()
	homedir.SetForTest(t, home)
	t.Setenv("HOME", home)
	root := t.TempDir()
	scripts := filepath.Join(root, "scripts")
	require.NoError(t, os.Mkdir(scripts, 0700))
	for _, name := range []string{"api.sh", "send.sh"} {
		source, err := os.ReadFile(filepath.Join("..", "..", "frontend", "e2e", "fixtures", "agmsg", "scripts", name))
		require.NoError(t, err)
		//nolint:gosec // executable repository fixture in a test-owned directory
		require.NoError(t, os.WriteFile(filepath.Join(scripts, name), source, 0700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "next_id"), []byte("1000\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "members.jsonl"), []byte(e2eFixtureMembers), 0600))
	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	return agmsg.NewClient(agmsg.ClientConfig{HostID: "local", Path: root, Runner: host.Bind(pool, host.Local)}), root
}

func TestE2EAgmsgFixtureStdinBodiesRoundTrip(t *testing.T) {
	for _, body := range []string{"stdin body", "--force", "--body", "--body-file", "--", "--help"} {
		t.Run(body, func(t *testing.T) {
			client, root := e2eFixtureClient(t)
			// Exercise the public stdin ABI independently of the wrapper: an old
			// positional wrapper paired with an old fixture would otherwise mask drift.
			//nolint:gosec // repository fixture in a test-owned installation
			seed := exec.Command("sh", filepath.Join(root, "scripts", "send.sh"),
				"panemux-e2e", "board-worker", "board-worker", "--body", "-", "--force")
			seed.Stdin = strings.NewReader(body)
			output, seedErr := seed.CombinedOutput()
			require.NoError(t, seedErr, string(output))

			rows, err := client.Since(context.Background(), "panemux-e2e", "", 100)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, body, rows[0].Body)
		})
	}
}

func TestE2EAgmsgFixtureMessagesHonorsLimitWithNewestRows(t *testing.T) {
	client, root := e2eFixtureClient(t)
	for _, body := range []string{"oldest", "middle", "newest"} {
		//nolint:gosec // repository fixture in a test-owned installation
		out, err := exec.Command("sh", filepath.Join(root, "scripts", "send.sh"),
			"panemux-e2e", "board-worker", "board-worker", body, "--force").CombinedOutput()
		require.NoError(t, err, string(out))
	}

	rows, err := client.Since(context.Background(), "panemux-e2e", "", 2)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "middle", rows[0].Body)
	require.Equal(t, "newest", rows[1].Body)
}

//efficacy:exempt Pins existing positional fixture seeding used by E2E and screenshots; unchanged behavior.
func TestE2EAgmsgFixturePositionalSeedingStillWorks(t *testing.T) {
	client, root := e2eFixtureClient(t)
	const body = `{"kind":"board_status","state":"working"}`
	//nolint:gosec // repository-owned public fixture, test-owned installation
	out, err := exec.Command("sh", filepath.Join(root, "scripts", "send.sh"),
		"panemux-e2e", "board-main", "_system", body, "--force").CombinedOutput()
	require.NoError(t, err, string(out))
	rows, err := client.Since(context.Background(), "panemux-e2e", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, body, rows[0].Body)
}

func TestAgmsgClientsRejectNULBeforeExecution(t *testing.T) {
	for _, body := range []string{"\x00", "before\x00after", "\x00before", "after\x00", "--force\x00\n"} {
		for _, mode := range []string{"remote", "lazy", "leased"} {
			t.Run(mode+"/"+body, func(t *testing.T) {
				calls := 0
				runner := hostRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
					calls++
					return nil, nil
				})
				var client board.MessageClient = agmsg.NewRemoteAgmsgClient("local", "/opt/agmsg", runner)
				if mode != "remote" {
					lazy := agmsg.NewClient(agmsg.ClientConfig{HostID: "local", Path: "/opt/agmsg", Runner: runner})
					client = lazy
					if mode == "leased" {
						leased, release, err := lazy.LeaseMessages()
						require.NoError(t, err)
						defer release()
						client = leased
					}
				}
				err := client.Send(context.Background(), "panemux", "worker", "orch@ssh:build", body)
				require.ErrorContains(t, err, "NUL")
				require.Zero(t, calls, "unsupported bytes must fail before discovery or send execution")
			})
		}
	}
}

func TestAgmsgClientsRejectCanonicalEmptyBeforeExecution(t *testing.T) {
	for _, body := range []string{"", "\n", "\n\n"} {
		for _, mode := range []string{"remote", "lazy", "leased"} {
			t.Run(mode+"/"+strconv.Quote(body), func(t *testing.T) {
				calls := 0
				runner := hostRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
					calls++
					return nil, nil
				})
				var client board.MessageClient = agmsg.NewRemoteAgmsgClient("local", "/opt/agmsg", runner)
				if mode != "remote" {
					lazy := agmsg.NewClient(agmsg.ClientConfig{HostID: "local", Path: "/opt/agmsg", Runner: runner})
					client = lazy
					if mode == "leased" {
						leased, release, err := lazy.LeaseMessages()
						require.NoError(t, err)
						defer release()
						client = leased
					}
				}
				err := client.Send(context.Background(), "panemux", "worker", "orch@ssh:build", body)
				require.ErrorIs(t, err, board.ErrUnsupportedMessage)
				require.ErrorContains(t, err, "empty after trailing newline normalization")
				require.Zero(t, calls, "canonical-empty bodies must fail before discovery or send execution")
			})
		}
	}
}

// A rejected relay send is logged and retained at its original source, rather
// than claiming successful delivery of altered bytes.
func TestRelayNULBodyRejectionIsNotForwarded(t *testing.T) {
	logs := captureBoardLog(t)
	source := hostRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
		return []byte(`{"type":"message_sent","id":"1","team":"panemux",` +
			`"from":"worker","to":"orch@ssh:build","body":"before\u0000after"}`), nil
	})
	sendCalls := 0
	dest := hostRunnerFunc(func(_ context.Context, script string, args ...string) ([]byte, error) {
		if strings.HasSuffix(script, "send.sh") {
			sendCalls++
			return nil, nil
		}
		for _, arg := range args {
			if arg == "members" {
				return []byte(`{"name":"orch","types":[],"project":null}` + "\n"), nil
			}
		}
		return nil, nil
	})
	relay := board.NewRelay(board.RelayConfig{Team: "panemux", PollPageSize: 100, BackfillPageSize: 1000,
		Clients: map[string]board.MessageClient{
			"local":     agmsg.NewRemoteAgmsgClient("local", "/opt/agmsg", source),
			"ssh:build": agmsg.NewRemoteAgmsgClient("ssh:build", "/opt/agmsg", dest),
		}})
	require.NoError(t, relay.Poll(context.Background()))
	require.Contains(t, logs.String(), "NUL")
	require.Zero(t, sendCalls, "destination is read but must never receive a send")
}

func TestPaneRelaySSHKeySendAndReply(t *testing.T) {
	for _, key := range []string{"build1", "build.1_x-y", "build+1", "開発機", "開発+1_x-y.dev", "de\u0301v"} {
		t.Run(key, func(t *testing.T) {
			_, localRoot := e2eFixtureClient(t)
			_, remoteRoot := e2eFixtureClient(t)
			pool := hostexec.New(hostexec.Options{})
			t.Cleanup(pool.Close)
			runner := host.Bind(pool, host.Local)
			local := agmsg.NewRemoteAgmsgClient("local", localRoot, runner)
			remoteID := host.Host(key).BoardID()
			remote := agmsg.NewRemoteAgmsgClient(remoteID, remoteRoot, runner)
			relay := board.NewRelay(board.RelayConfig{Team: "panemux-e2e", PollPageSize: 100, BackfillPageSize: 1000,
				Clients:   map[string]board.MessageClient{"local": local, remoteID: remote},
				PaneHosts: map[string]string{"pane-a": "local", "pane-b": remoteID}})
			ctx := context.Background()
			require.NoError(t, local.Send(ctx, "panemux-e2e", "pane-a", "pane-b", "request"))
			require.NoError(t, relay.Poll(ctx))
			received, err := remote.Since(ctx, "panemux-e2e", "", 100)
			require.NoError(t, err)
			require.Len(t, received, 1)
			require.Equal(t, "pane-a@local", received[0].From)
			require.Equal(t, "pane-b", received[0].To)
			require.Equal(t, "request", received[0].Body)
			require.NoError(t, remote.Send(ctx, "panemux-e2e", "pane-b", received[0].From, "reply"))
			require.NoError(t, relay.Poll(ctx))
			returned, err := local.Since(ctx, "panemux-e2e", "", 100)
			require.NoError(t, err)
			require.Len(t, returned, 2, "the remote reply must be delivered, not dropped by sender validation")
			require.Equal(t, "pane-b@"+remoteID, returned[1].From)
			require.Equal(t, "pane-a", returned[1].To)
			require.Equal(t, "reply", returned[1].Body)
			require.NoError(t, relay.Poll(ctx))
			returned, err = local.Since(ctx, "panemux-e2e", "", 100)
			require.NoError(t, err)
			require.Len(t, returned, 2)
		})
	}
}
