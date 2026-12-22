package agmsg

import (
	"fmt"

	"panemux/internal/ports"
)

// ValidateBoardTypes checks the transport type names board registrations
// carry: every board registration must have a well-formed agmsg type, and no
// two registrations may use the same one.
func ValidateBoardTypes(registrations []ports.AgentRegistration) error {
	_, err := boardTypesByID(registrations)
	return err
}

func boardTypesByID(registrations []ports.AgentRegistration) (map[string]string, error) {
	byID := map[string]string{}
	idsByType := map[string]string{}
	for _, registration := range registrations {
		if registration.Board == nil {
			continue
		}
		agmsgType := registration.Board.AgmsgType
		if !ports.ValidAgentID(agmsgType) {
			return nil, fmt.Errorf("board registration %q has invalid agmsg type %q", registration.ID, agmsgType)
		}
		if first, duplicate := idsByType[agmsgType]; duplicate {
			return nil, fmt.Errorf("board registration %q duplicates agmsg type %q used by %q",
				registration.ID, agmsgType, first)
		}
		idsByType[agmsgType] = registration.ID
		byID[registration.ID] = agmsgType
	}
	return byID, nil
}
