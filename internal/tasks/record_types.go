package tasks

import "panemux/internal/ports"

// The task record values and label rules are persistence-boundary values in
// internal/ports. These aliases remain while the API compatibility shell does;
// new callers use the ports names directly.

type Record = ports.TaskRecord
type RecordKey = ports.TaskRecordKey

var ErrInvalidRecord = ports.ErrInvalidTaskRecord

const (
	MaxLabels      = ports.MaxTaskLabels
	MaxLabelLength = ports.MaxTaskLabelLength
)

// NormalizeLabels is the compatibility spelling of ports.NormalizeTaskLabels.
func NormalizeLabels(labels []string) ([]string, error) {
	return ports.NormalizeTaskLabels(labels) //nolint:wrapcheck // transparent compatibility alias
}
