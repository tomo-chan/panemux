package api

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/app"
	"panemux/internal/domain/events"
	"panemux/internal/host"
	"panemux/internal/hosttools"
	"panemux/internal/session"
)

func TestDerivedEventPublishers(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)

	// Nil publishers are inert: API-only tests embed handlers without a stream.
	h.PublishAvailability("")

	var recompute func() []app.Availability
	var hostName string
	h.SetAvailabilityPublisher(func(name string, fn func() []app.Availability) {
		hostName, recompute = name, fn
	})
	h.PublishAvailability("")
	assert.Equal(t, "", hostName)
	require.NotNil(t, recompute,
		"the handler hands the recomputation to the publisher, which runs it under its serialization")
	require.NotEmpty(t, recompute(), "the registry's launch and resume capabilities are always answered")
}

func TestSetHostToolPublisherWithoutHostToolsIsInert(t *testing.T) {
	h := &Handler{}
	called := false
	h.SetHostToolPublisher(func(func() *events.HostToolView) { called = true })
	assert.False(t, called, "without host tools there is no materialized state to backfill")
}

func TestHostToolEventPublisher(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)
	h.hostTools.Close()
	h.hostTools = hosttools.New(hosttools.Options{
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgmsgTool: manualAgmsgTool{}},
	})

	change := hosttools.Change{ID: hosttools.AgmsgTool, Host: host.Local}
	h.PublishHostTool(change) // nil publisher: inert
	_, err := h.hostTools.Check(context.Background(), hosttools.AgmsgTool, host.Local)
	require.NoError(t, err)

	var recompute func() *events.HostToolView
	published := 0
	h.SetHostToolPublisher(func(fn func() *events.HostToolView) { recompute = fn; published++ })
	require.Equal(t, 1, published, "connecting the stream backfills the states already known before it")
	h.PublishHostTool(change)
	require.Equal(t, 2, published)
	require.NotNil(t, recompute,
		"the handler hands the recomputation to the publisher, which runs it under its serialization")
	view := recompute()
	require.NotNil(t, view)
	assert.Equal(t, "", view.Host)
	assert.Equal(t, "agmsg", view.Tool)
	assert.Equal(t, "missing", view.State.Status)

	h.hostTools.ForgetHost(host.Local)
	assert.Nil(t, recompute(), "a forgotten host has no fresh host-tool answer to resurrect")
}

func TestHostToolPublisherConnectionIsSynchronized(t *testing.T) {
	h := &Handler{hostTools: hosttools.New(hosttools.Options{})}
	t.Cleanup(h.hostTools.Close)
	publish := func(func() *events.HostToolView) {}
	change := hosttools.Change{ID: hosttools.AgmsgTool, Host: host.Local}

	var wg sync.WaitGroup
	for range 100 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.SetHostToolPublisher(publish)
		}()
		go func() {
			defer wg.Done()
			h.PublishHostTool(change)
		}()
	}
	wg.Wait()
}

func TestTaskEventSourceReadsHostToolIdentityRevisions(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)
	source := h.TaskEventSource().(events.HostIdentitySource)
	before := source.HostIdentityRevision("gpu-box")
	h.hostTools.ForgetHost("gpu-box")
	assert.Equal(t, before+1, source.HostIdentityRevision("gpu-box"))
}
