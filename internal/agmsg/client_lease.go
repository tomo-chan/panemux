package agmsg

import (
	"context"
	"panemux/internal/board"
	"time"
)

func (c *Client) begin() (func(), error) {
	release := func() {}
	if c.beginCall != nil {
		var err error
		release, err = c.beginCall()
		if err != nil {
			return nil, err
		}
	}
	if c.revision != nil {
		revision := c.revision()
		c.mu.Lock()
		if c.seenRevision != revision {
			c.absent, c.resolvedPath = false, nil
			c.absentProbeInFlight = false
			c.absentRetryAt = time.Time{}
			c.seenRevision = revision
		}
		c.mu.Unlock()
	}
	return release, nil
}

// LeaseMessages admits one batch of reads under a single agmsg-tool
// admission. Writes are deliberately absent from the leased shape: delivery
// goes through the host agent's write RPC, not this client.
func (c *Client) LeaseMessages() (board.MessageReader, func(), error) {
	release, err := c.begin()
	if err != nil {
		return nil, nil, err
	}
	return leasedClient{c}, release, nil
}

type leasedClient struct{ *Client }

func (c leasedClient) Since(ctx context.Context, team, after string, limit int) ([]board.Row, error) {
	return c.since(ctx, team, after, limit)
}
func (c *Client) Since(ctx context.Context, team, after string, limit int) ([]board.Row, error) {
	release, err := c.begin()
	if err != nil {
		return nil, err
	}
	defer release()
	return c.since(ctx, team, after, limit)
}
