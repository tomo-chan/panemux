package sshconfig

import "regexp"

var validHostName = regexp.MustCompile(`^[a-zA-Z0-9_.\-]+$`)

// IsValidHostName reports whether name is safe to use as an SSH connection
// identifier in a command argument or ssh_config Host line.
func IsValidHostName(name string) bool {
	return validHostName.MatchString(name)
}
