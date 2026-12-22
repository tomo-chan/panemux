package app

import "panemux/internal/ports"

func workdirSession(task Task) ports.WorkdirSession {
	return ports.WorkdirSession{
		Host: task.Host, Agent: task.Agent, SessionID: task.SessionID,
		PID: task.PID, CWD: task.CWD,
	}
}
