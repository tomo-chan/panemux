package hostlink

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/hostexec"
	"panemux/internal/session"
)

type probeTestConn struct {
	output []byte
}

func (c *probeTestConn) Run(_ context.Context, _ string, stdin io.Reader) ([]byte, error) {
	if _, err := io.ReadAll(stdin); err != nil {
		return nil, err
	}
	return c.output, nil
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

func TestProbeKeepsOnlyCurrentSharedConnectionResult(t *testing.T) {
	for _, state := range []string{"panemux", "current", "replaced", "removed"} {
		t.Run(state, func(t *testing.T) {
			var observer *Observer
			current := &probeTestConn{}
			pool := hostexec.New(hostexec.Options{
				Hosts: func() []string { return []string{"dev"} },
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
				if state == "replaced" {
					require.NoError(t, pool.Reconnect(name))
					current = &probeTestConn{output: probeAllFound(observer.probeAgents)}
					_, err = pool.Connect(context.Background(), name)
					require.NoError(t, err)
				}
				if state == "removed" {
					pool.Retain(nil)
				}
			}
			observer.probeRuns.Add(1)
			observer.probeHost(name, old, time.Now())
			observer.mu.Lock()
			_, found := observer.probes[name]
			observer.mu.Unlock()
			require.Equal(t, state == "panemux" || state == "current", found)
		})
	}
}
