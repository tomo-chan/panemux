package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitSignature_DependsOnEveryPart(t *testing.T) {
	k := Key{Host: "h", Vendor: "claude", SessionID: "s"}
	base := WaitSignature(k, 1000, "k")
	require.NotEmpty(t, base)
	assert.Equal(t, base, WaitSignature(k, 1000, "k"))
	for name, sig := range map[string]string{
		"vendor":  WaitSignature(Key{Host: "h", Vendor: "codex", SessionID: "s"}, 1000, "k"),
		"host":    WaitSignature(Key{Host: "g", Vendor: "claude", SessionID: "s"}, 1000, "k"),
		"session": WaitSignature(Key{Host: "h", Vendor: "claude", SessionID: "t"}, 1000, "k"),
		"start":   WaitSignature(k, 1001, "k"),
		"kind":    WaitSignature(k, 1000, "l"),
		// A separator inside one part must not let two parts trade bytes.
		"shifted": WaitSignature(Key{Host: "h", Vendor: "claude", SessionID: "s\x00"}, 1000, "k"),
	} {
		assert.NotEqual(t, base, sig, name)
	}
	assert.Empty(t, WaitSignature(k, 0, "k"), "no wait start")
	assert.Empty(t, WaitSignature(Key{Host: "h", Vendor: "claude"}, 1000, "k"), "no session")
}

// The value is what browsers already remember, so its recipe is pinned.
func TestWaitSignature_IsStable(t *testing.T) {
	assert.Equal(t,
		"w1-2e2f5fcc43ee92c9b0c8c093ca71fb36d1a3f0c6fa2143ab8af8919893f92dfd",
		WaitSignature(Key{Host: "h", Vendor: "claude", SessionID: "s"}, 1000, "k"))
}
