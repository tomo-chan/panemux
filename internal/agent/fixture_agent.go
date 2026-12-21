//go:build panemux_fixture_agent

package agent

// FixtureAgent is an agent that exists only in a build with the
// panemux_fixture_agent tag: the third agent the tests and the E2E run add
// through registration alone, to show that the common code, the API and the
// dashboard need no change for a new agent (issue #377). Its CLI is a fake
// the E2E run puts on PATH, named like its ID, as every launchable agent's
// CLI is.
const FixtureAgent ID = "panemux-fixture-agent"
