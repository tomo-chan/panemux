package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"panemux/internal/ports"
)

// ErrInvalidLaunch is a launch or resume refused before anything ran.
var ErrInvalidLaunch = errors.New("invalid task launch")

// ErrNoStoppedTask is a resume whose session is not a stopped task of that
// agent on the host.
var ErrNoStoppedTask = errors.New("no stopped task of that agent with that session ID")

// LaunchError is a launch the host itself refused. Code is one of the words
// the launch script prints; the message is fixed per code, so nothing the
// host prints reaches the operator's screen.
type LaunchError struct {
	Code    string
	message string
}

// The words the launch script refuses with, one per way a host can refuse.
const (
	RefusedNoTmux          = "no-tmux"
	RefusedNoCWD           = "no-cwd"
	RefusedTmuxExists      = "tmux-exists"
	RefusedTmuxFailed      = "tmux-failed"
	RefusedPromptFile      = "prompt-file"
	RefusedShellNoHandover = "shell-no-handover"
	RefusedUnsupported     = "unsupported"
)

const shellNoHandoverMsg = "shell rc did not hand over to the agent (skip exec/exit if PANEMUX_TASK_LAUNCH is set)"

var launchErrorMessages = map[string]string{
	RefusedNoTmux:          "tmux is not installed on the host",
	RefusedNoCWD:           "the working directory does not exist on the host",
	RefusedTmuxExists:      "a tmux session with the task's name already exists on the host",
	RefusedTmuxFailed:      "tmux could not start the session on the host",
	RefusedPromptFile:      "the prompt could not be written to a temporary file on the host",
	RefusedShellNoHandover: shellNoHandoverMsg,
	RefusedUnsupported:     "panemux cannot start the agent that way",
}

func (e *LaunchError) Error() string {
	if e.message != "" {
		return e.message
	}
	return fmt.Sprintf("the host refused the launch (%q)", e.Code)
}

// LaunchComposer is the pure part of the launch use case: it validates the
// driver fragments, composes the fixed script once, and fills and reads it.
type LaunchComposer struct {
	launch             map[string]ports.LaunchDriver
	resume             map[string]ports.ResumeDriver
	messages           map[string]string
	validateRemotePath ports.RemotePathValidator
	script             string
	launchIDs          []string
}

const launchScriptCases = "{{AGENT_COMMANDS}}\n"

// ComposeLaunch validates the registrations' launch and resume ports and
// composes one fixed script in registration order. A capability is declared
// by the presence of its port, so a separate registry declaration cannot
// disagree with the composition.
func ComposeLaunch(
	registrations []ports.AgentRegistration, validateRemotePath ports.RemotePathValidator,
) (*LaunchComposer, error) {
	if validateRemotePath == nil {
		return nil, errors.New("no remote path validator")
	}
	composer := &LaunchComposer{
		launch: map[string]ports.LaunchDriver{}, resume: map[string]ports.ResumeDriver{},
		messages: map[string]string{}, validateRemotePath: validateRemotePath,
	}
	for code, msg := range launchErrorMessages {
		composer.messages[code] = msg
	}
	if err := composer.addDrivers(registrations); err != nil {
		return nil, err
	}
	var cases strings.Builder
	cases.WriteString("case $agent:$mode in\n")
	for _, registration := range registrations {
		id := registration.ID
		launch, launches := composer.launch[id]
		resume, resumes := composer.resume[id]
		if !launches && !resumes {
			continue
		}
		if launches {
			writeLaunchCase(&cases, id, LaunchNew, launch.NewCommand())
		}
		if resumes {
			writeLaunchCase(&cases, id, LaunchResume, resume.ResumeCommand())
		}
	}
	cases.WriteString("*) say 'error " + RefusedUnsupported + "'; exit 0 ;;\nesac\n")
	composer.script = strings.Replace(launchScriptTemplate, launchScriptCases, cases.String(), 1)
	return composer, nil
}

func (c *LaunchComposer) addDrivers(registrations []ports.AgentRegistration) error {
	seen := map[string]bool{}
	for _, registration := range registrations {
		id := registration.ID
		switch {
		case !ports.ValidAgentID(id):
			return fmt.Errorf("invalid agent ID %q", id)
		case seen[id]:
			return fmt.Errorf("agent %q is registered twice", id)
		}
		seen[id] = true
		if registration.Launch == nil && registration.Resume == nil {
			continue
		}
		c.messages["no-"+id] = id + " was not found on the host"
		if registration.Launch != nil {
			err := checkFragment(
				"launch", id, "run", registration.Launch.NewCommand(), registration.Launch.LaunchRefusals(),
			)
			if err != nil {
				return err
			}
			c.launch[id] = registration.Launch
			c.launchIDs = append(c.launchIDs, id)
			addRefusals(c.messages, registration.Launch.LaunchRefusals())
		}
		if registration.Resume != nil {
			err := checkFragment(
				"resume", id, "resume", registration.Resume.ResumeCommand(), registration.Resume.ResumeRefusals(),
			)
			if err != nil {
				return err
			}
			c.resume[id] = registration.Resume
			addRefusals(c.messages, registration.Resume.ResumeRefusals())
		}
	}
	return nil
}

func writeLaunchCase(b *strings.Builder, id string, mode LaunchMode, command string) {
	fmt.Fprintf(b, "%s:%s)\n%s\n  ;;\n", id, mode, strings.TrimRight(command, "\n"))
}

func addRefusals(messages, refusals map[string]string) {
	for code, msg := range refusals {
		messages[code] = msg
	}
}

var (
	validRefusalCode = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	scriptRefusal    = regexp.MustCompile(`say ['"]error ([^'"]*)['"]`)
)

// checkFragment checks that a driver fragment sets its variable, stays inside
// its case, and refuses only with codes the script or the driver declares.
func checkFragment(kind, id, variable, command string, refusals map[string]string) error {
	for code, msg := range refusals {
		switch {
		case !validRefusalCode.MatchString(code):
			return fmt.Errorf("%s driver %q: invalid refusal code %q", kind, id, code)
		case launchErrorMessages[code] != "" || code == RefusedUnsupported || strings.HasPrefix(code, "no-"):
			return fmt.Errorf("%s driver %q: refusal code %q is the launch script's own", kind, id, code)
		case msg == "":
			return fmt.Errorf("%s driver %q: refusal code %q has no message", kind, id, code)
		}
	}
	for _, marker := range []string{"{{", ";;", "esac"} {
		if strings.Contains(command, marker) {
			return fmt.Errorf("%s driver %q: its command holds %q", kind, id, marker)
		}
	}
	if !regexp.MustCompile(`(^|[\s;])` + variable + `=`).MatchString(command) {
		return fmt.Errorf("%s driver %q: its command does not set %s", kind, id, variable)
	}
	for _, m := range scriptRefusal.FindAllStringSubmatch(command, -1) {
		if _, ok := refusals[m[1]]; !ok && m[1] != "no-"+id {
			return fmt.Errorf("%s driver %q: its command refuses with %q, which it does not declare", kind, id, m[1])
		}
	}
	return nil
}

// CanLaunch reports whether the composer can start a new session of id.
func (c *LaunchComposer) CanLaunch(id string) bool {
	_, ok := c.launch[id]
	return ok
}

// LaunchAgents are the agents that can be launched, in registration order.
func (c *LaunchComposer) LaunchAgents() []string {
	return append([]string(nil), c.launchIDs...)
}

func (c *LaunchComposer) errorForCode(code string) *LaunchError {
	return &LaunchError{Code: code, message: c.messages[code]}
}
