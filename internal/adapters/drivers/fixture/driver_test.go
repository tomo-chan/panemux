//go:build panemux_fixture_agent

package fixture

import (
	"testing"

	"panemux/internal/ports"
)

func TestFixtureAgent_DriverImplementsTheCapabilityPorts(t *testing.T) {
	var driver any = Driver{}
	if _, ok := driver.(ports.CollectionDriver); !ok {
		t.Error("Driver does not implement the collection port")
	}
	if _, ok := driver.(ports.LaunchDriver); !ok {
		t.Error("Driver does not implement the launch port")
	}
	if _, ok := driver.(ports.SummarySource); !ok {
		t.Error("Driver does not implement the summary source port")
	}
	if _, ok := driver.(ports.SummaryRunner); !ok {
		t.Error("Driver does not implement the summary runner port")
	}
	if _, ok := driver.(ports.ResumeDriver); ok {
		t.Error("the fixture agent must not implement the resume port")
	}
}
