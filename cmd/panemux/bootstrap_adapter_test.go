package main

import (
	"context"
	"fmt"
	"panemux/internal/agent"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/host"
	"panemux/internal/session"
)

type testBootstrapWatcherConfig struct {
	Manager       *session.Manager
	PaneHosts     map[string]string
	ResolvedPaths map[string]string
	RunnerForHost func(string) host.Runner
	ResolvePath   func(context.Context, string) (string, error)
	Team          string
}
type testParticipation struct {
	board.Participation
	resolve func(context.Context, string) (string, error)
	runner  host.Runner
	id      string
}

func (p *testParticipation) Available(ctx context.Context) (bool, error) {
	if p.resolve != nil {
		path, err := p.resolve(ctx, p.id)
		if err != nil {
			return false, fmt.Errorf("%w: %w", board.ErrParticipationPath, err)
		}
		p.Participation = agmsg.NewClient(agmsg.ClientConfig{HostID: p.id, Path: path, Runner: p.runner})
		p.resolve = nil
	}
	return p.Participation.Available(ctx)
}
func newTestBootstrapWatcher(cfg testBootstrapWatcherConfig) *bootstrapWatcher {
	participants := map[string]board.Participation{}
	for _, id := range cfg.PaneHosts {
		runner := host.Runner(nil)
		if cfg.RunnerForHost != nil {
			runner = cfg.RunnerForHost(id)
		}
		if runner == nil {
			continue
		}
		path, ok := cfg.ResolvedPaths[id]
		if !ok && cfg.ResolvePath == nil {
			continue
		}
		participants[id] = &testParticipation{
			Participation: agmsg.NewClient(agmsg.ClientConfig{HostID: id, Path: path, Runner: runner}),
			runner:        runner, resolve: cfg.ResolvePath, id: id}
	}
	return newFixtureBootstrapWatcher(bootstrapWatcherConfig{
		Manager:              cfg.Manager,
		PaneHosts:            cfg.PaneHosts,
		Team:                 cfg.Team,
		ParticipationForHost: func(id string) board.Participation { return participants[id] }})
}

// Detection is injected only in legacy decision tests; production consumes the
// host observer and never invokes a pane's legacy fixture detector.
func newFixtureBootstrapWatcher(cfg bootstrapWatcherConfig) *bootstrapWatcher {
	cfg.Detect = func(paneID, _ string) (agent.ID, bool, error) {
		sess, ok := cfg.Manager.Get(paneID)
		if !ok {
			return "", false, nil
		}
		detector, ok := sess.(interface {
			DetectInteractiveAgent() (agent.ID, bool, error)
		})
		if !ok {
			return "", false, nil
		}
		return detector.DetectInteractiveAgent()
	}
	return newBootstrapWatcher(cfg)
}
