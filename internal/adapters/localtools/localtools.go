package localtools

import "panemux/internal/ports"

// Tools executes local workspace tools behind ports.LocalWorkspaceTools.
type Tools struct{}

var _ ports.LocalWorkspaceTools = (*Tools)(nil)

// New returns the local workspace tools adapter.
func New() *Tools { return &Tools{} }
