package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agmsg"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/relay"
)

type boardFailingRunner struct{ err error }

func (r boardFailingRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, r.err
}

func TestWriteBackendRemoteReportsMissingAgentPathAndDelegates(t *testing.T) {
	write := relay.Write{}
	missing := writeBackend(host.Host("dev"), nil, nil)
	require.ErrorContains(t, missing(context.Background(), write), "no host agent write path")

	called := false
	writeViaAgent := func(_ context.Context, target host.Host, got relay.Write) error {
		called = true
		assert.Equal(t, host.Host("dev"), target)
		assert.Equal(t, write, got)
		return nil
	}
	delegate := writeBackend(host.Host("dev"), writeViaAgent, nil)
	require.NoError(t, delegate(context.Background(), write))
	assert.True(t, called)
}

func TestRelayHostClientHostIDAndSinceDelegateToAgmsgClient(t *testing.T) {
	reader := agmsg.NewClient(agmsg.ClientConfig{
		HostID: "ssh:dev",
		Runner: boardFailingRunner{err: errors.New("runner unavailable")},
	})
	client := &relayHostClient{reader: reader, id: "ssh:dev"}

	assert.Equal(t, "ssh:dev", client.HostID())
	_, err := client.Since(context.Background(), "panemux", "", 10)
	require.ErrorContains(t, err, "runner unavailable")
}

func TestRelayHostClientWriteMessageAdmitsAndReleases(t *testing.T) {
	write := relay.Write{}
	writeCalled := false
	releaseCalled := false
	client := &relayHostClient{
		begin: func() (func(), error) {
			return func() { releaseCalled = true }, nil
		},
		write: func(_ context.Context, got relay.Write) error {
			writeCalled = true
			assert.Equal(t, write, got)
			return nil
		},
	}

	require.NoError(t, client.WriteMessage(context.Background(), write))
	assert.True(t, writeCalled)
	assert.True(t, releaseCalled, "the admission release must run even after the write returns")
}

func TestRelayHostClientWriteMessageReturnsAdmissionFailureBeforeWrite(t *testing.T) {
	admissionErr := errors.New("agent update in progress")
	writeCalled := false
	client := &relayHostClient{
		begin: func() (func(), error) { return nil, admissionErr },
		write: func(context.Context, relay.Write) error {
			writeCalled = true
			return nil
		},
	}

	err := client.WriteMessage(context.Background(), relay.Write{})
	require.ErrorIs(t, err, admissionErr)
	assert.False(t, writeCalled)
}

func TestRelayHostClientLeaseMessagesReturnsReaderAdmissionFailure(t *testing.T) {
	leaseErr := errors.New("lease unavailable")
	reader := agmsg.NewClient(agmsg.ClientConfig{
		BeginCall: func() (func(), error) { return nil, leaseErr },
	})
	client := &relayHostClient{reader: reader}

	leased, release, err := client.LeaseMessages()
	require.ErrorIs(t, err, leaseErr)
	assert.Nil(t, leased)
	assert.Nil(t, release)

	reader = agmsg.NewClient(agmsg.ClientConfig{})
	client = &relayHostClient{reader: reader}
	leased, release, err = client.LeaseMessages()
	require.NoError(t, err)
	assert.NotNil(t, leased)
	require.NotNil(t, release)
	release()
}

func TestServerLocalSinkReportsStatePathFailure(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	homedir.SetFailingForTest(t, errors.New("home unavailable"))

	err := serverLocalSink().Write(context.Background(), relay.Write{})
	require.ErrorContains(t, err, "home unavailable")
}
