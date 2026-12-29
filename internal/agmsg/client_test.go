package agmsg_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/stretchr/testify/require"
	"log"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/hostexec"
	"strings"
	"sync"
	"testing"
	"time"
)

const testProbePrefix = "::panemux-agmsg-probe\n"

type hostRunnerFunc func(context.Context, string, ...string) ([]byte, error)

func (f hostRunnerFunc) Run(ctx context.Context, script string, args ...string) ([]byte, error) {
	return f(ctx, script, args...)
}
func captureBoardLog(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	originalWriter := log.Writer()
	originalFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(originalWriter)
		log.SetFlags(originalFlags)
	})
	return &buf
}

func requireBoardCallScript(t *testing.T, script string, args []string) {
	t.Helper()
	if strings.Contains(strings.Join(args, " "), "board-send") || strings.HasSuffix(args[0], "/scripts/api.sh") {
		require.Contains(t, script, "export AGMSG_SELF_NAME=off\n")
		require.True(t, strings.HasSuffix(script, `exec "$@"`))
	} else {
		require.Equal(t, `exec "$@"`, script)
	}
}

func requireHostAgmsgSinceOutcome(t *testing.T, c *agmsg.Client, failure string, first bool) {
	t.Helper()
	_, err := c.Since(context.Background(), "panemux", "", 10)
	switch {
	case failure == "absent":
		require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	case first && (failure == "home" || failure == "presence"):
		require.Error(t, err)
	default:
		require.NoError(t, err)
	}
}

func TestHostAgmsgClientRetriesProbesAndSends(t *testing.T) {
	for _, failure := range []string{"home", "presence", "version", "none", "absent"} {
		t.Run(failure, func(t *testing.T) {
			logs := captureBoardLog(t)
			failed, sends := false, 0
			runner := hostRunnerFunc(func(_ context.Context, script string, args ...string) ([]byte, error) {
				requireBoardCallScript(t, script, args)
				joined := strings.Join(args, " ")
				stage := "home"
				switch {
				case strings.Contains(joined, "board-agmsg-presence"):
					stage = "presence"
				case strings.Contains(joined, "board-agmsg-version"):
					stage = "version"
				case strings.Contains(joined, "board-send"):
					sends++
					require.Contains(t, joined, "/remote/home/demo/agmsg/scripts/send.sh")
					return nil, nil
				case strings.Contains(joined, "--limit"):
					return []byte("[]"), nil
				}
				if stage == failure && !failed {
					failed = true
					return nil, errors.New("temporarily offline")
				}
				switch stage {
				case "home":
					return []byte(testProbePrefix + "/remote/home/demo"), nil
				case "presence":
					if failure == "absent" {
						return []byte(testProbePrefix + "no"), nil
					}
					return []byte(testProbePrefix + "yes"), nil
				default:
					return []byte(testProbePrefix + agmsg.TestedAgmsgVersion), nil
				}
			})
			c := agmsg.NewClient(agmsg.ClientConfig{HostID: "ssh:dev", Path: "~/agmsg", Runner: runner})
			requireHostAgmsgSinceOutcome(t, c, failure, true)
			requireHostAgmsgSinceOutcome(t, c, failure, false)
			err := c.Send(context.Background(), "panemux", "pane-a", "pane-b", "hello; $(false)")
			if failure == "absent" {
				require.ErrorContains(t, err, "not installed")
				require.Contains(t, logs.String(), "no agmsg installation")
				require.Zero(t, sends)
			} else {
				require.NoError(t, err)
				require.Equal(t, 1, sends)
			}

			if failure == "version" {
				require.Contains(t, logs.String(), "reading agmsg version")
			}
		})
	}
}

func TestHostAgmsgOperationErrors(t *testing.T) {
	for _, operation := range []string{"ready", "read", "send"} {
		t.Run(operation, func(t *testing.T) {
			sentinel := errors.New("command failed")
			runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
				joined := strings.Join(args, " ")
				if operation == "ready" {
					return nil, sentinel
				}
				if strings.Contains(joined, "board-agmsg-presence") {
					return []byte(testProbePrefix + "yes"), nil
				}
				if strings.Contains(joined, "board-agmsg-version") {
					return []byte(testProbePrefix + agmsg.TestedAgmsgVersion), nil
				}
				return nil, sentinel
			})
			c := agmsg.NewClient(agmsg.ClientConfig{HostID: "ssh:dev", Path: "/opt/agmsg", Runner: runner})
			if operation == "read" {
				_, err := c.Since(context.Background(), "panemux", "", 10)
				require.ErrorIs(t, err, sentinel)
				require.ErrorContains(t, err, "read host messages")
			} else {
				err := c.Send(context.Background(), "panemux", "pane-a", "pane-b", "body")
				require.ErrorIs(t, err, sentinel)
				if operation == "send" {
					require.ErrorContains(t, err, "send host message")
				}
			}
		})
	}
}

func TestHostAgmsgVersionWarningOnce(t *testing.T) {
	for _, version := range []string{agmsg.TestedAgmsgVersion, "0.0.1", ""} {
		t.Run(version, func(t *testing.T) {
			logs := captureBoardLog(t)
			probes := 0
			runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, "board-agmsg-presence"):
					return []byte(testProbePrefix + "yes"), nil
				case strings.Contains(joined, "board-agmsg-version"):
					probes++
					return []byte(testProbePrefix + version), nil
				default:
					return nil, nil
				}
			})
			client := agmsg.NewClient(agmsg.ClientConfig{HostID: "ssh:dev", Path: "/opt/agmsg", Runner: runner})
			require.Equal(t, "ssh:dev", client.HostID())
			for range 2 {
				_, err := client.Since(context.Background(), "panemux", "", 10)
				require.NoError(t, err)
			}
			require.Equal(t, 1, probes)
			warning := agmsg.VersionMismatchWarning("ssh:dev", version)
			if version == "0.0.1" {
				require.NotEmpty(t, warning)
				require.Equal(t, 1, strings.Count(logs.String(), warning))
			} else {
				require.Empty(t, logs.String())
			}
		})
	}
}

func TestPollDoesNotWaitForSendInitialization(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	sender := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "board-agmsg-presence") {
			close(started)
			<-release
			return []byte(testProbePrefix + "yes"), nil
		}
		return nil, nil
	})
	poller := hostRunnerFunc(func(context.Context, string, ...string) ([]byte, error) {
		return nil, hostexec.ErrConnecting
	})
	c := agmsg.NewClient(agmsg.ClientConfig{HostID: "ssh:dev", Path: "/opt/agmsg", Runner: poller, SendRunner: sender})
	sent := make(chan error, 1)
	go func() { sent <- c.Send(context.Background(), "panemux", "pane-a", "pane-b", "hello") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("send probe did not start")
	}
	polled := make(chan error, 1)
	go func() { _, err := c.Since(context.Background(), "panemux", "", 10); polled <- err }()
	finished := false
	select {
	case err := <-polled:
		finished = true
		require.ErrorIs(t, err, hostexec.ErrConnecting)
	case <-time.After(100 * time.Millisecond):
		t.Error("poll waited for the send initialization")
	}
	close(release)
	require.NoError(t, <-sent)
	if !finished {
		<-polled
	}
}

func TestConcurrentHostDiscoveryPublishesOneVersionWarning(t *testing.T) {
	logs := captureBoardLog(t)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "board-agmsg-presence") {
			entered <- struct{}{}
			<-release
			return []byte(testProbePrefix + "yes"), nil
		}
		return []byte(testProbePrefix + "0.0.1"), nil
	})
	c := agmsg.NewClient(agmsg.ClientConfig{HostID: "ssh:dev", Path: "/opt/agmsg", Runner: runner})
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := c.Since(context.Background(), "panemux", "", 10); done <- err }()
	}
	<-entered
	<-entered
	close(release)
	for range 2 {
		require.NoError(t, <-done)
	}
	warning := agmsg.VersionMismatchWarning("ssh:dev", "0.0.1")
	require.Equal(t, 1, strings.Count(logs.String(), warning))
}

type manualClock struct {
	current time.Time
	mu      sync.Mutex
}

func newManualClock() *manualClock {
	return &manualClock{current: time.Unix(1_767_000_000, 0)}
}
func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}
func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.current = c.current.Add(d)
	c.mu.Unlock()
}

func TestConfirmedAbsenceRetriesAfterInterval(t *testing.T) {
	logs := captureBoardLog(t)
	clock := newManualClock()
	present := false
	probes, reads := 0, 0
	runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "board-agmsg-presence"):
			probes++
			if present {
				return []byte(testProbePrefix + "yes"), nil
			}
			return []byte(testProbePrefix + "no"), nil
		case strings.Contains(joined, "board-agmsg-version"):
			return []byte(testProbePrefix + agmsg.TestedAgmsgVersion), nil
		case strings.Contains(joined, "--limit"):
			reads++
			return []byte("[]"), nil
		default:
			return nil, nil
		}
	})
	client := agmsg.NewClient(agmsg.ClientConfig{
		HostID: "ssh:dev", Path: "/opt/agmsg", Runner: runner,
		Now: clock.Now, AbsentRetryAfter: time.Minute,
	})

	rows, err := client.Since(context.Background(), "panemux", "", 10)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	require.Empty(t, rows)
	require.Equal(t, 1, probes)

	clock.Advance(59 * time.Second)
	_, err = client.Since(context.Background(), "panemux", "", 10)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	require.Equal(t, 1, probes, "absence must not be reprobed on every relay poll")

	clock.Advance(time.Second)
	_, err = client.Since(context.Background(), "panemux", "", 10)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	require.Equal(t, 2, probes, "absence should be retried at the configured interval")
	require.Equal(t, 1, strings.Count(logs.String(), "no agmsg installation"),
		"a still-absent retry must not repeat the warning every minute")
	require.Zero(t, reads)

	present = true
	clock.Advance(time.Minute)
	_, err = client.Since(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
	require.Equal(t, 3, probes)
	require.Equal(t, 1, reads)

	clock.Advance(time.Hour)
	_, err = client.Since(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
	require.Equal(t, 3, probes, "a present installation is not rediscovered repeatedly")
	require.Equal(t, 2, reads)
}

func TestConfirmedAbsenceRetryFailureDoesNotHotLoop(t *testing.T) {
	for _, stage := range []string{"home", "presence"} {
		t.Run(stage, func(t *testing.T) {
			clock := newManualClock()
			present, failRetry := false, false
			probeCommands := 0
			runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
				joined := strings.Join(args, " ")
				switch {
				case strings.Contains(joined, "board-agmsg-presence"):
					probeCommands++
					if failRetry && stage == "presence" {
						return nil, errors.New("offline")
					}
					if present {
						return []byte(testProbePrefix + "yes"), nil
					}
					return []byte(testProbePrefix + "no"), nil
				case strings.Contains(joined, "board-agmsg-version"):
					return []byte(testProbePrefix + agmsg.TestedAgmsgVersion), nil
				case strings.Contains(joined, "printf"):
					probeCommands++
					if failRetry && stage == "home" {
						return nil, errors.New("offline")
					}
					return []byte(testProbePrefix + "/remote/home/demo"), nil
				default:
					return []byte("[]"), nil
				}
			})
			client := agmsg.NewClient(agmsg.ClientConfig{
				HostID: "ssh:dev", Path: "~/agmsg", Runner: runner,
				Now: clock.Now, AbsentRetryAfter: time.Minute,
			})

			_, err := client.Since(context.Background(), "panemux", "", 10)
			require.ErrorIs(t, err, board.ErrMessagesUnavailable)
			clock.Advance(time.Minute)
			failRetry = true
			beforeRetry := probeCommands
			_, err = client.Since(context.Background(), "panemux", "", 10)
			require.Error(t, err)
			expectedCommands := beforeRetry + 1
			if stage == "presence" {
				expectedCommands++
			}
			require.Equal(t, expectedCommands, probeCommands)

			_, err = client.Since(context.Background(), "panemux", "", 10)
			require.ErrorIs(t, err, board.ErrMessagesUnavailable)
			require.Equal(t, expectedCommands, probeCommands, "a failed retry must wait for the next interval")

			failRetry = false
			present = true
			clock.Advance(time.Minute)
			_, err = client.Since(context.Background(), "panemux", "", 10)
			require.NoError(t, err)
		})
	}
}

func TestConcurrentConfirmedAbsenceRetryProbesOnce(t *testing.T) {
	clock := newManualClock()
	entered, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var enteredOnce sync.Once
	probes := 0
	runner := hostRunnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "board-agmsg-presence"):
			mu.Lock()
			probes++
			count := probes
			mu.Unlock()
			if count == 1 {
				return []byte(testProbePrefix + "no"), nil
			}
			enteredOnce.Do(func() { close(entered) })
			<-release
			return []byte(testProbePrefix + "yes"), nil
		case strings.Contains(joined, "board-agmsg-version"):
			return []byte(testProbePrefix + agmsg.TestedAgmsgVersion), nil
		default:
			return []byte("[]"), nil
		}
	})
	client := agmsg.NewClient(agmsg.ClientConfig{
		HostID: "ssh:dev", Path: "/opt/agmsg", Runner: runner,
		Now: clock.Now, AbsentRetryAfter: time.Minute,
	})
	_, err := client.Since(context.Background(), "panemux", "", 10)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)

	clock.Advance(time.Minute)
	first := make(chan error, 1)
	go func() {
		_, err := client.Since(context.Background(), "panemux", "", 10)
		first <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("due absence retry did not start")
	}
	second := make(chan error, 1)
	go func() {
		_, err := client.Since(context.Background(), "panemux", "", 10)
		second <- err
	}()
	select {
	case err := <-second:
		require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	case <-time.After(100 * time.Millisecond):
		close(release)
		t.Fatal("concurrent poll waited for the in-flight absence retry")
	}
	close(release)
	require.NoError(t, <-first)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 2, probes, "concurrent due retries should share one probe")
}
