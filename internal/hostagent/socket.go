// Package hostagent implements user-owned observation over SSH streamlocal channels.
package hostagent

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"panemux/internal/cachedir"
)

const socketNetwork = "unix"

func SocketPath() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		var err error
		base, err = cachedir.Dir()
		if err != nil {
			return "", fmt.Errorf("agent cache directory: %w", err)
		}
		base = filepath.Join(base, "panemux")
	}
	if !filepath.IsAbs(base) {
		return "", errors.New("agent directory must be absolute")
	}
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		return filepath.Join(base, "agent", "agent.sock"), nil
	}
	return filepath.Join(base, "panemux", "agent.sock"), nil
}

func owned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(stat.Uid) == int64(os.Getuid())
}

func secureDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("agent directory must be absolute")
	}
	// Check ancestors before creation so MkdirAll never traverses a symlink.
	for p := path; p != string(filepath.Separator); p = filepath.Dir(p) {
		info, err := system.lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect agent directory: %w", err)
		}
		if !info.IsDir() {
			return errors.New("agent directory contains a symlink or non-directory")
		}
		if p == filepath.Dir(path) && (!owned(info) || info.Mode().Perm()&0022 != 0) {
			return errors.New("agent base directory must be user-owned and not writable by other users")
		}
	}
	if err := system.mkdirAll(path, 0700); err != nil {
		return fmt.Errorf("create agent directory: %w", err)
	}
	info, err := system.lstat(path)
	if err != nil {
		return fmt.Errorf("inspect agent directory: %w", err)
	}
	if !owned(info) || info.Mode().Perm() != 0700 {
		return errors.New("agent directory must be owned by this user with mode 0700")
	}
	return nil
}

func validateSocket(path string) error {
	if err := secureDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	info, err := system.lstat(path)
	if err != nil {
		return fmt.Errorf("inspect agent socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 || !owned(info) {
		return errors.New("agent socket must be owned by this user with mode 0600 and cannot be a symlink")
	}
	return nil
}

func listen(path string) (*net.UnixListener, error) {
	if err := secureDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	listener, err := system.listen(socketNetwork, &net.UnixAddr{Name: path, Net: socketNetwork})
	if err != nil {
		return nil, fmt.Errorf("bind agent socket: %w", err)
	}
	if err = system.chmod(path, 0600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("protect agent socket: %w", err)
	}
	return listener, nil
}
