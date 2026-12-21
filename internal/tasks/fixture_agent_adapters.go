//go:build panemux_fixture_agent

package tasks

import (
	fixturedriver "panemux/internal/adapters/drivers/fixture"
	"panemux/internal/agent"
)

// The fixture agent's adapters exist only in a build with the
// panemux_fixture_agent tag, as its registration does (issue #377). They are
// the smallest adapters the task board takes, with no change to the common
// code.

func fixtureCollectAdapters() []registeredCollect {
	return []registeredCollect{{id: agent.FixtureAgent, adapter: fixturedriver.Driver{}}}
}

func fixtureLaunchAdapters() []registeredLaunch {
	return []registeredLaunch{{id: agent.FixtureAgent, adapter: launchPortAdapter{driver: fixturedriver.Driver{}}}}
}

func fixtureSummaryAdapters() []registeredSummary {
	return []registeredSummary{{
		id:     agent.FixtureAgent,
		source: summarySourcePortAdapter{driver: fixturedriver.Driver{}},
		runner: summaryRunnerPortAdapter{driver: fixturedriver.Driver{}},
	}}
}
