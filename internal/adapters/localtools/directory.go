package localtools

import (
	"io/fs"
	"os"
)

// ReadDir reads a host-local directory for workspace browsing. The error is
// returned unwrapped so the transport can preserve fs.ErrPermission and
// fs.PathError distinctions.
func (Tools) ReadDir(name string) ([]fs.DirEntry, error) {
	return os.ReadDir(name) //nolint:wrapcheck // preserve the filesystem error identity for response mapping
}
