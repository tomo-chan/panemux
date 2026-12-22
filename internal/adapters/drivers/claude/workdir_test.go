package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestClaudeProjectDirName_ObservedEncoding is the traceable record issue #119
// asked for: the mapping panemux relies on, written out as cases rather than
// left implicit in one regex-free line of string replacement.
//
// It is observed behavior of Claude Code's own storage layout, not a
// documented API, which is why the host's file lookup does not depend on it
// being right forever.
func TestClaudeProjectDirName_ObservedEncoding(t *testing.T) {
	for _, tc := range []struct {
		name string
		cwd  string
		want string
	}{
		{
			name: "each separator becomes a dash, including the leading one",
			cwd:  "/workspace/user/project",
			want: "-workspace-user-project",
		},
		{
			name: "a dot inside a path segment becomes a dash too",
			cwd:  "/Users/dev.user/development/panemux",
			want: "-Users-dev-user-development-panemux",
		},
		{
			name: "a dotfile-style directory is not special",
			cwd:  "/workspace/user/.config/project",
			want: "-workspace-user--config-project",
		},
		{
			name: "a trailing separator is cleaned away first",
			cwd:  "/workspace/user/project/",
			want: "-workspace-user-project",
		},
		{
			name: "a dotted version directory keeps one dash per dot",
			cwd:  "/opt/tool-1.2.3/work",
			want: "-opt-tool-1-2-3-work",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, claudeProjectDirName(tc.cwd))
		})
	}
}
