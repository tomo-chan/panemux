package main

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
)

func TestBoardRoutingWritesSSHDestinationsThroughHostAgent(t *testing.T) {
	conn := &boardCommandConn{}
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) { return conn, nil }})
	defer pool.Close()
	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	cfg := boardEnabledConfig()
	cfg.SSHConnections = map[string]config.SSHConnection{"dev": {}}
	type capturedWrite struct {
		host     string
		endpoint string
		write    hostagent.WriteRequest
	}
	var writes []capturedWrite
	routing := newBoardRouting(func(visit func(*config.Config)) { visit(cfg) }, pool, nil,
		func(_ context.Context, name, endpoint string, write hostagent.WriteRequest) error {
			writes = append(writes, capturedWrite{host: name, endpoint: endpoint, write: write})
			return nil
		})
	write := board.MessageWrite{
		ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	client := routing().Clients["ssh:dev"]
	require.NotNil(t, client)
	writer, ok := client.(board.MessageWriter)
	require.True(t, ok, "production board clients must expose the acknowledged write port")
	require.NoError(t, writer.WriteMessage(context.Background(), write))
	require.Len(t, writes, 1)
	assert.Equal(t, "dev", writes[0].host)
	assert.Equal(t, conn.EndpointIdentity(), writes[0].endpoint,
		"the roster-confirmed destination endpoint must travel with the mutation")
	assert.Equal(t, hostagent.WriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"}, writes[0].write.ID)
	assert.Equal(t, write.Team, writes[0].write.Team)
	assert.Equal(t, write.From, writes[0].write.From)
	assert.Equal(t, write.To, writes[0].write.To)
	assert.Equal(t, write.Body, writes[0].write.Body)
}

func TestBoardRoutingMapsOnlyMissingAgentToIncorrectDestination(t *testing.T) {
	cfg := boardEnabledConfig()
	cfg.SSHConnections = map[string]config.SSHConnection{"dev": {}}
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) { return &boardCommandConn{}, nil }})
	defer pool.Close()
	write := board.MessageWrite{
		ID:   board.MessageWriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}
	for _, test := range []struct { //nolint:govet // fieldalignment: table fields are grouped by use
		wantMissing bool
		name        string
		err         error
	}{
		{name: "missing", err: hostagent.ErrMissing, wantMissing: true},
		{name: "unreachable", err: io.ErrClosedPipe},
		{name: "protocol", err: hostagent.ErrProtocol},
	} {
		t.Run(test.name, func(t *testing.T) {
			routing := newBoardRouting(func(visit func(*config.Config)) { visit(cfg) }, pool, nil,
				func(context.Context, string, string, hostagent.WriteRequest) error { return test.err })
			err := routing().Clients["ssh:dev"].(board.MessageWriter).WriteMessage(context.Background(), write)
			require.ErrorIs(t, err, test.err)
			if test.wantMissing {
				require.ErrorIs(t, err, board.ErrMessageWriterMissing)
			} else {
				require.NotErrorIs(t, err, board.ErrMessageWriterMissing)
			}
		})
	}
}

func TestRelayCompositionUsesHostAgentWriterForRemoteDestination(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid")
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{Host: "endpoint-a.invalid", User: "demo"}
	endpoint := fixture.endpoints["endpoint-a.invalid"]
	installRelayFixtureAgmsg(t, endpoint.home, 2000)
	seedRelayFixtureRow(t, fixture.localHome, "101", "worker", "orch@ssh:dev", "remote-write")
	type capturedWrite struct {
		host     string
		endpoint string
		write    hostagent.WriteRequest
	}
	var writes []capturedWrite
	relay := setupBoardWithAgentWriter(fixture.cfg, fixture.pool, fixture.tools,
		func(_ context.Context, name, endpoint string, write hostagent.WriteRequest) error {
			writes = append(writes, capturedWrite{host: name, endpoint: endpoint, write: write})
			return nil
		},
		func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)

	require.NoError(t, relay.Poll(context.Background()))
	require.Len(t, writes, 1)
	assert.Equal(t, "dev", writes[0].host)
	assert.Equal(t, endpoint.identity, writes[0].endpoint)
	assert.Equal(t, hostagent.WriteID{SourceEndpoint: "local", Team: "panemux", RowID: "101"}, writes[0].write.ID)
	assert.Equal(t, "remote-write", writes[0].write.Body)
	assert.Equal(t, 0, relayFixtureBodyCount(t, endpoint.home, "remote-write"),
		"the relay host must not write remote destinations by invoking send.sh over SSH")
}
