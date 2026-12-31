package agmsg

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// quoteArgsLikeSession mirrors internal/session's quoteArgs/shellQuotePath
// exactly (single-quote each argument, escaping embedded single quotes,
// join with spaces). It is duplicated here — rather than imported — because
// internal/board deliberately does not depend on internal/session; this
// test exists specifically to prove the executed script survives that real
// quoting discipline when actually interpreted by a POSIX shell.
func quoteArgsLikeSession(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func shellQuoteForTest(script string) string {
	return "'" + strings.ReplaceAll(script, "'", `'\''`) + "'"
}

// Observe the environment at the external-script boundary without running agmsg
// or touching a user's session/store. The write path's equivalent coverage is
// internal/agmsg/local_relay_test.go's fixture round trip, whose scripts run
// under the same scrubbed environment constant.
type selfNameObserver struct {
	t   *testing.T
	ssh bool
}

func (r selfNameObserver) Run(ctx context.Context, script string, args ...string) ([]byte, error) {
	r.t.Helper()
	require.Equal(r.t, "/opt/agmsg/scripts/api.sh", args[0])
	// Replace the external command with an inline environment observer.
	args = []string{"sh", "-c", `test "$AGMSG_SELF_NAME" = off || exit 42`}
	//nolint:gosec // fixed production script and inline observer, no external input
	command := exec.CommandContext(ctx, "sh", append([]string{"-c", script, "observer"}, args...)...)
	if r.ssh {
		//nolint:gosec // exercise SSH quoting with fixed test input
		command = exec.CommandContext(ctx, "sh", "-c",
			"sh -c "+shellQuoteForTest(script)+" observer "+quoteArgsLikeSession(args))
	}
	return command.CombinedOutput()
}

func TestAgmsgScriptsDisableSelfNaming(t *testing.T) {
	for _, inherited := range []string{"", "on", "off"} {
		for _, ssh := range []bool{false, true} {
			name := "local"
			if ssh {
				name = "ssh"
			}
			t.Run(name+"/inherited="+inherited, func(t *testing.T) {
				t.Setenv("AGMSG_SELF_NAME", inherited)
				client := NewRemoteAgmsgClient("host", "/opt/agmsg", selfNameObserver{t: t, ssh: ssh})
				_, err := client.Since(context.Background(), "team", "", 100)
				require.NoError(t, err)
			})
		}
	}
}
