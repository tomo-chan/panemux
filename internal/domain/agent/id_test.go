package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKeyID_NamesTheHostTheVendorAndTheSession(t *testing.T) {
	assert.Equal(t, "local:claude:s1", Key{Vendor: "claude", SessionID: "s1"}.ID(7))
	assert.Equal(t, "ssh:box:codex:s1", Key{Host: "box", Vendor: "codex", SessionID: "s1"}.ID(7))
	assert.Equal(t, "local:codex:pid-7", Key{Vendor: "codex"}.ID(7), "no session yet: its process names it")
	assert.Equal(t, "ssh:box:claude:pid-42", Key{Host: "box", Vendor: "claude"}.ID(42))
}

func TestHostIDPrefix_IsWhatEveryIDOfTheHostStartsWith(t *testing.T) {
	assert.Equal(t, "local:", HostIDPrefix(""))
	assert.Equal(t, "ssh:box:", HostIDPrefix("box"))
	for _, host := range []string{"", "box"} {
		assert.Equal(t, HostIDPrefix(host)+"claude:s1", Key{Host: host, Vendor: "claude", SessionID: "s1"}.ID(0))
	}
}
