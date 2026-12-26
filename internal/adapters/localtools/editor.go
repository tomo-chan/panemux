package localtools

import (
	"errors"
	"os/exec"
	"runtime"
)

// FindVSCode returns the path to the VSCode CLI binary, preferring a trusted
// composition override.
func (Tools) FindVSCode(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if p, err := exec.LookPath("code"); err == nil {
		return p, nil
	}
	// macOS fallback: bundled binary inside the .app
	if runtime.GOOS == "darwin" { //coverage:exempt darwin-only fallback; the coverage profile is built on Linux
		const appBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
		//coverage:exempt darwin-only fallback; the coverage profile is built on Linux
		if p, err := exec.LookPath(appBin); err == nil {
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
