package agent

import "strconv"

// ID is the session's ID in the API: "local:<vendor>:<session ID>" on the
// panemux host and "ssh:<host>:<vendor>:<session ID>" on an ssh_connections
// host. A session whose vendor has not picked a session ID yet is named by
// its process, pid, as "pid-<pid>"; it gets another ID once it has one.
func (k Key) ID(pid int) string {
	session := k.SessionID
	if session == "" {
		session = "pid-" + strconv.Itoa(pid)
	}
	return HostIDPrefix(k.Host) + k.Vendor + ":" + session
}

// HostIDPrefix is what the ID of every session on host starts with: "local:"
// or "ssh:<host>:". One host's prefix can begin another's ("ssh:dev:" and a
// host named "dev:2"), so a prefix does not always name one host.
func HostIDPrefix(host string) string {
	if host == "" {
		return "local:"
	}
	return "ssh:" + host + ":"
}
