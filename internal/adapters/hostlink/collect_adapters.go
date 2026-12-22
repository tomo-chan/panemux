package hostlink

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"panemux/internal/ports"
)

// collectAdapters is every collection port in registration order. A
// board-only registration has no collection sections but still contributes
// its board process patterns to the prefilter.
func collectAdapters(registrations []ports.AgentRegistration) []registeredCollect {
	var out []registeredCollect
	for _, registration := range registrations {
		if registration.Collection != nil {
			out = append(out, registeredCollect{id: registration.ID, adapter: registration.Collection})
		}
	}
	return out
}

// registeredCollect is one entry of collectAdapters.
type registeredCollect struct {
	adapter ports.CollectionDriver
	id      string
}

// collectRun is one composed script and what its output must carry.
type collectRun struct {
	// byName is every section of the composition, asked for or not.
	byName map[string]plannedSection
	script string
	// sections are the qualified names, in the order the script prints
	// them; each must appear in the output.
	sections []string
	adapters []registeredCollect
}

// plannedSection is a section of a run: its owner ("" for a common
// section) and its name within the owner's namespace.
type plannedSection struct {
	agent string
	name  string
	files bool
}

// collectPlans are the full and the attention collection, composed from
// the same adapters.
type collectPlans struct {
	// prefilter is every normalized process hint, kept for the composition
	// tests. The script matches the case-sensitive and case-insensitive parts
	// separately against executable path components or rendered command paths.
	prefilter                         string
	prefilterCaseSensitive            string
	prefilterCaseInsensitive          string
	prefilterSubstringCaseSensitive   string
	prefilterSubstringCaseInsensitive string
	full                              collectRun
	live                              collectRun
}

var (
	validSectionName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	// validProcessHint is a path-component hint. validProcessPathHint is a
	// slash-led command path fragment. Their character sets keep the awk
	// regular expressions they join free of shell quoting and regex controls;
	// a dot is escaped by awkRegexLiteral.
	validProcessHint     = regexp.MustCompile(`^[a-z0-9-]+$`)
	validProcessPathHint = regexp.MustCompile(`^/[A-Za-z0-9@/._-]+$`)
)

func mustComposeCollect(registrations []ports.AgentRegistration) collectPlans {
	plans, err := composeCollect(registrations)
	//coverage:exempt runs only if collectAdapters disagrees with the registry, which a test forbids
	if err != nil {
		panic("hostlink: " + err.Error())
	}
	return plans
}

type prefilterHintSets struct {
	all                       []string
	caseSensitive             []string
	caseInsensitive           []string
	substringsCaseSensitive   []string
	substringsCaseInsensitive []string
}

// awkRegexLiteral quotes s for an awk regular expression passed through a
// -v assignment. The assignment itself consumes one layer of backslashes.
func awkRegexLiteral(s string) string {
	return strings.ReplaceAll(regexp.QuoteMeta(s), `\`, `\\`)
}

// composePrefilterHints joins adapter process hints and Board-rule patterns,
// normalized to literals the awk prefilter can carry. A trailing Board-rule
// wildcard is broad already, so its separating hyphen goes with it.
func composePrefilterHints(registrations []ports.AgentRegistration, adapters []registeredCollect) prefilterHintSets {
	byID := make(map[string]ports.AgentRegistration, len(registrations))
	for _, registration := range registrations {
		byID[registration.ID] = registration
	}
	caseSensitive := func(id string) bool {
		registration, ok := byID[id]
		return ok && registration.Task != nil && registration.Task.CaseSensitiveNames
	}
	var hints prefilterHintSets
	add := func(id string, hint string) {
		if hint == "" || slices.Contains(hints.all, hint) {
			return
		}
		hints.all = append(hints.all, hint)
		quoted := awkRegexLiteral(hint)
		if strings.HasPrefix(hint, "/") {
			if caseSensitive(id) {
				hints.substringsCaseSensitive = append(hints.substringsCaseSensitive, quoted)
			} else {
				hints.substringsCaseInsensitive = append(hints.substringsCaseInsensitive,
					awkRegexLiteral(strings.ToLower(hint)))
			}
			return
		}
		if caseSensitive(id) {
			hints.caseSensitive = append(hints.caseSensitive, quoted)
		} else {
			hints.caseInsensitive = append(hints.caseInsensitive, quoted)
		}
	}
	addComponent := func(id string, pattern string) {
		add(id, strings.TrimSuffix(strings.TrimSuffix(pattern, "*"), "-"))
	}
	for _, r := range adapters {
		for _, hint := range r.adapter.ProcessHints() {
			add(r.id, hint)
		}
	}
	for _, registration := range registrations {
		if rule := registration.Board; rule != nil {
			for _, pattern := range rule.Patterns {
				addComponent(registration.ID, pattern)
			}
		}
	}
	return hints
}

// composeCollect builds the two collection scripts: the preamble, each
// adapter's live sections, the common sections, and — in the full
// collection only — each adapter's stopped sections.
func composeCollect(registrations []ports.AgentRegistration) (collectPlans, error) {
	if err := validateCollectRegistrations(registrations); err != nil {
		return collectPlans{}, err
	}
	adapters := collectAdapters(registrations)
	hints := composePrefilterHints(registrations, adapters)
	plans := collectPlans{
		prefilter:                         strings.Join(hints.all, "|"),
		prefilterCaseSensitive:            strings.Join(hints.caseSensitive, "|"),
		prefilterCaseInsensitive:          strings.Join(hints.caseInsensitive, "|"),
		prefilterSubstringCaseSensitive:   strings.Join(hints.substringsCaseSensitive, "|"),
		prefilterSubstringCaseInsensitive: strings.Join(hints.substringsCaseInsensitive, "|"),
	}

	type part struct {
		owner   string
		section ports.CollectSection
	}
	var live, stopped []part
	for _, r := range adapters {
		for _, s := range r.adapter.Sections() {
			if s.Stage == ports.StageStopped {
				stopped = append(stopped, part{section: s, owner: r.id})
			} else {
				live = append(live, part{section: s, owner: r.id})
			}
		}
	}
	for _, s := range commonSections(
		plans.prefilterCaseSensitive, plans.prefilterCaseInsensitive,
		plans.prefilterSubstringCaseSensitive, plans.prefilterSubstringCaseInsensitive,
	) {
		live = append(live, part{section: s})
	}

	// Every run knows every section: an output that carries a section its
	// run does not ask for is read, and its rows go unused.
	known := map[string]plannedSection{}
	for _, p := range append(live[:len(live):len(live)], stopped...) {
		known[qualifiedSection(p.owner, p.section.Name)] = plannedSection{
			agent: p.owner, name: p.section.Name, files: p.section.Files,
		}
	}
	build := func(parts []part) collectRun {
		run := collectRun{byName: known, adapters: adapters}
		var script strings.Builder
		script.WriteString(collectPreamble)
		for _, p := range parts {
			name := qualifiedSection(p.owner, p.section.Name)
			run.sections = append(run.sections, name)
			writeCollectSection(&script, name, p.section.Script)
		}
		script.WriteString(collectEnd)
		run.script = script.String()
		return run
	}
	plans.live = build(live)
	plans.full = build(append(live[:len(live):len(live)], stopped...))
	return plans, nil
}

// writeCollectSection writes one section's header and fragment. Composition
// terminates the fragment, so a valid shell command without a final newline
// cannot consume the next header.
func writeCollectSection(script *strings.Builder, name, fragment string) {
	script.WriteString("echo '::section " + name + "'\n")
	script.WriteString(fragment)
	if !strings.HasSuffix(fragment, "\n") {
		script.WriteByte('\n')
	}
}

func qualifiedSection(owner, name string) string {
	if owner == "" {
		return name
	}
	return owner + "/" + name
}

// validateCollectRegistrations checks the plain registration projection the
// adapter was composed with. A nil Collection is a board-only registration,
// not a missing adapter: the registry derives the collect declaration from
// the port's presence. Operational registrations still need well-formed IDs,
// unique sections and process hints the fixed awk prefilter can carry.
func validateCollectRegistrations(registrations []ports.AgentRegistration) error {
	registered := map[string]bool{}
	sections := map[string]bool{}
	for _, registration := range registrations {
		id := registration.ID
		if !ports.ValidAgentID(id) {
			return fmt.Errorf("agent registration %q has an invalid ID", id)
		}
		if registered[id] {
			return fmt.Errorf("agent registration %q is registered twice", id)
		}
		registered[id] = true
		if registration.Collection == nil {
			continue
		}
		for _, section := range registration.Collection.Sections() {
			if !validSectionName.MatchString(section.Name) {
				return fmt.Errorf("collect adapter %q: invalid section name %q", id, section.Name)
			}
			switch section.Stage {
			case ports.StageLive, ports.StageStopped:
			default:
				return fmt.Errorf("collect adapter %q: section %q has invalid collect stage %d", id, section.Name, section.Stage)
			}
			name := qualifiedSection(id, section.Name)
			if sections[name] {
				return fmt.Errorf("collect adapter %q: section %q is declared twice", id, name)
			}
			sections[name] = true
		}
		hints := registration.Collection.ProcessHints()
		if len(hints) == 0 {
			return fmt.Errorf("collect adapter %q has no process hint", id)
		}
		for _, hint := range hints {
			if !validProcessHint.MatchString(hint) && !validProcessPathHint.MatchString(hint) {
				return fmt.Errorf("collect adapter %q: invalid process hint %q", id, hint)
			}
		}
	}
	return nil
}
