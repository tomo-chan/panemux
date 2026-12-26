package localtools

import (
	"errors"
	"os/exec"
	"runtime"
)

// FindVSCode returns the path to the VSCode CLI binary, preferring a trusted
// composition override.
func (Tools) FindVSCode(override string) (string, error) {
	return findVSCodeForPlatform(override, runtime.GOOS, exec.LookPath)
}

func findVSCodeForPlatform(
	override, goos string,
	lookPath func(string) (string, error),
) (string, error) {
	if override != "" {
		return override, nil
	}
	if p, err := lookPath("code"); err == nil {
		return p, nil
	}
	// macOS fallback: bundled binary inside the .app
	if goos == "darwin" {
		const appBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
		if p, err := lookPath(appBin); err == nil {
			return p, nil
		}
	}
	return "", errors.New("code binary not found")
}

// LaunchVSCode starts VSCode detached; the caller does not wait for it to exit.
func (Tools) LaunchVSCode(binary string, args []string) error {
	cmd := exec.Command(binary, args...)
	if err := cmd.Start(); err != nil {
		return err //nolint:wrapcheck // preserve the process start error for the API's established response
	}
	go cmd.Wait() //nolint:errcheck
	return nil
}
