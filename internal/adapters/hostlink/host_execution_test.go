package hostlink

import (
	"context"
	"strings"
	"testing"

	"panemux/internal/host"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingHostExecution struct {
	host   host.Host
	script string
	args   []string
	calls  []string
}

func (r *recordingHostExecution) Run(_ context.Context, h host.Host, script string, args ...string) ([]byte, error) {
	r.host, r.script, r.args = h, script, append([]string(nil), args...)
	return []byte("out"), nil
}
func (r *recordingHostExecution) ValidateHost(name string) error {
	r.calls = append(r.calls, "validate:"+name)
	return nil
}
func (r *recordingHostExecution) Reconnect(name string) error {
	r.calls = append(r.calls, "reconnect:"+name)
	return nil
}
func (r *recordingHostExecution) Forget(name string) { r.calls = append(r.calls, "forget:"+name) }
func (r *recordingHostExecution) Retain(names []string) {
	r.calls = append(r.calls, "retain:"+strings.Join(names, ","))
}
func (r *recordingHostExecution) Close() { r.calls = append(r.calls, "close") }

func TestHostExecutionAdapterConvertsHostNamesAndDelegatesControl(t *testing.T) {
	backend := &recordingHostExecution{}
	execution := NewHostExecution(backend)

	out, err := execution.Run(context.Background(), "build-box", "printf '%s' \"$1\"", "value")
	require.NoError(t, err)
	assert.Equal(t, []byte("out"), out)
	assert.Equal(t, host.Host("build-box"), backend.host)
	assert.Equal(t, "printf '%s' \"$1\"", backend.script)
	assert.Equal(t, []string{"value"}, backend.args)

	require.NoError(t, execution.ValidateHost("build-box"))
	require.NoError(t, execution.Reconnect("build-box"))
	execution.Forget("build-box")
	execution.Retain([]string{"build-box"})
	execution.Close()
	assert.Equal(t,
		[]string{"validate:build-box", "reconnect:build-box", "forget:build-box", "retain:build-box", "close"},
		backend.calls,
	)
}
