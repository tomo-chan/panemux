package tasks

import "panemux/internal/agent"

// taskRule is the task-board process rule of an agent in the registry.
func taskRule(id agent.ID) agent.TaskRule {
	d, ok := agent.Lookup(id)
	//coverage:exempt runs only if registry.go drops a needed agent or rule, which TestRegisteredAgents forbids
	if !ok || d.Detection.Task == nil {
		panic("tasks: agent " + string(id) + " has no task rule")
	}
	return *d.Detection.Task
}
