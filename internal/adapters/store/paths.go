package store

import (
	"os"
	"path/filepath"
)

// resolveWriteTarget is the file a write to path should replace: the target
// of a symlink at path, even one that does not exist yet, so the link
// survives the rename AtomicWrite does.
func resolveWriteTarget(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	dest, err := os.Readlink(path)
	if err != nil {
		return path
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(path), dest)
	}
	return dest
}
