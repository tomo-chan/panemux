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

func (c *Client) LeaseMessages() (board.MessageClient, func(), error) {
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
func (c leasedClient) MessagesBefore(ctx context.Context, team, beforeID string, limit int) ([]board.Row, error) {
	return c.messagesBefore(ctx, team, beforeID, limit)
}
func (c leasedClient) Members(ctx context.Context, team string) ([]string, error) {
	return c.members(ctx, team)
}
func (c leasedClient) Send(ctx context.Context, team, from, to, body string) error {
	return c.send(ctx, team, from, to, body)
}
func (c leasedClient) WriteMessage(ctx context.Context, write board.MessageWrite) error {
	return c.writeMessage(ctx, write)
}
func (c *Client) Since(ctx context.Context, team, after string, limit int) ([]board.Row, error) {
	release, err := c.begin()
	if err != nil {
		return nil, err
	}
	defer release()
	return c.since(ctx, team, after, limit)
}
func (c *Client) MessagesBefore(ctx context.Context, team, beforeID string, limit int) ([]board.Row, error) {
	release, err := c.begin()
	if err != nil {
		return nil, err
	}
	defer release()
	return c.messagesBefore(ctx, team, beforeID, limit)
}
func (c *Client) Members(ctx context.Context, team string) ([]string, error) {
	release, err := c.begin()
	if err != nil {
		return nil, err
	}
	defer release()
	return c.members(ctx, team)
}
func (c *Client) Send(ctx context.Context, team, from, to, body string) error {
	release, err := c.begin()
	if err != nil {
		return err
	}
	defer release()
	return c.send(ctx, team, from, to, body)
}

func (c *Client) WriteMessage(ctx context.Context, write board.MessageWrite) error {
	release, err := c.begin()
	if err != nil {
		return err
	}
	defer release()
	return c.writeMessage(ctx, write)
}
