package hostagent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"panemux/internal/hostagent/hostagentpb"
)

var ErrAlreadyRunning = errors.New("agent already running")

const AlreadyRunningExitCode = 75

// privateFile never follows an existing link, including for daemon logs and locks.
func privateFile(path string) (*os.File, error) {
	file, err := system.openFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, fmt.Errorf("open agent file: %w", err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !owned(info) || info.Mode().Perm() != 0600 {
		_ = file.Close()
		return nil, errors.New("agent file must be a private, user-owned regular file")
	}
	return file, nil
}

func ServeLocal(ctx context.Context, server *Server) error {
	path, err := SocketPath()
	if err != nil {
		return err
	}
	if err = secureDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	lock, err := privateFile(path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = system.flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("%w: %w", ErrAlreadyRunning, err)
	}
	defer func() { _ = system.flock(int(lock.Fd()), syscall.LOCK_UN) }()
	if _, err = system.lstat(path); err == nil {
		if err = validateSocket(path); err != nil {
			return err
		}
		// Only the lock owner may retire a socket left by a crashed daemon.
		if err = system.remove(path); err != nil {
			return fmt.Errorf("retire stale agent socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect agent socket: %w", err)
	}
	listener, err := listen(path)
	if err != nil {
		return err
	}
	return server.Serve(ctx, listener)
}

func dialLocal(ctx context.Context, path string) (net.Conn, error) {
	if err := validateSocket(path); err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("connect agent socket: %w", err)
	}
	return conn, nil
}

// Start launches this executable as a detached user daemon and waits for readiness.
func Start(ctx context.Context) (string, error) {
	path, err := SocketPath()
	if err != nil {
		return "", err
	}
	if err = secureDirectory(filepath.Dir(path)); err != nil {
		return "", err
	}
	if conn, dialErr := dialLocal(ctx, path); dialErr == nil {
		_ = conn.Close()
		return path, nil
	}
	executable, err := system.executable()
	if err != nil {
		return "", fmt.Errorf("resolve agent executable: %w", err)
	}
	logFile, err := privateFile(path + ".log")
	if err != nil {
		return "", err
	}
	defer logFile.Close()
	if err = logFile.Truncate(0); err != nil {
		return "", fmt.Errorf("truncate agent startup log: %w", err)
	}
	cmd := exec.Command(executable, serveCommand)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return "", fmt.Errorf("start agent daemon: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return waitForStart(ctx, path, logFile, exited)
}

func waitForStart(ctx context.Context, path string, logFile *os.File, exited <-chan error) (string, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("agent startup: %w", ctx.Err())
		case err := <-exited:
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == AlreadyRunningExitCode {
				exited = nil
				continue
			}
			data := make([]byte, 2048)
			n, _ := logFile.ReadAt(data, 0)
			return "", fmt.Errorf("agent exited during startup (%v): %s", err, data[:n])
		case <-ticker.C:
			if conn, dialErr := dialLocal(ctx, path); dialErr == nil {
				_ = conn.Close()
				return path, nil
			}
		}
	}
}

func Stop(ctx context.Context) error {
	path, err := SocketPath()
	if err != nil {
		return err
	}
	if _, statErr := system.lstat(path); errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	conn, err := dialLocal(ctx, path)
	if err != nil {
		return retireStoppedSocket(path, err)
	}
	defer conn.Close()
	return stopConnection(ctx, conn, path)
}

func singleUseStopDialer(conn net.Conn) func(context.Context, string) (net.Conn, error) {
	dialed := atomic.Bool{}
	return func(context.Context, string) (net.Conn, error) {
		if dialed.Swap(true) {
			return nil, errors.New("agent stop connection reused")
		}
		return conn, nil
	}
}

func stopConnection(ctx context.Context, conn net.Conn, path string) error {
	grpcConn, err := grpc.NewClient("passthrough:///hostagent-stop",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(singleUseStopDialer(conn)))
	if err != nil { //coverage:exempt grpc.NewClient validates only this fixed valid target and option set
		return fmt.Errorf("agent stop channel: %w", err)
	}
	defer grpcConn.Close()
	callCtx := ctx
	cancel := func() {}
	if _, ok := ctx.Deadline(); !ok {
		callCtx, cancel = context.WithTimeout(ctx, RPCTimeout)
	}
	defer cancel()
	response, err := hostagentpb.NewHostAgentClient(grpcConn).Stop(callCtx, &hostagentpb.StopRequest{Id: 1})
	if err != nil {
		return fmt.Errorf("stop agent: %w", err)
	}
	if response.GetId() != 1 {
		return errors.New("agent stop: invalid acknowledgement")
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, statErr := system.lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for agent stop: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func retireStoppedSocket(path string, dialErr error) error {
	if err := validateSocket(path); err != nil {
		return err
	}
	lock, err := privateFile(path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if system.flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return dialErr
	}
	if err = validateSocket(path); err != nil {
		return err
	}
	if err = system.remove(path); err != nil {
		return fmt.Errorf("retire stopped agent socket: %w", err)
	}
	return nil
}
