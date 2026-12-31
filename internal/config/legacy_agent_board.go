package config

import (
	"errors"
	"fmt"
	"log"

	"gopkg.in/yaml.v3"
)

const legacyAgentBoardWarning = "Warning: agent_board is ignored; move its settings to relay for them to take effect"

// warnIgnoredLegacyAgentBoard reports the retired top-level block without
// reading any of its settings. YAML decoding resolves aliases well enough to
// notice the key itself; the values are never inspected.
func warnIgnoredLegacyAgentBoard(data []byte) {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return // the real parse error is reported by Load's own decode
	}
	if _, configured := raw["agent_board"]; configured {
		log.Print(legacyAgentBoardWarning)
	}
}

// Decode the raw document before obsolete struct fields can be silently discarded.
// YAML decoding resolves anchors and merge keys, including settings inherited by panes.
func rejectRemovedLegacyPaneSettings(data []byte) error {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parsing config: %w", err)
	}
	delete(raw, "agent_board")
	return rejectPaneLegacySettings(raw)
}

func rejectPaneLegacySettings(value any) error {
	switch node := value.(type) {
	case map[string]any:
		_, pane := node["id"]
		if _, removed := node["agent_board"]; pane && removed {
			return errors.New("pane agent_board was removed; relay has no pane-level settings")
		}
		for _, child := range node {
			if err := rejectPaneLegacySettings(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range node {
			if err := rejectPaneLegacySettings(child); err != nil {
				return err
			}
		}
	}
	return nil
}
