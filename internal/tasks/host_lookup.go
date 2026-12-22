package tasks

import "fmt"

// checkHost accepts the panemux host and the configured ssh_connections keys.
func (s *Service) checkHost(host string) error {
	if host == "" {
		return nil
	}
	for _, name := range s.hostNames() {
		if name == host {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrUnknownHost, host)
}

func hostName(host string) string {
	if host == "" {
		return "the panemux host"
	}
	return host
}

func resultError(result HostResult) string {
	if result.Status == HostConnecting {
		return "still connecting"
	}
	return result.Error
}
