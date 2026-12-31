package agmsg

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeBoardExecutor struct {
	outputs map[string][]byte
	err     error
	calls   [][]string
}

func (f *fakeBoardExecutor) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	if f.err != nil {
		return nil, f.err
	}
	key := strings.Join(args, "\x00")
	if out, ok := f.outputs[key]; ok {
		return out, nil
	}
	return nil, errors.New("unexpected board command args: " + strings.Join(args, " "))
}

func TestRemoteAgmsgClient_HostID(t *testing.T) {
	c := NewRemoteAgmsgClient("host-a", "/opt/agmsg", &fakeBoardExecutor{})
	assert.Equal(t, "host-a", c.HostID())
}

func TestRemoteAgmsgClient_Since_BuildsExpectedArgs(t *testing.T) {
	jsonl := `{"type":"message_sent","id":"5","team":"t","from":"a","to":"b","body":"hi","at":"2026-01-01T00:00:00Z"}
`
	wantArgs := []string{"/opt/agmsg/scripts/api.sh", "get", "teams", "t", "messages", "--limit", "100"}
	exec := &fakeBoardExecutor{outputs: map[string][]byte{
		strings.Join(wantArgs, "\x00"): []byte(jsonl),
	}}
	c := NewRemoteAgmsgClient("host-a", "/opt/agmsg", exec)

	rows, err := c.Since(context.Background(), "t", "1", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "hi", rows[0].Body)
	assert.Equal(t, "host-a", rows[0].Host)
}

func TestRemoteAgmsgClient_Since_InvalidTeam_RejectedBeforeExecutorCall(t *testing.T) {
	exec := &fakeBoardExecutor{}
	c := NewRemoteAgmsgClient("host-a", "/opt/agmsg", exec)

	_, err := c.Since(context.Background(), "team with spaces", "", 100)
	require.Error(t, err)
	assert.Empty(t, exec.calls)
}

func TestRemoteAgmsgClient_Since_ExecutorError_Wrapped(t *testing.T) {
	wantErr := errors.New("ssh: connection lost")
	exec := &fakeBoardExecutor{err: wantErr}
	c := NewRemoteAgmsgClient("host-a", "/opt/agmsg", exec)

	rows, err := c.Since(context.Background(), "t", "", 10)
	require.Error(t, err)
	assert.Nil(t, rows)
	assert.ErrorIs(t, err, wantErr)
}
