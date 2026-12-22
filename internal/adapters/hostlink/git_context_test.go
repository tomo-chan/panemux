package hostlink

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/hostexec"
	"panemux/internal/session"
)

type gitInspectConn struct {
	ctxErr error
	cwd    string
}

func (c *gitInspectConn) Run(context.Context, string, io.Reader) ([]byte, error) { return nil, nil }
func (c *gitInspectConn) InspectGitContext(_ context.Context, cwd string) (session.GitContext, error) {
	c.cwd = cwd
	if c.ctxErr != nil {
		return session.GitContext{}, c.ctxErr
	}
	return session.GitContext{Root: cwd, Branch: "main"}, nil
}
func (c *gitInspectConn) Ping(context.Context) error { return nil }
func (c *gitInspectConn) Close() error               { return nil }

func TestGitInspectorRequiresAnOpenConnection(t *testing.T) {
	pool := hostexec.New(hostexec.Options{})
	defer pool.Close()

	_, err := NewGitInspector(pool).InspectGitContext(context.Background(), "dev", "/repo")
	require.EqualError(t, err, "no connection to dev")
}

func TestGitInspectorUsesTheCurrentConnection(t *testing.T) {
	conn := &gitInspectConn{}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer pool.Close()
	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)

	got, err := NewGitInspector(pool).InspectGitContext(context.Background(), "dev", "/repo")
	require.NoError(t, err)
	assert.Equal(t, "/repo", conn.cwd)
	assert.Equal(t, session.GitContext{Root: "/repo", Branch: "main"}, got)
}

func TestGitInspectorNamesTheHostInInspectionErrors(t *testing.T) {
	conn := &gitInspectConn{ctxErr: errors.New("not a repository")}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer pool.Close()
	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)

	_, err = NewGitInspector(pool).InspectGitContext(context.Background(), "dev", "/repo")
	require.EqualError(t, err, "inspect git context on dev: not a repository")
}
