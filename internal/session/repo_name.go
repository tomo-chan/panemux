package session

import (
	"path/filepath"
	"strings"
)

// RepoName names the repository a working tree belongs to. It reads the
// shared git directory (`git rev-parse --git-common-dir`) so every linked
// worktree reports its repository's name rather than its own directory name.
func RepoName(commonDir, root string) string {
	base := filepath.Base(commonDir)
	switch {
	case commonDir == "":
	case base == ".git":
		return filepath.Base(filepath.Dir(commonDir))
	case strings.HasSuffix(base, ".git"):
		return strings.TrimSuffix(base, ".git")
	}
	return filepath.Base(root)
}
