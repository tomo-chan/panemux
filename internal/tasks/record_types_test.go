package tasks

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeLabels_CompatibilityAlias(t *testing.T) {
	labels, err := NormalizeLabels([]string{"  payment ", "payment", "決済"})
	require.NoError(t, err)
	assert.Equal(t, []string{"payment", "決済"}, labels)

	_, err = NormalizeLabels([]string{"\t"})
	require.ErrorIs(t, err, ErrInvalidRecord)
}
