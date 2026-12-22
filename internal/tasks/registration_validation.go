package tasks

import (
	"fmt"

	"panemux/internal/agent"
)

// checkRegistration checks one capability adapter against the registry: it
// is registered once, under an agent that declares the capability.
func checkRegistration(
	kind string, c agent.Capability, id agent.ID, known map[agent.ID]agent.Definition, seen map[agent.ID]bool,
) error {
	d, ok := known[id]
	switch {
	case !ok:
		return fmt.Errorf("%s adapter %q is not registered in the agent registry", kind, id)
	case !d.Has(c):
		return fmt.Errorf("%s adapter %q does not declare %s in the agent registry", kind, id, c)
	case seen[id]:
		return fmt.Errorf("%s adapter %q is registered twice", kind, id)
	}
	seen[id] = true
	return nil
}
