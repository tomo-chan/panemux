package agy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

type agyInteractiveCase struct {
	name        string
	command     string
	interactive bool
}

func assertAgyInteractive(t *testing.T, cases []agyInteractiveCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.interactive, IsInteractiveAgy(tc.command, ""), tc.command)
		})
	}
}

func TestAgyProgram(t *testing.T) {
	cases := map[string]bool{
		"agy":                                true,
		"agy --mode plan":                    true,
		"/usr/local/bin/agy --mode plan":     true,
		"agy-beta":                           true,
		"agy-1.0":                            true,
		"/opt/antigravity/bin/agy-nightly":   true,
		"/usr/local/bin/AGY":                 false,
		"agyx":                               false,
		"xagy":                               false,
		"python /workspace/user/project/agy": false,
		"vim /workspace/user/project/agy":    false,
		"":                                   false,
		"   ":                                false,
	}
	for command, want := range cases {
		assert.Equal(t, want, IsAgyProgram(command, ""), command)
	}
}

func TestInteractiveAgyFailsClosedWhenTheExecutableSpellingDoesNotMatch(t *testing.T) {
	const (
		agyLink   = "/home/demo/agy projects/bin/agy"
		agyTarget = "/opt/agy/bin/agy"
	)
	subcommand := agyNonInteractiveSubcommands[0]
	assert.True(t, IsAgyProgram(agyLink+" "+subcommand, agyTarget), "the resolved executable still identifies the program")
	assert.False(t, IsInteractiveAgy(agyLink+" "+subcommand, agyTarget), "the rendered boundary is ambiguous")
	assert.False(t,
		IsInteractiveAgy(agyLink+" "+subcommand, agyTarget, []string{agyLink, subcommand}),
		"exact argv keeps the subcommand non-interactive")
	assert.True(t,
		IsInteractiveAgy(agyLink, agyTarget, []string{agyLink}),
		"exact argv keeps a promptless session interactive")
}

func TestInteractiveAgyInteractiveForms(t *testing.T) {
	assertAgyInteractive(t, []agyInteractiveCase{
		{"not the program", "agyx", false},
		{"agy only as an argument", "python /workspace/user/project/agy", false},
		{"empty", "", false},
		{"plain", "agy", true},
		{"versioned binary", "agy-beta", true},
		{"versioned binary with an option", "agy-1.0 --mode plan", true},
		{"continue", "agy --continue", true},
		{"continue short", "agy -c", true},
		{"prompt interactive", "agy --prompt-interactive write tests", true},
		{"prompt interactive short", "agy -i write tests", true},
		{"resume", "agy --resume 8f6f3f82", true},
		{"resume short", "agy -r 8f6f3f82", true},
		{"conversation", "agy --conversation 8f6f3f82", true},
		{"remote-control session flag", "agy --remote-control", true},
		{"unknown positional", "agy brand-new-subcommand", true},
		{"unknown flag", "agy --future-flag", true},
		{"unknown short flag", "agy -x", true},
	})
}

func TestInteractiveAgyHeadlessFlags(t *testing.T) {
	assertAgyInteractive(t, []agyInteractiveCase{
		{"print short", "agy -p write tests", false},
		{"print short without a prompt", "agy -p", false},
		{"print short attached with equals", "agy -p=write-tests", false},
		{"print long", "agy --print write tests", false},
		{"print long without a prompt", "agy --print", false},
		{"print long attached", "agy --print=write-tests", false},
		{"prompt long", "agy --prompt write tests", false},
		{"prompt long without a prompt", "agy --prompt", false},
		{"prompt long attached", "agy --prompt=write-tests", false},
		{"print after a value option", "agy --model default -p write tests", false},
		{"print after an unknown positional", "agy notes -p write tests", false},
		{"print after the separator is invalid input", "agy -- -p", false},
	})
}

func TestInteractiveAgyNonInteractiveSubcommands(t *testing.T) {
	subcommands := strings.Fields(
		"acp agent agents changelog conversations help install login logout mcp mic-serve models " +
			"plugin plugins remote-control server update usage",
	)
	var cases []agyInteractiveCase
	for _, subcommand := range subcommands {
		cases = append(cases,
			agyInteractiveCase{
				name: "subcommand " + subcommand, command: "agy " + subcommand, interactive: false,
			},
			agyInteractiveCase{
				name: "versioned subcommand " + subcommand, command: "agy-beta " + subcommand, interactive: false,
			},
		)
	}
	cases = append(cases,
		agyInteractiveCase{"subcommand after a startup option", "agy --mode plan acp", false},
		agyInteractiveCase{"subcommand with its own arguments", "agy mcp add server", false},
		agyInteractiveCase{"subcommand after the separator", "agy -- acp", false},
	)
	assertAgyInteractive(t, cases)
}

func TestInteractiveAgyReviewedCommandShapes(t *testing.T) {
	assertAgyInteractive(t, []agyInteractiveCase{
		{"server", "agy server", false},
		{"server run", "agy server run", false},
		{"login", "agy login", false},
		{"logout", "agy logout", false},
		{"agentview stays interactive", "agy agentview", true},
		{"agentview search server stays interactive", "agy agentview server", true},
		{"agentview search login stays interactive", "agy agentview login", true},
		{"agentview search logout stays interactive", "agy agentview logout", true},
		{"prompt-interactive consumes a subcommand-shaped prompt", "agy -i help", true},
		{"model consumes a subcommand-shaped value", "agy --model agents", true},
		{"subcommand after a separate option value", "agy --project x agents", false},
		{"server after a separate option value", "agy --model x server", false},
		{"server after a hub port value", "agy --hub-port 4400 server", false},
		{"server after a single-dash model value", "agy -model x server", false},
		{"login after a single-dash hub port value", "agy -hub-port 4400 login", false},
		{"agentview search after a single-dash model value", "agy -model x agentview server", true},
		{"separator alone still opens the root session", "agy --", true},
		{"non-interactive subcommand after the separator", "agy -- acp", false},
		{"server after the separator", "agy -- server", false},
		{"unknown positional after the separator", "agy -- brand-new-subcommand", true},
		{"flag-shaped positional after the separator", "agy -- -p", false},
	})
}

// The root value-taking global flags below are the complete list verified
// against agy 1.6.2's root and subcommand --help output.
func TestAgyValueOptionsMatchAgy162Help(t *testing.T) {
	expected := strings.Fields(
		"--add-dir --agent --conversation -r --resume --effort --hub-port -i --prompt-interactive " +
			"--input-format --json-schema --log-file --mode --model --output-format " +
			"--print-timeout --project --settings",
	)
	assert.Len(t, agyValueOptions, len(expected))
	for _, option := range expected {
		assert.True(t, agyValueOptions[option], option)
	}
}

func TestInteractiveAgyValueOptions(t *testing.T) {
	options := strings.Fields(
		"--add-dir --agent --conversation -r --resume --effort --hub-port -i --prompt-interactive " +
			"--input-format --json-schema --log-file --mode --model --output-format " +
			"--print-timeout --project --settings",
	)
	var cases []agyInteractiveCase
	for _, option := range options {
		cases = append(cases,
			agyInteractiveCase{
				name: option + " consumes a subcommand-shaped value", command: "agy " + option + " acp",
				interactive: true,
			},
			agyInteractiveCase{
				name: option + " leaves a later subcommand", command: "agy " + option + " value acp",
				interactive: false,
			},
		)
		if strings.HasPrefix(option, "--") {
			singleDash := "-" + strings.TrimPrefix(option, "--")
			cases = append(cases,
				agyInteractiveCase{
					name: singleDash + " consumes a subcommand-shaped value", command: "agy " + singleDash + " acp",
					interactive: true,
				},
				agyInteractiveCase{
					name: singleDash + " leaves a later subcommand", command: "agy " + singleDash + " value acp",
					interactive: false,
				},
				agyInteractiveCase{
					name: option + " attached value leaves a subcommand", command: "agy " + option + "=value acp",
					interactive: false,
				},
			)
		}
	}
	assertAgyInteractive(t, cases)
}
