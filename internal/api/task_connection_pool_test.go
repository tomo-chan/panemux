package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"panemux/internal/app"
	"panemux/internal/fileops"
	"panemux/internal/hostexec"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type trackedTaskPoolConn struct {
	stubTaskConn
	closed atomic.Int32
}

func (c *trackedTaskPoolConn) Close() error { c.closed.Add(1); return nil }

func sshEnvWithWarmTaskPool(t *testing.T) (*sshConnectionsEnv, *atomic.Int32, *trackedTaskPoolConn) {
	t.Helper()
	e := newSSHConnectionsEnv(t, "Host secret\n HostName secret.invalid\n")
	t.Cleanup(e.h.Close)
	old := &trackedTaskPoolConn{stubTaskConn: stubTaskConn{output: taskCollection("old-target", "")}}
	dials := &atomic.Int32{}
	e.h.SetTaskService(composedTaskService(
		taskServiceTestOptions{Hosts: e.h.taskHostNames}, func(string) (hostexec.Conn, error) {
			if dials.Add(1) == 1 {
				return old, nil
			}
			return &stubTaskConn{output: []byte("new target cannot report tasks")}, nil
		}, nil, nil))
	result, _ := e.h.TaskEventSource().CollectHostLive(context.Background(), "secret")
	require.Equal(t, app.HostOK, result.Status)
	require.Equal(t, int32(1), dials.Load())
	return e, dials, old
}

func replaceTaskPoolConfig(t *testing.T, e *sshConnectionsEnv) {
	t.Helper()
	// Replay the PUT helper at the precise boundary before the old unlocked Reconnect.
	e.h.cfgMu.Lock()
	next := maps.Clone(e.cfg.SSHConnections)
	conn := next["secret"]
	conn.Host = "new.invalid"
	next["secret"] = conn
	ok := e.h.replaceSSHConnections(httptest.NewRecorder(), next)
	e.h.cfgMu.Unlock()
	require.True(t, ok)
}

func TestTaskConnectionChangesRedialBeforeAcceptingFreshCollection(t *testing.T) {
	for _, change := range []string{"recreated target", "recreated same target", "updated before unlocked reconnect"} {
		t.Run(change, func(t *testing.T) {
			e, dials, old := sshEnvWithWarmTaskPool(t)
			if change == "updated before unlocked reconnect" {
				replaceTaskPoolConfig(t, e)
			} else {
				require.Equal(t, 204, e.do(t, http.MethodDelete, sshConnectionsPath+"/secret", "").Code)
				target := "new.invalid"
				if change == "recreated same target" {
					target = "secret.invalid"
				}
				require.Equal(t, 201, e.do(t, http.MethodPost, sshConnectionsPath,
					`{"name":"secret","host":"`+target+`"}`).Code)
			}
			result, _ := e.h.TaskEventSource().CollectHostLive(context.Background(), "secret")
			assert.Equal(t, app.HostError, result.Status, "fresh collection must use the new target, which cannot report")
			assert.Equal(t, int32(2), dials.Load(), "the old pooled connection must not survive the config boundary")
			assert.Equal(t, int32(1), old.closed.Load())
		})
	}
}

func TestTaskConnectionUnchangedAndFailedSavePreservePool(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			e, dials, old := sshEnvWithWarmTaskPool(t)
			if fail {
				fileops.SetOpsForTest(t, (&fileops.Spy{RenameErr: errors.New("disk full")}).Ops())
			}
			e.h.cfgMu.Lock()
			next := maps.Clone(e.cfg.SSHConnections)
			if fail {
				conn := next["secret"]
				conn.Host = "new.invalid"
				next["secret"] = conn
			}
			ok := e.h.replaceSSHConnections(httptest.NewRecorder(), next)
			e.h.cfgMu.Unlock()
			require.Equal(t, !fail, ok)
			result, _ := e.h.TaskEventSource().CollectHostLive(context.Background(), "secret")
			assert.Equal(t, app.HostOK, result.Status)
			assert.Equal(t, int32(1), dials.Load())
			assert.Equal(t, int32(0), old.closed.Load())
		})
	}
}
