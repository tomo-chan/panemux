package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGlobalRelayConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "server:\n  port: 8080\nrelay:\n  enabled: true\n  team: custom-team\n  agmsg_auto_update: true\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	cfg, err := Load(path)
	require.NoError(t, err)
	require.True(t, cfg.Relay.Enabled)
	require.Equal(t, "custom-team", cfg.Relay.Team)
	require.True(t, cfg.Relay.AgmsgAutoUpdate)

	cfg = Default()
	require.False(t, cfg.Relay.Enabled)
	require.Equal(t, "panemux", cfg.Relay.Team)
	require.False(t, cfg.Relay.AgmsgAutoUpdate)
}

func TestLegacyAgentBoardIsIgnoredAndWarnsOnce(t *testing.T) {
	for _, content := range []string{
		"server:\n  port: 8080\nagent_board:\n  enabled: true\n  team: legacy-team\n  agmsg_auto_update: true\n",
		"server:\n  port: 8080\nagent_board:\n  enabled: true\n  mode: invalid\n" +
			"  agmsg_path: /legacy/agmsg\n  nested:\n    id: ignored\n    agent_board: {enabled: true}\n",
		"server:\n  port: 8080\nagent_board:\nrelay:\n  enabled: true\n",
	} {
		t.Run(content, func(t *testing.T) {
			var output bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&output)
			t.Cleanup(func() { log.SetOutput(previous) })
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(content), 0600))

			cfg, err := Load(path)
			require.NoError(t, err)

			warning := output.String()
			require.Equal(t, 1, strings.Count(warning, "agent_board"))
			require.Contains(t, warning, "ignored")
			require.Contains(t, warning, "relay")
			if strings.Contains(content, "relay:\n  enabled: true") {
				require.True(t, cfg.Relay.Enabled)
				return
			}
			require.False(t, cfg.Relay.Enabled, "legacy agent_board.enabled must not enable the relay")
			require.Equal(t, "panemux", cfg.Relay.Team)
			require.False(t, cfg.Relay.AgmsgAutoUpdate)
		})
	}
}

func TestRemovedLegacyPaneSettingsFailWithMigrationHelp(t *testing.T) {
	for _, input := range []string{
		"panes:\n  - id: shell\n    type: local\n    agent_board:\n      enabled: true\n",
		`workspaces:
  items:
    - id: work
      layout:
        direction: horizontal
        children:
          - pane:
              id: shell
              type: local
              agent_board:
                mode: turn
`,
	} {
		t.Run(input, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(input), 0600))
			_, err := Load(path)
			require.ErrorContains(t, err, "removed")
			require.ErrorContains(t, err, "agent_board")
		})
	}
}

func TestRelaySettingsPersistOnUnrelatedLayoutSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "server:\n  port: 8080\nrelay:\n  enabled: true\n  team: custom-team\n  agmsg_auto_update: true\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	cfg, err := Load(path)
	require.NoError(t, err)
	require.NoError(t, cfg.SaveLayout(cfg.Layout))
	again, err := Load(path)
	require.NoError(t, err)
	require.Equal(t, cfg.Relay, again.Relay)
}

func TestLegacyAgentBoardIsNotPersistedOnSave(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "server:\n  port: 8080\nagent_board:\n  enabled: true\n  mode: both\n  agmsg_auto_update: true\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	cfg, err := Load(path)
	require.NoError(t, err)
	require.NoError(t, cfg.SaveLayout(cfg.Layout))
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(saved), "agent_board:")
	require.Contains(t, string(saved), "relay:")
}

func TestLegacyRelayMigrationDoesNotConfuseSSHHostNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "server:\n  port: 8080\nssh_connections:\n  agent_board:\n    host: example.invalid\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	_, err := Load(path)
	require.NoError(t, err)
}

func TestRemovedLegacyPaneSettingsInYAMLAliasesAndMerges(t *testing.T) {
	for _, content := range []string{
		`defaults: &old
  id: shell
  agent_board:
    enabled: false
layout:
  children:
    - pane:
        <<: *old
`,
	} {
		require.ErrorContains(t, rejectRemovedLegacyPaneSettings([]byte(content)), "removed")
	}
}

func TestLegacyTopLevelAgentBoardInYAMLAliasesIsIgnored(t *testing.T) {
	for _, content := range []string{
		"server:\n  port: 8080\ndefaults: &old\n  enabled: true\nagent_board: *old\n",
		"server:\n  port: 8080\ndefaults: &old\n  agent_board:\n    enabled: true\n<<: *old\n",
	} {
		t.Run(content, func(t *testing.T) {
			var output bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&output)
			t.Cleanup(func() { log.SetOutput(previous) })
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(content), 0600))
			cfg, err := Load(path)
			require.NoError(t, err)
			require.False(t, cfg.Relay.Enabled)
			require.Equal(t, 1, strings.Count(output.String(), "agent_board"))
		})
	}
}
