package agmsg_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agmsg"
	"panemux/internal/board"
)

func TestClientWriteMessageUsesInjectedAgentWriter(t *testing.T) {
	var writes []board.MessageWrite
	client := agmsg.NewClient(agmsg.ClientConfig{
		HostID: "ssh:build",
		Runner: hostRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("the relay host must not invoke send.sh through SSH for an agent-written remote destination")
			return nil, nil
		}),
		WriteAgent: func(_ context.Context, write board.MessageWrite) error {
			writes = append(writes, write)
			return nil
		},
	})
	write := board.MessageWrite{
		ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	require.NoError(t, client.WriteMessage(context.Background(), write))
	require.Equal(t, []board.MessageWrite{write}, writes)
}

func TestClientWriteMessageValidationPrecedesAgentWriter(t *testing.T) {
	for _, test := range []struct {
		mutate func(*board.MessageWrite)
		name   string
	}{
		{name: "id team mismatch", mutate: func(write *board.MessageWrite) { write.ID.Team = "other" }},
		{name: "invalid team", mutate: func(write *board.MessageWrite) {
			write.ID.Team = "bad/team"
			write.Team = "bad/team"
		}},
		{name: "unsupported body", mutate: func(write *board.MessageWrite) { write.Body = "bad\x00body" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			called := false
			client := agmsg.NewClient(agmsg.ClientConfig{
				HostID: "ssh:build",
				WriteAgent: func(context.Context, board.MessageWrite) error {
					called = true
					return nil
				},
			})
			write := board.MessageWrite{
				ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
				Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
			}
			test.mutate(&write)

			require.Error(t, client.WriteMessage(context.Background(), write))
			assert.False(t, called)
		})
	}
}

func TestClientWriteMessageReportsAdmissionFailure(t *testing.T) {
	admissionErr := assert.AnError
	client := agmsg.NewClient(agmsg.ClientConfig{
		HostID: "ssh:build",
		BeginCall: func() (func(), error) {
			return nil, admissionErr
		},
		WriteAgent: func(context.Context, board.MessageWrite) error {
			t.Fatal("admission failure must not reach the agent writer")
			return nil
		},
	})
	write := board.MessageWrite{
		ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	require.ErrorIs(t, client.WriteMessage(context.Background(), write), admissionErr)
}

func TestClientWriteMessageOnSSHHostWithoutAgentWriterDoesNotUseDirectSSH(t *testing.T) {
	client := agmsg.NewClient(agmsg.ClientConfig{
		HostID: "ssh:build",
		Runner: hostRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("a relay host must not fall back to invoking send.sh through SSH without panemux-agent")
			return nil, nil
		}),
	})
	write := board.MessageWrite{
		ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	err := client.WriteMessage(context.Background(), write)
	require.ErrorIs(t, err, board.ErrMessageWriterMissing)
	require.ErrorContains(t, err, "no host-agent writer")
}

func TestClientWriteMessageOnLocalHostWithoutAgentWriterKeepsDirectTransport(t *testing.T) {
	sends := 0
	runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "board-agmsg-presence"):
			return []byte(testProbePrefix + "yes"), nil
		case strings.Contains(joined, "board-agmsg-version"):
			return []byte(testProbePrefix + agmsg.TestedAgmsgVersion), nil
		case strings.Contains(joined, "board-send"):
			sends++
			return nil, nil
		default:
			return []byte(testProbePrefix + "/remote/home/demo"), nil
		}
	})
	client := agmsg.NewClient(agmsg.ClientConfig{HostID: "local", Path: "~/agmsg", Runner: runner})
	write := board.MessageWrite{
		ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	require.NoError(t, client.WriteMessage(context.Background(), write))
	assert.Equal(t, 1, sends, "a client without an agent writer keeps the existing direct local transport")
}
