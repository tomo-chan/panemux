package claude

import (
	"testing"

	"panemux/internal/ports"
)

func TestDriverImplementsTheClaudeCapabilityPorts(t *testing.T) {
	var driver any = Driver{}
	if _, ok := driver.(ports.AgentDriver); !ok {
		t.Error("Driver does not implement the complete agent driver port")
	}
	if _, ok := driver.(ports.CollectionDriver); !ok {
		t.Error("Driver does not implement the collection port")
	}
	if _, ok := driver.(ports.LaunchDriver); !ok {
		t.Error("Driver does not implement the launch port")
	}
	if _, ok := driver.(ports.ResumeDriver); !ok {
		t.Error("Driver does not implement the resume port")
	}
	if _, ok := driver.(ports.SummarySource); !ok {
		t.Error("Driver does not implement the summary source port")
	}
	if _, ok := driver.(ports.SummaryRunner); !ok {
		t.Error("Driver does not implement the summary runner port")
	}
}

func TestRegistrationIncludesTheWorkdirResolver(t *testing.T) {
	registration := Registration()
	if !registration.Workdir {
		t.Error("Registration does not declare the workdir capability")
	}
	if registration.WorkdirResolver == nil {
		t.Error("Registration does not carry the workdir resolver")
	}
}
