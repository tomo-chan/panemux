package tasks

import (
	"panemux/internal/agent"
	"panemux/internal/session"
)

func workdirSession(task Task) session.WorkdirSession {
	return session.WorkdirSession{
		Key: agent.SessionKey{Host: task.Host, Agent: agent.ID(task.Agent), SessionID: task.SessionID},
		PID: task.PID, CWD: task.CWD,
	}
}
