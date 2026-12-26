package sshconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsValidHostName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "plain", input: "build-box", want: true},
		{name: "every accepted punctuation", input: "a-b_c.d", want: true},
		{name: "digits", input: "host01", want: true},
		{name: "empty", input: "", want: false},
		{name: "space", input: "bad name", want: false},
		{name: "semicolon", input: "bad;name", want: false},
		{name: "slash", input: "bad/name", want: false},
		{name: "colon", input: "bad:name", want: false},
		{name: "newline", input: "bad\nname", want: false},
		{name: "non ascii", input: "ホスト", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsValidHostName(tt.input))
		})
	}
}
