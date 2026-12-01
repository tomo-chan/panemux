package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRepoName(t *testing.T) {
	tests := []struct {
		name      string
		commonDir string
		root      string
		want      string
	}{
		{"main checkout", "/workspace/user/project/.git", "/workspace/user/project", "project"},
		{"linked worktree", "/workspace/user/project/.git", "/tmp/project-feature", "project"},
		{"bare repository", "/workspace/user/project.git", "/tmp/project-feature", "project"},
		{"submodule falls back to toplevel",
			"/workspace/user/project/.git/modules/lib", "/workspace/user/project/lib", "lib"},
		{"empty common dir falls back to toplevel", "", "/workspace/user/project", "project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, RepoName(tt.commonDir, tt.root))
		})
	}
}
