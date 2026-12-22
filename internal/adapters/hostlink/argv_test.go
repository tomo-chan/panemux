package hostlink

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hexArgv(args ...string) string {
	var encoded bytes.Buffer
	for _, arg := range args {
		encoded.WriteString(arg)
		encoded.WriteByte(0)
	}
	return hex.EncodeToString(encoded.Bytes())
}

func TestParseArgvRow(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		pid, argv, ok := parseArgvRow("42 " + hexArgv("codex", "exec", "fix it", ""))
		require.True(t, ok)
		assert.Equal(t, 42, pid)
		assert.Equal(t, []string{"codex", "exec", "fix it", ""}, argv)
	})
	for name, line := range map[string]string{
		"bad pid":           "x " + hexArgv("codex"),
		"missing value":     "42 ",
		"non-hex":           "42 not-hex",
		"odd hex":           "42 0",
		"missing final NUL": "42 " + hex.EncodeToString([]byte("codex")),
		"empty argv0":       "42 " + hex.EncodeToString([]byte{0}),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, ok := parseArgvRow(line)
			assert.False(t, ok)
		})
	}
}
