package hostagent

import (
	"net"
	"os"
	"syscall"
)

// Keep host filesystem failures injectable without changing the process environment.
var system = struct {
	lstat      func(string) (os.FileInfo, error)
	mkdirAll   func(string, os.FileMode) error
	chmod      func(string, os.FileMode) error
	remove     func(string) error
	openFile   func(string, int, os.FileMode) (*os.File, error)
	executable func() (string, error)
	getwd      func() (string, error)
	createTemp func(string, string) (*os.File, error)
	readFile   func(string) ([]byte, error)
	flock      func(int, int) error
	listen     func(string, *net.UnixAddr) (*net.UnixListener, error)
}{os.Lstat, os.MkdirAll, os.Chmod, os.Remove, os.OpenFile, os.Executable, os.Getwd,
	os.CreateTemp, os.ReadFile, syscall.Flock, net.ListenUnix}
