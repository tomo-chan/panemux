package ports

import "strings"

// SplitInvocation separates a process into the program whose executable
// value the host reported and its arguments. Exact argv, when Linux collection
// supplies it, needs no guessing: the executable value remains the program
// while argv[1:] is the argument vector. Without exact argv, command must
// begin with executable's whole spelling — spaces included — for the rendered
// arguments to be used. macOS reports argv[0] in that value, so this exact
// strip is the normal case there. An empty executable keeps the legacy first
// field boundary of output that predates executable rows. A different or
// symlinked spelling leaves the arguments unknown rather than searching for a
// basename that may occur in a directory component or positional argument.
func SplitInvocation(command, executable string, exactArgv ...[]string) (
	program string, args []string, argsKnown bool,
) {
	if len(exactArgv) > 0 && len(exactArgv[0]) > 0 && exactArgv[0][0] != "" {
		program = executable
		if program == "" {
			program = exactArgv[0][0]
		}
		return program, exactArgv[0][1:], true
	}
	command = strings.TrimLeft(command, " \t")
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return "", nil, false
	}
	program, args = fields[0], fields[1:]
	if executable == "" {
		return program, args, true
	}
	program = executable
	if rest, ok := stripExactProgram(command, executable); ok {
		return program, strings.Fields(rest), true
	}
	return program, nil, false
}

func stripExactProgram(command, program string) (string, bool) {
	if program == "" || !strings.HasPrefix(command, program) {
		return "", false
	}
	rest := strings.TrimPrefix(command, program)
	return rest, rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t")
}
