package relay

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateBodyRejectsNULAtFirstByte(t *testing.T) {
	err := ValidateBody("\x00payload")
	require.ErrorIs(t, err, ErrInvalidWrite)
	assert.Contains(t, err.Error(), "NUL")
}

func TestValidateBodyRelayLimitBoundary(t *testing.T) {
	require.NoError(t, ValidateBody(strings.Repeat("x", MaxBodyBytes)))
	err := ValidateBody(strings.Repeat("x", MaxBodyBytes+1))
	require.ErrorIs(t, err, ErrInvalidWrite)
	assert.Contains(t, err.Error(), "relay 1048576-byte limit")
}

func TestValidHostIDBoundaries(t *testing.T) {
	assert.True(t, ValidHostID("local"))
	assert.True(t, ValidHostID("ssh:build"))
	assert.False(t, ValidHostID("ssh:"))
	assert.False(t, ValidHostID("other"))
}

func TestValidateWriteOpaqueLengthBoundary(t *testing.T) {
	write := validWrite()
	write.Source.RowID = strings.Repeat("r", maxOpaqueWriteLength)
	require.NoError(t, ValidateWrite(write))

	write.Source.RowID = strings.Repeat("r", maxOpaqueWriteLength+1)
	err := ValidateWrite(write)
	require.ErrorIs(t, err, ErrInvalidWrite)
	assert.Contains(t, err.Error(), "exceeds")
}
