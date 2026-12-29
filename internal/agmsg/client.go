// Package agmsg implements the board messaging port using operator-installed
// agmsg scripts and the shared host execution port.
package agmsg

import (
	"context"
	"errors"
	"fmt"
	"log"
	"panemux/internal/board"
	"panemux/internal/host"
	"sync"
	"time"
)

const boardStartupProbeTimeout = 10 * time.Second
const DefaultPath = "~/.agents/skills/agmsg"

// DefaultAbsentRetryAfter bounds how often a host whose agmsg installation
// was confirmed absent is probed again for a manual installation.
const DefaultAbsentRetryAfter = time.Minute

// ClientConfig binds a message transport to one host. Polling does not wait for
// a pending dial; sends can use the waiting execution lane independently.
type ClientConfig struct {
	BeginCall        func() (func(), error)
	Revision         func() uint64
	Runner           host.Runner
	SendRunner       host.Runner
	WriteAgent       func(context.Context, board.MessageWrite) error
	Now              func() time.Time
	HostID           string
	Path             string
	AbsentRetryAfter time.Duration
}

func NewClient(cfg ClientConfig) *Client {
	path := cfg.Path
	if path == "" {
		path = DefaultPath
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	absentRetryAfter := cfg.AbsentRetryAfter
	if absentRetryAfter <= 0 {
		absentRetryAfter = DefaultAbsentRetryAfter
	}
	return &Client{beginCall: cfg.BeginCall, revision: cfg.Revision, id: cfg.HostID, path: path,
		runner: cfg.Runner, sendRunner: cfg.SendRunner, writeAgent: cfg.WriteAgent,
		now: now, absentRetryAfter: absentRetryAfter}
}

var (
	_ board.MessageClient       = (*Client)(nil)
	_ board.MessageMemberLister = (*Client)(nil)
)

type remoteMessageClient interface {
	board.MessageClient
	board.MessageMemberLister
}

func resolveHostAgmsgPath(ctx context.Context, runner host.Runner, path string) (string, error) {
	resolved, err := ResolveRemoteAgmsgPath(ctx, runner, path)
	if err != nil {
		return "", fmt.Errorf("resolve host agmsg path: %w", err)
	}
	return resolved, nil
}

// Client resolves a host lazily. Transport failures leave it retryable;
// a confirmed absent install is retried on a bounded schedule, and immediately
// when the tool manager changes its revision. Discovery is published once;
// probes leave the cache mutex free while doing I/O.
type Client struct {
	runner              host.Runner
	sendRunner          host.Runner
	writeAgent          func(context.Context, board.MessageWrite) error
	absentRetryAt       time.Time
	beginCall           func() (func(), error)
	revision            func() uint64
	now                 func() time.Time
	resolvedPath        *string
	id, path            string
	absentRetryAfter    time.Duration
	mu                  sync.Mutex
	seenRevision        uint64
	absent              bool
	absentProbeInFlight bool
}

func (c *Client) HostID() string { return c.id }
func (c *Client) ready(ctx context.Context, runner host.Runner) (remoteMessageClient, error) {
	c.mu.Lock()
	client, known := c.cachedClient(runner)
	absentRetry := !known && c.absent
	c.mu.Unlock()
	if known {
		return client, nil
	}
	ctx, cancel := context.WithTimeout(ctx, boardStartupProbeTimeout)
	defer cancel()
	path, err := resolveHostAgmsgPath(ctx, runner, c.path)
	if err != nil {
		if absentRetry {
			c.endAbsentRetryProbe()
		}
		return nil, err
	}
	present, err := RemoteAgmsgPresent(ctx, runner, path)
	if err != nil {
		if absentRetry {
			c.endAbsentRetryProbe()
		}
		return nil, fmt.Errorf("probe agmsg presence: %w", err)
	}
	if !present {
		return c.finishProbe(runner, path, false, "", nil, absentRetry), nil
	}
	version, versionErr := RemoteAgmsgVersion(ctx, runner, path)
	return c.finishProbe(runner, path, true, version, versionErr, absentRetry), nil
}

// cachedClient requires mu. The cache records discovery, not the execution lane.
// A due absence retry is marked before probing so transport failures cannot
// turn every relay poll into another SSH probe.
func (c *Client) cachedClient(runner host.Runner) (remoteMessageClient, bool) {
	if c.absent {
		now := c.now()
		if c.absentProbeInFlight || now.Before(c.absentRetryAt) {
			return nil, true
		}
		c.absentProbeInFlight = true
		c.absentRetryAt = now.Add(c.absentRetryAfter)
		return nil, false
	}
	if c.resolvedPath == nil {
		return nil, false
	}
	return NewRemoteAgmsgClient(c.id, *c.resolvedPath, runner), true
}

func (c *Client) endAbsentRetryProbe() {
	c.mu.Lock()
	c.absentProbeInFlight = false
	c.mu.Unlock()
}

// Probes run outside mu so a send waiting for SSH cannot block polling.
// Concurrent successful discoveries publish one cache entry and one warning.
func (c *Client) finishProbe(
	runner host.Runner, path string, present bool, version string, versionErr error, absentRetry bool,
) remoteMessageClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	if absentRetry {
		c.absentProbeInFlight = false
	}
	if !c.absent && c.resolvedPath != nil {
		return NewRemoteAgmsgClient(c.id, *c.resolvedPath, runner)
	}
	if !present {
		if !c.absent {
			log.Printf("Warning: agent board: no agmsg installation at %q on host %q, skipping that host", path, c.id)
		}
		c.absent = true
		c.resolvedPath = nil
		c.absentRetryAt = c.now().Add(c.absentRetryAfter)
		return nil
	}
	if versionErr != nil {
		log.Printf("Warning: agent board: reading agmsg version on host %q: %v", c.id, versionErr)
	} else if warning := VersionMismatchWarning(c.id, version); warning != "" {
		log.Printf("Warning: %s", warning)
	}
	c.absent = false
	c.absentProbeInFlight = false
	c.absentRetryAt = time.Time{}
	c.resolvedPath = &path
	return NewRemoteAgmsgClient(c.id, path, runner)
}

func (c *Client) since(ctx context.Context, team, after string, limit int) ([]board.Row, error) {
	client, err := c.ready(ctx, c.runner)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, board.ErrMessagesUnavailable
	}
	rows, err := client.Since(ctx, team, after, limit)
	if err != nil {
		return nil, fmt.Errorf("read host messages: %w", err)
	}
	return rows, nil
}
func (c *Client) messagesBefore(ctx context.Context, team, beforeID string, limit int) ([]board.Row, error) {
	client, err := c.ready(ctx, c.runner)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, board.ErrMessagesUnavailable
	}
	rows, err := client.MessagesBefore(ctx, team, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("read host message pages: %w", err)
	}
	return rows, nil
}

func (c *Client) members(ctx context.Context, team string) ([]string, error) {
	client, err := c.ready(ctx, c.runner)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, board.ErrMessagesUnavailable
	}
	members, err := client.Members(ctx, team)
	if err != nil {
		return nil, fmt.Errorf("read host message roster: %w", err)
	}
	return members, nil
}

func validateWriteMessage(write board.MessageWrite) error {
	if write.ID.Team != write.Team {
		return errors.New("agmsg: write id team does not match write team")
	}
	if err := validateIdentifiers(write.Team, write.From, write.To); err != nil {
		return err
	}
	return validateMessageBody(write.Body)
}

func (c *Client) writeMessage(ctx context.Context, write board.MessageWrite) error {
	if c.writeAgent == nil {
		if c.id != host.Local.BoardID() {
			return fmt.Errorf(
				"agmsg: no host-agent writer configured for remote host %q: %w", c.id, board.ErrMessageWriterMissing)
		}
		return c.send(ctx, write.Team, write.From, write.To, write.Body)
	}
	if err := validateWriteMessage(write); err != nil {
		return err
	}
	if err := c.writeAgent(ctx, write); err != nil {
		return fmt.Errorf("write host agent message: %w", err)
	}
	return nil
}

func (c *Client) send(ctx context.Context, team, from, to, body string) error {
	if err := validateMessageBody(body); err != nil {
		return err
	}
	runner := c.sendRunner
	if runner == nil {
		runner = c.runner
	}
	client, err := c.ready(ctx, runner)
	if err != nil {
		return err
	}
	if client == nil {
		return errors.New("agmsg is not installed on host")
	}
	if err := client.Send(ctx, team, from, to, body); err != nil {
		return fmt.Errorf("send host message: %w", err)
	}
	return nil
}
