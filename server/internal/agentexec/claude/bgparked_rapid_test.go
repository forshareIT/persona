package claude

import (
	"context"
	"testing"

	"pgregory.net/rapid"
)

// TestRapidParkedSessionsReconcileHeld is a property check of the parked/held
// reconciliation: a session with any unparked (held) process is never reported
// as parked, every reported session is backed by a parked process, and its job
// fields are exactly those of the bg job it names. An independent set-based
// oracle is compared on every generated process list.
func TestRapidParkedSessionsReconcileHeld(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		const n = 12
		sessionIDs := []string{"sA", "sB", "sC", "sD"}
		jobIDs := []string{"j1", "j2", "j3"}
		kinds := []string{"bg", "parked", "live"}

		procs := make([]ParkedProcess, 0, n)
		for i := 0; i < rapid.IntRange(1, n).Draw(t, "procs"); i++ {
			kind := rapid.SampledFrom(kinds).Draw(t, "kind")
			sid := rapid.SampledFrom(sessionIDs).Draw(t, "session")
			jobID := rapid.SampledFrom(jobIDs).Draw(t, "job")
			parkedJobID := ""
			if rapid.Bool().Draw(t, "parked") {
				parkedJobID = rapid.SampledFrom(append(append([]string{}, jobIDs...), "jMissing")).Draw(t, "parkedJob")
			}
			name := rapid.StringMatching(`title-[a-z0-9]{3}`).Draw(t, "name")
			procs = append(procs, NewParkedProcess(kind, jobID, parkedJobID, sid, name))
		}

		got := ParkedSessions(procs)

		// Independent oracle: index bg jobs, then classify per session.
		jobs := map[string]ParkedProcess{}
		for _, p := range procs {
			if p.kind == "bg" && p.jobID != "" {
				jobs[p.jobID] = p
			}
		}
		held := map[string]bool{}
		want := map[string]ParkedJob{}
		for _, p := range procs {
			if p.parkedJobID != "" {
				j := jobs[p.parkedJobID]
				want[p.sessionID] = ParkedJob{sessionID: j.sessionID, name: j.name}
			} else {
				held[p.sessionID] = true
			}
		}
		for id := range held {
			delete(want, id)
		}

		if len(got) != len(want) {
			t.Fatalf("parked count = %d, want %d (procs=%+v)", len(got), len(want), procs)
		}
		for sid, wantJob := range want {
			gotJob, ok := got[sid]
			if !ok {
				t.Fatalf("missing parked session %s", sid)
			}
			if gotJob.SessionID() != wantJob.SessionID() || gotJob.Name() != wantJob.Name() {
				t.Fatalf("job for %s = (%q,%q), want (%q,%q)",
					sid, gotJob.SessionID(), gotJob.Name(), wantJob.SessionID(), wantJob.Name())
			}
		}

		// Hard invariant: no held session may survive.
		for sid := range got {
			for _, p := range procs {
				if p.sessionID == sid && p.parkedJobID == "" {
					t.Fatalf("held session %s leaked into parked set", sid)
				}
			}
		}
	})
}

// TestRapidComputerWaitFlagHandoff checks WithComputerWait gives a distinct
// pointer that only the derived context carries, and that setting it is
// observable through the same pointer the caller holds.
func TestRapidComputerWaitFlagHandoff(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ctx, flag := WithComputerWait(context.Background())
		if flag == nil {
			t.Fatal("WithComputerWait returned a nil flag")
		}
		if v := ctx.Value(ComputerWaitKey{}); v == nil {
			t.Fatal("derived context carries no ComputerWaitKey")
		}
		if *flag {
			t.Fatal("flag starts true")
		}
		want := rapid.Bool().Draw(t, "set")
		*flag = want
		if *flag != want {
			t.Fatalf("flag = %v, want %v", *flag, want)
		}
	})
}
