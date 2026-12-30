package agmsgwrite

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/board"
)

func TestCanonicalMessageBody(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "unchanged", input: "payload", want: "payload"},
		{name: "multiple trailing LF", input: "payload\n\n", want: "payload"},
		{name: "CR before trailing LF", input: "payload\r\n", want: "payload\r"},
		{name: "leading LF", input: "\npayload\n", want: "\npayload"},
		{name: "embedded LF", input: "first\nsecond\n", want: "first\nsecond"},
		{name: "trailing spaces preserved", input: "payload  \n", want: "payload  "},
		{name: "LF only becomes empty", input: "\n\n", want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, CanonicalMessageBody(test.input))
		})
	}
}

func TestValidateMessageBodyRejectsCanonicalEmpty(t *testing.T) {
	for _, body := range []string{"", "\n", "\n\n"} {
		err := ValidateMessageBody(body)
		require.ErrorIs(t, err, board.ErrUnsupportedMessage)
	}
	require.NoError(t, ValidateMessageBody("\npayload"))
	require.NoError(t, ValidateMessageBody("payload\n"))
}

func TestValidateMessageBodyRejectsNULAtEveryPosition(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "leading", body: "\x00payload"},
		{name: "embedded", body: "pay\x00load"},
		{name: "trailing", body: "payload\x00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateMessageBody(test.body)
			require.ErrorIs(t, err, board.ErrUnsupportedMessage)
		})
	}
}
