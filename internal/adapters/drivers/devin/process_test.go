package devin

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

type devinInteractiveCase struct {
	name        string
	command     string
	interactive bool
}

func assertDevinInteractive(t *testing.T, cases []devinInteractiveCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.interactive, IsInteractiveDevin(tc.command, ""), tc.command)
		})
	}
}

func TestDevinProgram(t *testing.T) {
	cases := map[string]bool{
		"devin":                                true,
		"devin --version":                      true,
		"/usr/local/bin/devin --model opus":    true,
		"/usr/local/bin/DEVIN":                 true,
		"devin-nightly":                        false,
		"devinctl":                             false,
		"python /workspace/user/project/devin": false,
		"vim /workspace/user/project/devin":    false,
		"":                                     false,
		"   ":                                  false,
	}
	for command, want := range cases {
		assert.Equal(t, want, IsDevinProgram(command, ""), command)
	}
}

func TestInteractiveDevinFailsClosedWhenTheExecutableSpellingDoesNotMatch(t *testing.T) {
	const (
		devinLink   = "/home/demo/devin projects/bin/devin"
		devinTarget = "/opt/devin/bin/devin"
	)
	assert.True(t, IsDevinProgram(devinLink+" list", devinTarget), "the resolved executable still identifies the program")
	assert.False(t, IsInteractiveDevin(devinLink+" list", devinTarget), "the rendered boundary is ambiguous")
	assert.False(t,
		IsInteractiveDevin(devinLink+" list", devinTarget, []string{devinLink, "list"}),
		"exact argv keeps list non-interactive")
	assert.True(t,
		IsInteractiveDevin(devinLink, devinTarget, []string{devinLink}),
		"exact argv keeps a promptless session interactive")
}

func TestIsInteractiveDevinInteractiveForms(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"not the program", "devin-nightly", false},
		{"devin only as an argument", "python /workspace/user/project/devin", false},
		{"empty", "", false},
		{"plain", "devin", true},
		{"initial prompt", "devin fix the failing tests", true},
		{"unknown positional is a prompt", "devin brand-new-subcommand", true},
		{"unknown flag", "devin --future-flag", true},
		{"unknown short flag", "devin -x", true},
		{"cloud session", "devin --cloud", true},
		{"continue", "devin --continue", true},
		{"continue short", "devin -c", true},
		{"subcommand after a positional", "devin fix list", false},
		{"subcommand prefix is a prompt", "devin liste", true},
	})
}

func TestIsInteractiveDevinNonInteractiveFlags(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"print short", "devin -p hi", false},
		{"print short without a prompt", "devin -p", false},
		{"print short attached", "devin -p=hi", false},
		{"print short attached empty", "devin -p=", false},
		{"print short attached without equals", "devin -phi", false},
		{"print clustered after continue", "devin -cp", false},
		{"print before clustered resume text", "devin -pr", false},
		{"help clustered after continue", "devin -ch", false},
		{"version clustered after continue", "devin -cV", false},
		{"resume cluster consumes print-shaped text", "devin -rp", true},
		{"continue resume cluster opens the picker", "devin -cr", true},
		{"print long", "devin --print hi", false},
		{"print long without a prompt", "devin --print", false},
		{"print long attached", "devin --print=hi", false},
		{"print long attached empty", "devin --print=", false},
		{"print after a prompt", "devin fix -p", false},
		{"print before separator", "devin -p -- list", false},
		{"help short", "devin -h", false},
		{"help long", "devin --help", false},
		{"version short", "devin -V", false},
		{"version long", "devin --version", false},
		{"version after an option value", "devin --model opus --version", false},
	})
}

func TestIsInteractiveDevinSeparator(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"separator alone", "devin --", true},
		{"subcommand after separator is prompt text", "devin -- list", true},
		{"print after separator is prompt text", "devin -- -p", true},
		{"daemon after separator is prompt text", "devin -- daemon", true},
		{"subcommand before separator", "devin list -- json", false},
		{"option value before separator", "devin --model opus -- list", true},
		{"print flag where a required option's value would be", "devin --model -p", false},
	})
}

func TestIsInteractiveDevinResume(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"resume opens the picker", "devin --resume", true},
		{"resume short opens the picker", "devin -r", true},
		{"resume value", "devin --resume abc123", true},
		{"resume short value", "devin -r abc123", true},
		{"resume attached value", "devin --resume=abc123", true},
		{"resume attached subcommand-shaped value", "devin --resume=list", true},
		{"resume short attached value", "devin -r=abc123", true},
		{"subcommand-shaped resume value is the subcommand", "devin --resume list", false},
		{"subcommand-shaped short-resume value is the subcommand", "devin -r list", false},
		{"attached resume leaves a subcommand", "devin --resume=abc123 list", false},
		{"attached short resume leaves a subcommand", "devin -r=abc123 list", false},
		{"resume does not consume a flag", "devin --resume -p", false},
		{"resume before separator", "devin --resume -- list", true},
	})
}

func TestIsInteractiveDevinExportAndWorkspaceTrust(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"export without a path", "devin --export", true},
		{"export path", "devin --export out.json", true},
		{"subcommand-shaped export path is the subcommand", "devin --export list", false},
		{"attached export leaves a subcommand", "devin --export=out.json list", false},
		{"export before separator", "devin --export -- fix tests", true},
		{"export does not consume a flag", "devin --export --print", false},
		{"workspace trust without a value", "devin --respect-workspace-trust", true},
		{"workspace trust value", "devin --respect-workspace-trust false", true},
		{"subcommand-shaped workspace-trust value is the subcommand", "devin --respect-workspace-trust list", false},
		{"attached workspace trust leaves a subcommand", "devin --respect-workspace-trust=false list", false},
		{"workspace trust before separator", "devin --respect-workspace-trust -- list", true},
	})
}

func TestIsInteractiveDevinValueOptions(t *testing.T) {
	var cases []devinInteractiveCase
	for _, option := range strings.Fields("--prompt-file --config --permission-mode --process-model --model --verbosity") {
		cases = append(cases,
			devinInteractiveCase{
				name: option + " does not consume a subcommand", command: "devin " + option + " list",
				interactive: false,
			},
			devinInteractiveCase{
				name: option + " skips its value before a subcommand", command: "devin " + option + " value list",
				interactive: false,
			},
			devinInteractiveCase{
				name: option + " attached value leaves a subcommand", command: "devin " + option + "=value list",
				interactive: false,
			},
		)
	}
	assertDevinInteractive(t, cases)
}

func TestIsInteractiveDevinNonInteractiveSubcommands(t *testing.T) {
	subcommands := strings.Fields(
		"list ls rm cloud ssh forward desktop mcp rules skills " +
			"plugins models sandbox setup auth migrate completion doctor update " +
			"uninstall version acp daemon connect worker help",
	)
	var cases []devinInteractiveCase
	for _, subcommand := range subcommands {
		cases = append(cases, devinInteractiveCase{
			name: "subcommand " + subcommand, command: "devin " + subcommand, interactive: false,
		})
	}
	cases = append(cases,
		devinInteractiveCase{"value option before subcommand", "devin --model opus list", false},
		devinInteractiveCase{"attached value option before subcommand", "devin --model=opus list", false},
		devinInteractiveCase{"subcommand with its own arguments", "devin mcp add server", false},
	)
	assertDevinInteractive(t, cases)
}
