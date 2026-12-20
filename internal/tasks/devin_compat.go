package tasks

import (
	"io"

	devindriver "panemux/internal/adapters/drivers/devin"
)

// Devin's implementation has moved behind internal/ports. These compatibility
// names keep the existing composition roots and fixtures while the move is
// split from the registration rewrite.
type devinCollect = devindriver.Driver
type devinLock = devindriver.Lock
type devinSession = devindriver.Session
type devinCollected = devindriver.Collected

type devinLaunch struct{}

func (devinLaunch) newSession(r io.Reader) (string, string, error) {
	return devindriver.Driver{}.NewSession(r) //nolint:wrapcheck // transparent driver adapter
}
func (devinLaunch) validNewSessionID(id string) bool {
	return devindriver.Driver{}.ValidNewSessionID(id)
}
func (devinLaunch) validSessionID(id string) bool {
	return devindriver.Driver{}.ValidResumeSessionID(id)
}
func (devinLaunch) tmuxSessionFor(id string) string { return devindriver.Driver{}.TmuxSessionFor(id) }
func (devinLaunch) refusals() map[string]string     { return devindriver.Driver{}.LaunchRefusals() }
func (devinLaunch) note() string                    { return devindriver.Driver{}.LaunchNote() }
func (devinLaunch) newCommand() string              { return devindriver.Driver{}.NewCommand() }
func (devinLaunch) resumeCommand() string           { return devindriver.Driver{}.ResumeCommand() }

type devinSummarySource struct{}

func (devinSummarySource) validSessionID(id string) bool {
	return devindriver.Driver{}.ValidSummarySessionID(id)
}
func (devinSummarySource) logScript(sessionID string, log LogVersion) (string, error) {
	return devindriver.Driver{}.LogScript(sessionID, log) //nolint:wrapcheck // transparent driver adapter
}
func (devinSummarySource) excerpt(out []byte, sessionID string) (string, bool, error) {
	return devindriver.Driver{}.Excerpt(out, sessionID) //nolint:wrapcheck // transparent driver adapter
}
func (devinSummarySource) version() string { return devindriver.Driver{}.SourceVersion() }

type devinSummaryRunner struct{}

func (devinSummaryRunner) version() string { return devindriver.Driver{}.RunnerVersion() }
func (devinSummaryRunner) unexpectedModelWarning(model string) string {
	return devindriver.Driver{}.UnexpectedModelWarning(model)
}
func (devinSummaryRunner) newSummarizer() SummarizeFunc { return devindriver.Driver{}.NewSummarizer() }
