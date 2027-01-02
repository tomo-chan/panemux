package events

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/domain/agent"
)

func TestPublisherReportsPropagationLatencies(t *testing.T) {
	src := newFakeSource()
	propagations := make(chan time.Duration, 4)
	p := New(src, Options{
		Interval: time.Hour,
		Buffer:   8,
		RecordPropagation: func(host string, elapsed time.Duration) {
			assert.Equal(t, "", host)
			propagations <- elapsed
		},
	})
	defer p.Close()
	_, frames, cancel := p.Subscribe()
	defer cancel()

	src.answer(t, "", okHost(""), liveTask("", "local:claude:a", agent.StateBusy))
	require.Equal(t, FrameHost, nextFrame(t, frames).Type)
	require.Equal(t, FrameTask, nextFrame(t, frames).Type)

	for i := 0; i < 2; i++ {
		select {
		case elapsed := <-propagations:
			assert.GreaterOrEqual(t, elapsed, time.Duration(0))
		case <-time.After(time.Second):
			t.Fatal("propagation latency was not recorded for each published frame")
		}
	}
}
