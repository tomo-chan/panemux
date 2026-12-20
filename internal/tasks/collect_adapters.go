package tasks

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	claudedriver "panemux/internal/adapters/drivers/claude"
	codexdriver "panemux/internal/adapters/drivers/codex"
	devindriver "panemux/internal/adapters/drivers/devin"
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// collectAdapters is every agent the task board collects, in the order its
// sections run and its stopped sessions are merged. Each is registered under
// the registry ID whose Collect capability it implements; nothing registers
// itself. TestCollectAdapters_MatchTheRegistry keeps this list and the
// registry's declarations in step.
func collectAdapters() []registeredCollect {
	return append([]registeredCollect{
		{id: agent.Claude, adapter: claudedriver.Driver{}},
		{id: agent.Codex, adapter: codexdriver.Driver{}},
		{id: agent.Devin, adapter: devindriver.Driver{}},
	}, fixtureCollectAdapters()...)
}

// registeredCollect is one entry of collectAdapters.
type registeredCollect struct {
	adapter ports.CollectionDriver
	id      agent.ID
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
	agent agent.ID
	name  string
	files bool
}

// collectPlans are the full and the attention collection, composed from
// the same adapters.
type collectPlans struct {
	// prefilter is every normalized process-hint alternation, kept for the
	// composition tests. The script matches the case-sensitive and
	// case-insensitive parts separately against executable path components.
	prefilter                string
	prefilterCaseSensitive   string
	prefilterCaseInsensitive string
	full                     collectRun
	live                     collectRun
}

var (
	validSectionName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	// validProcessHint keeps a hint literal inside the awk regular
	// expression it is joined into.
	validProcessHint = regexp.MustCompile(`^[a-z0-9-]+$`)
)

func mustComposeCollect(defs []agent.Definition, adapters []registeredCollect) collectPlans {
	plans, err := composeCollect(defs, adapters)
	//coverage:exempt runs only if collectAdapters disagrees with the registry, which a test forbids
	if err != nil {
		panic("tasks: " + err.Error())
	}
	return plans
}

type prefilterHintSets struct {
	all             []string
	caseSensitive   []string
	caseInsensitive []string
}

// composePrefilterHints joins adapter process hints and Board-rule patterns,
// normalized to literals the awk prefilter can carry. A trailing Board-rule
// wildcard is broad already, so its separating hyphen goes with it.
func composePrefilterHints(defs []agent.Definition, adapters []registeredCollect) prefilterHintSets {
	byID := make(map[agent.ID]agent.Definition, len(defs))
	for _, def := range defs {
		byID[def.ID] = def
	}
	caseSensitive := func(id agent.ID) bool {
		def, ok := byID[id]
		return ok && def.Detection.Task != nil && def.Detection.Task.CaseSensitiveNames
	}
	var hints prefilterHintSets
	addHint := func(id agent.ID, pattern string) {
		hint := strings.TrimSuffix(strings.TrimSuffix(pattern, "*"), "-")
		if hint == "" || slices.Contains(hints.all, hint) {
			return
		}
		hints.all = append(hints.all, hint)
		if caseSensitive(id) {
			hints.caseSensitive = append(hints.caseSensitive, hint)
		} else {
			hints.caseInsensitive = append(hints.caseInsensitive, hint)
		}
	}
	for _, r := range adapters {
		for _, hint := range r.adapter.ProcessHints() {
			addHint(r.id, hint)
		}
	}
	for _, def := range defs {
		if rule := def.Detection.Board; rule != nil {
			for _, pattern := range rule.Patterns {
				addHint(def.ID, pattern)
			}
		}
	}
	return hints
}

// composeCollect builds the two collection scripts: the preamble, each
// adapter's live sections, the common sections, and — in the full
// collection only — each adapter's stopped sections.
func composeCollect(defs []agent.Definition, adapters []registeredCollect) (collectPlans, error) {
	if err := validateCollectAdapters(defs, adapters); err != nil {
		return collectPlans{}, err
	}
	hints := composePrefilterHints(defs, adapters)
	plans := collectPlans{
		prefilter:                strings.Join(hints.all, "|"),
		prefilterCaseSensitive:   strings.Join(hints.caseSensitive, "|"),
		prefilterCaseInsensitive: strings.Join(hints.caseInsensitive, "|"),
	}

	type part struct {
		owner   agent.ID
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
	for _, s := range commonSections(plans.prefilterCaseSensitive, plans.prefilterCaseInsensitive) {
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

func qualifiedSection(owner agent.ID, name string) string {
	if owner == "" {
		return name
	}
	return string(owner) + "/" + name
}

// validateCollectAdapters checks adapters against the registry: each is
// registered once, under an agent that declares Collect, every agent that
// declares Collect has one, and their section names and process hints are
// well formed and unique.
func validateCollectAdapters(defs []agent.Definition, adapters []registeredCollect) error {
	declared := map[agent.ID]bool{}
	known := map[agent.ID]bool{}
	for _, d := range defs {
		known[d.ID] = true
		declared[d.ID] = d.Has(agent.Collect)
	}
	registered := map[agent.ID]bool{}
	sections := map[string]bool{}
	for _, r := range adapters {
		switch {
		case !known[r.id]:
			return fmt.Errorf("collect adapter %q is not registered in the agent registry", r.id)
		case !declared[r.id]:
			return fmt.Errorf("collect adapter %q does not declare collect in the agent registry", r.id)
		case registered[r.id]:
			return fmt.Errorf("collect adapter %q is registered twice", r.id)
		}
		registered[r.id] = true
		for _, s := range r.adapter.Sections() {
			if !validSectionName.MatchString(s.Name) {
				return fmt.Errorf("collect adapter %q: invalid section name %q", r.id, s.Name)
			}
			switch s.Stage {
			case ports.StageLive, ports.StageStopped:
			default:
				return fmt.Errorf("collect adapter %q: section %q has invalid collect stage %d", r.id, s.Name, s.Stage)
			}
			name := qualifiedSection(r.id, s.Name)
			if sections[name] {
				return fmt.Errorf("collect adapter %q: section %q is declared twice", r.id, name)
			}
			sections[name] = true
		}
		hints := r.adapter.ProcessHints()
		if len(hints) == 0 {
			return fmt.Errorf("collect adapter %q has no process hint", r.id)
		}
		for _, h := range hints {
			if !validProcessHint.MatchString(h) {
				return fmt.Errorf("collect adapter %q: invalid process hint %q", r.id, h)
			}
		}
	}
	for _, d := range defs {
		if declared[d.ID] && !registered[d.ID] {
			return fmt.Errorf("agent %q declares collect but has no collect adapter", d.ID)
		}
	}
	return nil
}
