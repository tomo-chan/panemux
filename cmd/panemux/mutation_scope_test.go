package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMutationScopeIncludesHostAgentRelayBoundary(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "mutation_scope.txt"))
	require.NoError(t, err)
	entries := map[string]bool{}
	for line := range strings.Lines(string(raw)) {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			entries[trimmed] = true
		}
	}
	for _, boundary := range []string{
		"internal/hostagent/relay_client.go",
		"internal/hostagent/relay_stream.go",
		"internal/hostagent/write.go",
	} {
		assert.True(t, entries[boundary], "mutation_scope.txt must include %s", boundary)
	}
}
