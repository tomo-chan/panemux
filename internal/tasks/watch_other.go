//go:build !darwin && !linux

package tasks

import "errors"

// listProcs cannot read the process table here, so the gate always runs.
func listProcs() ([]watchedProc, error) {
	return nil, errors.New("no process table reader on this platform")
}

func procArgs(watchedProc) (string, error) {
	return "", errors.New("no process table reader on this platform")
}
