package proc

// Agent is one entry of `claude agents --json`.
type Agent = agent

type agent struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Status    string `json:"status"`
	StartedAt int64  `json:"startedAt"`
	ID        string `json:"id"`
	PID       int    `json:"pid"` // 0 once the process is gone
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
}
