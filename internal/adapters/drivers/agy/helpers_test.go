package agy

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"panemux/internal/homedir"
)

func runLocal(ctx context.Context, script string) ([]byte, error) {
	home, err := homedir.Dir()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "sh", "-s", "--")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	return cmd.Output()
}
