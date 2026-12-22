package session

import (
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// workdirResolver is the resolver the agent's driver registered, nil when the
// agent has no workdir capability. The registry rejects a declaration and
// resolver that disagree when it is built.
func workdirResolver(id agent.ID) ports.WorkdirResolver {
	for _, registration := range agent.DriverRegistrations() {
		if registration.ID == string(id) && registration.Workdir {
			return registration.WorkdirResolver
		}
	}
	return nil
}

// resolveSessionWorkdirs is the working directories of the session id's
// process pid runs, none when the agent has no resolver or the session is not
// found. The session package owns host access and dispatch only; what any
// file, process, or database row means stays inside the driver behind the port.
func resolveSessionWorkdirs(h ports.WorkdirHost, id agent.ID, pid int) ([]string, error) {
	resolver := workdirResolver(id)
	if resolver == nil {
		return nil, nil
	}
	s, ok, err := resolver.Locate(h, pid)
	if err != nil || !ok {
		return nil, err
	}
	return resolver.Workdirs(h, s)
}
