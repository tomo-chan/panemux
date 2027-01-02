package app

import (
	"fmt"
	"sort"
	"strings"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// AvailabilityStatus is the domain's availability state, kept under the task
// API's existing name.
type AvailabilityStatus = domainagent.AvailabilityStatus

// AvailabilityReason is why the domain reports an availability state.
type AvailabilityReason = domainagent.AvailabilityReason

// Availability is the domain's availability assessment.
type Availability = domainagent.Availability

const (
	Available           = domainagent.Available
	Degraded            = domainagent.Degraded
	Unavailable         = domainagent.Unavailable
	AvailabilityUnknown = domainagent.AvailabilityUnknown

	ReasonCLIMissing         = domainagent.ReasonCLIMissing
	ReasonUnknownFormat      = domainagent.ReasonUnknownFormat
	ReasonNotProbed          = domainagent.ReasonNotProbed
	ReasonProbeFailed        = domainagent.ReasonProbeFailed
	ReasonAuthMissing        = domainagent.ReasonAuthMissing
	ReasonSessionInfoMissing = domainagent.ReasonSessionInfoMissing
)

// startProbe forwards the collection-time probe trigger to the observation
// adapter, which owns the probe cache. reprobe forwards an explicit
// age-skipping probe trigger.
func (s *Service) startProbe(name string) { s.observer.StartProbe(name) }
func (s *Service) reprobe(name string)    { s.observer.Reprobe(name) }

// Availability is what is known about using each agent on a host ("" is
// the panemux host): collect from its last full collection — unknown /
// probe_failed while that collection failed — launch and resume from the
// host's newest probe answer. The agents are in registry order, each with
// collect, launch and resume as it declares them.
func (s *Service) Availability(host string) []Availability {
	probe := s.observer.CLIProbe(host)
	s.mu.Lock()
	collect := s.collectAvailability[host]
	failure, failed := s.collectFailed[host]
	s.mu.Unlock()

	var list []Availability
	for _, registration := range s.registrations {
		id := domainagent.ID(registration.ID)
		if registration.Collection != nil {
			a, ok := collect[id]
			switch {
			case failed:
				a = Availability{Agent: id, Capability: domainagent.Collect, Status: AvailabilityUnknown,
					Reason: ReasonProbeFailed, Detail: boundedText(failure, maxAvailabilityDetail)}
			case !ok:
				a = notProbed(id, domainagent.Collect)
			}
			list = append(list, a)
		}
		for _, c := range []domainagent.Capability{domainagent.Launch, domainagent.Resume} {
			if registrationHas(registration, c) {
				list = append(list, cliAvailability(id, c, probe))
			}
		}
	}
	return list
}

// cliMissing reports whether the host's newest probe answer says the
// agent's CLI is not there: launch and resume are unavailable /
// cli_missing. A host not probed yet, or whose probe failed, is not known
// to miss it.
func (s *Service) cliMissing(host string, id domainagent.ID) bool {
	probe := s.observer.CLIProbe(host)
	if !probe.Current || probe.Error != "" {
		return false
	}
	found, asked := probe.Found[string(id)]
	return asked && !found
}

func notProbed(id domainagent.ID, c domainagent.Capability) Availability {
	return Availability{Agent: id, Capability: c, Status: AvailabilityUnknown, Reason: ReasonNotProbed}
}

func cliAvailability(id domainagent.ID, c domainagent.Capability, probe ports.CLIProbeResult) Availability {
	a := Availability{Agent: id, Capability: c}
	switch {
	case !probe.Current:
		return notProbed(id, c)
	case probe.Error != "":
		a.Status, a.Reason = AvailabilityUnknown, ReasonProbeFailed
		a.Detail = boundedText(probe.Error, maxAvailabilityDetail)
	case !probe.Found[string(id)]:
		a.Status, a.Reason = Unavailable, ReasonCLIMissing
		a.Detail = string(id) + " is not on PATH or in a login shell's PATH"
	default:
		a.Status = Available
	}
	return a
}

// recordCollectAvailability keeps a host's collect availability from its
// full collection and logs each agent's that changed: degraded, with what
// was found, or available again.
func (s *Service) recordCollectAvailability(host string, formats map[domainagent.ID]formatReport) {
	current := map[domainagent.ID]Availability{}
	for _, r := range collectAdapters(s.registrations) {
		current[r.id] = collectAvailabilityOf(r.id, formats[r.id])
	}
	s.recordCollectedAvailability(host, current)
}

func (s *Service) recordCollectedAvailability(host string, current map[domainagent.ID]Availability) {
	s.mu.Lock()
	if s.collectAvailability == nil {
		s.collectAvailability = map[string]map[domainagent.ID]Availability{}
	}
	previous, known := s.collectAvailability[host]
	s.collectAvailability[host] = current
	delete(s.collectFailed, host)
	s.mu.Unlock()

	where := hostName(host)
	for _, r := range collectAdapters(s.registrations) {
		now, before := current[r.id], previous[r.id]
		switch {
		case now.Status == Degraded && (before.Status != Degraded || before.Detail != now.Detail):
			s.opts.Logf("task collection on %s: %s: collect degraded (%s): %s", where, r.id, now.Reason, now.Detail)
		case now.Status != Degraded && known && before.Status == Degraded:
			s.opts.Logf("task collection on %s: %s: collect available again", where, r.id)
		}
	}
}

// recordCollectFailure marks a host's collect availability unknown until its
// next full collection succeeds: what the last good one found is not
// reported as still holding. What it found is kept, so the change logged
// after the next good one is measured from it.
func (s *Service) recordCollectFailure(host, err string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.collectFailed == nil {
		s.collectFailed = map[string]string{}
	}
	s.collectFailed[host] = err
}

func collectAvailabilityOf(id domainagent.ID, r formatReport) Availability {
	a := Availability{Agent: id, Capability: domainagent.Collect, Status: Available, ObservedVersion: r.newestVersion()}
	if len(r.counts) > 0 {
		a.Status, a.Reason, a.Detail = Degraded, ReasonUnknownFormat, r.detail()
	}
	return a
}

// Bounds on what an unknown format's Detail carries.
const (
	maxFormatExamples     = 3
	maxFormatExample      = 120
	maxObservedVersions   = 3
	maxObservedVersion    = 32
	maxAvailabilityDetail = 600
)

// formatReport is what one host's collection found of an agent's that this
// build does not know (issue #373): how many of each kind, the first few
// examples, and the versions the agent recorded.
type formatReport struct {
	counts   map[string]int
	examples []string
	versions []observedVersion
}

type observedVersion struct {
	version string
	at      int64
}

// add counts one thing of kind found in an unknown format; example shows it.
func (r *formatReport) add(kind, example string) {
	if r.counts == nil {
		r.counts = map[string]int{}
	}
	r.counts[kind]++
	if len(r.examples) < maxFormatExamples {
		r.examples = append(r.examples, boundedText(example, maxFormatExample))
	}
}

// observeVersion records that a session written at at (any unit, larger is
// newer) recorded version.
func (r *formatReport) observeVersion(version string, at int64) {
	if version == "" {
		return
	}
	r.versions = append(r.versions, observedVersion{version: boundedText(version, maxObservedVersion), at: at})
}

// distinctVersions are the versions seen, newest first, each once.
func (r *formatReport) distinctVersions() []string {
	sorted := append([]observedVersion(nil), r.versions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].at > sorted[j].at })
	var out []string
	seen := map[string]bool{}
	for _, v := range sorted {
		if !seen[v.version] {
			seen[v.version] = true
			out = append(out, v.version)
		}
	}
	return out
}

func (r *formatReport) newestVersion() string {
	if v := r.distinctVersions(); len(v) > 0 {
		return v[0]
	}
	return ""
}

// detail is "<kind> <n>, ...; e.g. <example> | ...; versions <v>, ...", or
// "" when nothing was found in an unknown format.
func (r *formatReport) detail() string {
	if len(r.counts) == 0 {
		return ""
	}
	kinds := make([]string, 0, len(r.counts))
	for kind := range r.counts {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	parts := make([]string, len(kinds))
	for i, kind := range kinds {
		parts[i] = fmt.Sprintf("%s %d", kind, r.counts[kind])
	}
	// add keeps an example of the first things it counts, so there is one.
	detail := strings.Join(parts, ", ") + "; e.g. " + strings.Join(r.examples, " | ")
	if versions := r.distinctVersions(); len(versions) > 0 {
		versions = versions[:min(len(versions), maxObservedVersions)]
		detail += "; versions " + strings.Join(versions, ", ")
	}
	return detail
}
