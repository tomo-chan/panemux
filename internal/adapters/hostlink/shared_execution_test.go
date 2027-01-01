package hostlink

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/hostexec"
	"panemux/internal/session"
)

type probeTestConn struct {
	block  chan struct{}
	err    error
	output []byte
	mu     sync.Mutex
	runs   int
}

func (c *probeTestConn) Run(ctx context.Context, _ string, stdin io.Reader) ([]byte, error) {
	if _, err := io.ReadAll(stdin); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.runs++
	block := c.block
	c.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c.output, c.err
}

func (c *probeTestConn) runCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs
}

func (c *probeTestConn) InspectGitContext(context.Context, string) (session.GitContext, error) {
	return session.GitContext{}, nil
}
func (c *probeTestConn) Ping(context.Context) error { return nil }
func (c *probeTestConn) Close() error               { return nil }

func probeAllFound(ids []string) []byte {
	lines := []string{probeHeader}
	for _, id := range ids {
		lines = append(lines, "cli "+id+" "+probeFound)
	}
	lines = append(lines, probeEnd)
	return []byte(strings.Join(lines, "\n") + "\n")
}

func TestProbeCompletionAnswersForTheConfiguredHost(t *testing.T) {
	for _, state := range []string{"panemux", "current", "replaced", "disconnected", "removed"} {
		t.Run(state, func(t *testing.T) {
			var observer *Observer
			hosts := []string{"dev"}
			current := &probeTestConn{}
			pool := hostexec.New(hostexec.Options{
				Hosts: func() []string { return hosts },
				Dial:  func(string) (hostexec.Conn, error) { return current, nil },
				RunLocal: func(context.Context, string) ([]byte, error) {
					return probeAllFound(observer.probeAgents), nil
				},
			})
			defer pool.Close()
			observer = New(Options{Execution: pool, Registrations: agent.Registrations()})
			defer observer.Close()
			current.output = probeAllFound(observer.probeAgents)
			name := "dev"
			old := current
			if state == "panemux" {
				name = ""
			} else {
				_, err := pool.Connect(context.Background(), name)
				require.NoError(t, err)
				switch state {
				case "replaced":
					require.NoError(t, pool.Reconnect(name))
					current = &probeTestConn{output: probeAllFound(observer.probeAgents)}
					_, err = pool.Connect(context.Background(), name)
					require.NoError(t, err)
				case "disconnected":
					pool.Forget(name)
				case "removed":
					pool.Retain(nil)
					observer.RetainHosts(nil)
				}
			}
			observer.probeRuns.Add(1)
			observer.probeHost(name, old, time.Now(), 0)
			observer.mu.Lock()
			_, found := observer.probes[name]
			observer.mu.Unlock()
			require.Equal(t, state != "removed", found)
		})
	}
}
