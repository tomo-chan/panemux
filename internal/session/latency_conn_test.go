package session

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type delayedChunk struct {
	due  time.Time
	data []byte
}

// latencyConn delivers each write after the current delay without serializing
// later writes behind it, so pipelined SSH traffic keeps its throughput.
type latencyConn struct {
	net.Conn
	queue  chan delayedChunk
	delay  *atomic.Int64
	mu     sync.Mutex
	closed bool
}

func newLatencyConn(conn net.Conn, delay *atomic.Int64) net.Conn {
	c := &latencyConn{Conn: conn, queue: make(chan delayedChunk, 4096), delay: delay}
	go func() {
		// After a failed write keep draining, so Write never blocks holding mu, which Close needs.
		failed := false
		for chunk := range c.queue {
			if failed {
				continue
			}
			time.Sleep(time.Until(chunk.due))
			_, err := conn.Write(chunk.data)
			failed = err != nil
		}
	}()
	return c
}

func (c *latencyConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, net.ErrClosed
	}
	c.queue <- delayedChunk{due: time.Now().Add(time.Duration(c.delay.Load())), data: append([]byte(nil), p...)}
	return len(p), nil
}

func (c *latencyConn) Close() error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.queue)
	}
	c.mu.Unlock()
	return c.Conn.Close()
}
