package claude

// ParkedProcess is the subset of a live claude process that the parked-session
// selection reads. It is a port record built by the node from its process
// registry; fields stay unexported so the execution package does not grow an
// exported-field record.
type ParkedProcess struct {
	kind        string
	jobID       string
	parkedJobID string
	sessionID   string
	name        string
}

// NewParkedProcess builds a ParkedProcess from the process fields the selection
// needs.
func NewParkedProcess(kind, jobID, parkedJobID, sessionID, name string) ParkedProcess {
	return ParkedProcess{
		kind:        kind,
		jobID:       jobID,
		parkedJobID: parkedJobID,
		sessionID:   sessionID,
		name:        name,
	}
}

// ParkedJob is the live background session a parked session went to: its id and
// name ("" when it is not running).
type ParkedJob struct {
	sessionID string
	name      string
}

// SessionID is the background job's session id.
func (j ParkedJob) SessionID() string { return j.sessionID }

// Name is the background job's display name (the pane title).
func (j ParkedJob) Name() string { return j.name }

// ParkedSessions returns the sessions only parked claudes have open, each with
// the background job it went to. A background job (kind "bg") is indexed by its
// job id; a parked process names the job it moved to. A session that still has
// an unparked (held) process is dropped from the parked set, since that process
// owns the session.
func ParkedSessions(procs []ParkedProcess) map[string]ParkedJob {
	parked, held := map[string]ParkedJob{}, map[string]bool{}
	jobs := map[string]ParkedProcess{}
	for _, c := range procs {
		if c.kind == "bg" && c.jobID != "" {
			jobs[c.jobID] = c
		}
	}
	for _, c := range procs {
		if c.parkedJobID != "" {
			j := jobs[c.parkedJobID]
			parked[c.sessionID] = ParkedJob{sessionID: j.sessionID, name: j.name}
		} else {
			held[c.sessionID] = true
		}
	}
	for id := range held {
		delete(parked, id)
	}
	return parked
}
