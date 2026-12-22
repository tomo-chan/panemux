package app

import domainagent "panemux/internal/domain/agent"

var _ domainagent.Observation = LocalObservation{}
