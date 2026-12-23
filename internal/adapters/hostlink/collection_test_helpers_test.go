package hostlink

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

// recordingCollection is an AgentCollection test double that records the
// rows and files the line-protocol parser hands it.
type recordingCollection struct {
	rows  map[string][]string
	files map[string]map[string][]byte
}

func newRecordingCollection() *recordingCollection {
	return &recordingCollection{rows: map[string][]string{}, files: map[string]map[string][]byte{}}
}

func (c *recordingCollection) AddRow(section, line string) {
	c.rows[section] = append(c.rows[section], line)
}

func (c *recordingCollection) AddFile(section, name string, data []byte) {
	if c.files[section] == nil {
		c.files[section] = map[string][]byte{}
	}
	c.files[section][name] = append([]byte(nil), data...)
}

func (c *recordingCollection) Prepared() ports.AgentCollection { return c }
func (c *recordingCollection) LiveSessions(ports.HostObservation) []ports.Session {
	return nil
}
func (c *recordingCollection) StoppedSessions(ports.HostObservation, []ports.Session) []ports.StoppedSession {
	return nil
}
func (c *recordingCollection) LogVersionFor(_ string, current *ports.LogVersion) *ports.LogVersion {
	return current
}

// testCollectionDriver is a CollectionDriver whose sections and hints are
// chosen by the test. Every collection it makes records what it is fed.
type testCollectionDriver struct {
	sections []ports.CollectSection
	hints    []string
}

func (d testCollectionDriver) Sections() []ports.CollectSection     { return d.sections }
func (d testCollectionDriver) ProcessHints() []string               { return d.hints }
func (d testCollectionDriver) NewCollection() ports.AgentCollection { return newRecordingCollection() }
func (d testCollectionDriver) StateNote(ports.StateNoteInput) string {
	return ""
}
func (d testCollectionDriver) withSections(sections ...ports.CollectSection) testCollectionDriver {
	d.sections = sections
	return d
}

func testRegistration(id string, collection ports.CollectionDriver) ports.AgentRegistration {
	return ports.AgentRegistration{ID: id, DisplayName: id, Collection: collection}
}

func composeTestPlans(t *testing.T, registrations ...ports.AgentRegistration) collectPlans {
	t.Helper()
	plans, err := composeCollect(registrations)
	require.NoError(t, err)
	return plans
}

func joinLines(lines ...string) []byte {
	return []byte(strings.Join(lines, "\n") + "\n")
}

// outputFor makes one complete output for run: the lines the test cares
// about, with every other declared section present but empty.
func outputFor(run collectRun, lines ...string) []byte {
	present := map[string]bool{}
	out := []string{"", collectHeader, "::now 5"}
	for _, line := range lines {
		if name, ok := strings.CutPrefix(line, "::section "); ok {
			present[name] = true
		}
		out = append(out, line)
	}
	for _, name := range run.sections {
		if !present[name] {
			out = append(out, "::section "+name)
		}
	}
	return joinLines(append(out, "::end")...)
}

func collectionOf(raw rawSnapshot, id string) *recordingCollection {
	return raw.Agents[id].(*recordingCollection)
}
