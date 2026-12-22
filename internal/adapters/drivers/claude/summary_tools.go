package claude

const (
	summaryToolBash  = "Bash"
	toolRead         = "Read"
	toolWrite        = "Write"
	toolEdit         = "Edit"
	toolMultiEdit    = "MultiEdit"
	toolNotebookEdit = "NotebookEdit"
)

// summaryDisallowedTools names the built-in tools the summarizing `claude -p`
// is explicitly denied. --tools "" already offers it none; this list is the
// layer that still holds if a settings key ever grants one back.
//
// It was established against the real CLI (v2.1.233), with --allowedTools
// scoped to a single tool:
//
//	--allowedTools alone                              -> Bash blocked
//	+ {"permissions":{"defaultMode":"acceptEdits"}}   -> Bash EXECUTED
//	+ --disallowedTools=Bash                          -> Bash blocked
//
// --allowedTools is a permission policy another policy layer can override;
// --disallowedTools survives that override.
//
// A wildcard (--disallowedTools="*") was rejected on evidence: the model
// still reported file tools as available under it.
//
// The list is an enumeration and will drift as the CLI gains tools — a known
// weakness, accepted because it is the only argv-level denial that holds.
// Its members are the tools that can act: execute, write, reach the network,
// spawn more agents, persist work, or contact anything outside this process.
func summaryDisallowedTools() []string {
	return []string{
		// Execution.
		summaryToolBash, "BashOutput", "KillBash", "Monitor",
		// Filesystem.
		toolRead, toolWrite, toolEdit, toolMultiEdit, toolNotebookEdit, "Glob", "Grep",
		// Spawning more agents, which would not inherit this scoping.
		"Agent", "Task", "TaskCreate", "TaskStop", "TaskUpdate", "TaskOutput",
		// Network egress.
		"WebFetch", "WebSearch",
		// Reaching anything outside this process.
		"SendMessage", "SendUserFile", "PushNotification", "Artifact",
		// Persistence and scheduling that outlives the query.
		"CronCreate", "CronDelete", "CronList", "ScheduleWakeup",
		// Arbitrary packaged behavior.
		"Skill", "Workflow", "DesignSync", "EnterWorktree", "ExitWorktree",
	}
}
