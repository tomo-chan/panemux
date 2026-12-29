package agmsg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"panemux/internal/board"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteAgmsgClientMessagesBeforePassesBeforeIDAsAnArgument(t *testing.T) {
	var gotArgs []string
	runner := relayDeliveryRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		gotArgs = append([]string(nil), args...)
		return nil, nil
	})
	client := NewRemoteAgmsgClient("local", "/opt/agmsg", runner)

	_, err := client.MessagesBefore(context.Background(), "panemux", "opaque-before-id", 25)
	require.NoError(t, err)
	require.Equal(t, []string{
		"/opt/agmsg/scripts/api.sh", "get", "teams", "panemux", "messages",
		"--limit", "25", "--before-id", "opaque-before-id",
	}, gotArgs)
}

func TestRemoteAgmsgClientMembersParsesRosterJSONL(t *testing.T) {
	runner := relayDeliveryRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
		return []byte("{\"name\":\"orch\",\"types\":[],\"project\":null}\n" +
			"not-json\n\n{\"name\":\"\"}\n{\"name\":\"worker\"}\n"), nil
	})
	client := NewRemoteAgmsgClient("local", "/opt/agmsg", runner)

	members, err := client.Members(context.Background(), "panemux")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"orch", "worker"}, members)
}

func TestRemoteAgmsgClientMembersRejectsBadTeamAndPropagatesReadFailure(t *testing.T) {
	calls := 0
	runner := relayDeliveryRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, errors.New("roster read failed")
	})
	client := NewRemoteAgmsgClient("local", "/opt/agmsg", runner)

	_, err := client.Members(context.Background(), "bad team")
	require.Error(t, err)
	assert.Zero(t, calls, "identifier validation must happen before host execution")

	_, err = client.Members(context.Background(), "panemux")
	require.ErrorContains(t, err, "roster read failed")
	assert.Equal(t, 1, calls)
}

func TestClientPaginationAndRosterUseOneLeaseAdmission(t *testing.T) {
	runner := relayDeliveryRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "board-agmsg-presence"):
			return []byte("\n" + probeMarker + "\nyes"), nil
		case strings.Contains(joined, "board-agmsg-version"):
			return []byte("\n" + probeMarker + "\n" + TestedAgmsgVersion), nil
		case len(args) > 0 && args[len(args)-1] == "members":
			return []byte("{\"name\":\"worker\"}\n"), nil
		default:
			return []byte("{\"type\":\"message_sent\",\"id\":\"7\",\"team\":\"panemux\"," +
				"\"from\":\"worker\",\"to\":\"peer\",\"body\":\"hello\"}\n"), nil
		}
	})
	admissions := 0
	client := NewClient(ClientConfig{
		HostID: "ssh:dev", Path: "/opt/agmsg", Runner: runner,
		BeginCall: func() (func(), error) {
			admissions++
			return func() {}, nil
		},
	})

	leased, release, err := client.LeaseMessages()
	require.NoError(t, err)
	require.Equal(t, 1, admissions)
	rows, err := leased.MessagesBefore(context.Background(), "panemux", "9", 3)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "7", rows[0].ID)
	memberLister, ok := leased.(board.MessageMemberLister)
	require.True(t, ok)
	members, err := memberLister.Members(context.Background(), "panemux")
	require.NoError(t, err)
	assert.Equal(t, []string{"worker"}, members)
	assert.Equal(t, 1, admissions, "leased pagination and roster reads must not re-enter admission")
	release()

	rows, err = client.MessagesBefore(context.Background(), "panemux", "", 3)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	members, err = client.Members(context.Background(), "panemux")
	require.NoError(t, err)
	assert.Equal(t, []string{"worker"}, members)
	assert.Equal(t, 3, admissions, "unleased operations each use their own admission after the lease closes")
}

func contractDiscoveryRunner(apiErr error) relayDeliveryRunnerFunc {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "board-agmsg-presence"):
			return []byte("\n" + probeMarker + "\nyes"), nil
		case strings.Contains(joined, "board-agmsg-version"):
			return []byte("\n" + probeMarker + "\n" + TestedAgmsgVersion), nil
		case apiErr != nil:
			return nil, apiErr
		default:
			return nil, nil
		}
	}
}

func TestClientPaginationAndRosterSurfaceReadyAbsentAndReadFailures(t *testing.T) {
	readyErr := errors.New("presence probe failed")
	readyFailing := NewClient(ClientConfig{
		HostID: "ssh:dev", Path: "/opt/agmsg",
		Runner: relayDeliveryRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
			return nil, readyErr
		}),
	})
	_, err := readyFailing.MessagesBefore(context.Background(), "panemux", "", 3)
	require.ErrorIs(t, err, readyErr)
	_, err = readyFailing.Members(context.Background(), "panemux")
	require.ErrorIs(t, err, readyErr)

	absent := NewClient(ClientConfig{HostID: "ssh:dev", Path: "/opt/agmsg", Runner: contractDiscoveryRunner(nil)})
	absent.absent = true
	absent.absentRetryAt = time.Now().Add(time.Minute)
	_, err = absent.MessagesBefore(context.Background(), "panemux", "", 3)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	_, err = absent.Members(context.Background(), "panemux")
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)

	apiErr := errors.New("api failed")
	readFailing := NewClient(ClientConfig{HostID: "ssh:dev", Path: "/opt/agmsg", Runner: contractDiscoveryRunner(apiErr)})
	_, err = readFailing.MessagesBefore(context.Background(), "panemux", "", 3)
	require.ErrorContains(t, err, "read host message pages")
	require.ErrorIs(t, err, apiErr)
	_, err = readFailing.Members(context.Background(), "panemux")
	require.ErrorContains(t, err, "read host message roster")
	require.ErrorIs(t, err, apiErr)
}

func TestClientPaginationAndRosterReportAdmissionFailure(t *testing.T) {
	admissionErr := errors.New("tool is updating")
	client := NewClient(ClientConfig{
		HostID: "ssh:dev", Path: "/opt/agmsg", Runner: contractDiscoveryRunner(nil),
		BeginCall: func() (func(), error) { return nil, admissionErr },
	})

	_, err := client.MessagesBefore(context.Background(), "panemux", "", 3)
	require.ErrorIs(t, err, admissionErr)
	_, err = client.Members(context.Background(), "panemux")
	require.ErrorIs(t, err, admissionErr)
}

func TestClientLeaseExposesPaginationAndRosterThroughOneAdmission(t *testing.T) {
	t.Helper()
	var leased board.MessageClient = leasedClient{}
	_, ok := leased.(interface {
		MessagesBefore(context.Context, string, string, int) ([]board.Row, error)
	})
	require.True(t, ok, "the leased client must expose backward pages without a second admission")
	_, ok = leased.(board.MessageMemberLister)
	require.True(t, ok, "the leased client must retain the roster method through one admission")
}

type relayDeliveryRunnerFunc func(context.Context, string, ...string) ([]byte, error)

func (f relayDeliveryRunnerFunc) Run(ctx context.Context, script string, args ...string) ([]byte, error) {
	return f(ctx, script, args...)
}
