package schedule

import "context"

// OriginSessions groups each run's originating conversation by its task ref id. FreshEachRun
// starts a new conversation per run while the run record keeps the source conversation, so a
// follow-up is matched to its source leader through this map rather than the task's current
// SessionID alone (#33595).
func OriginSessions(runs []ScheduleRun) map[string][]string {
	out := map[string][]string{}
	for _, r := range runs {
		if r.OriginSessionID != "" {
			out[r.RefID] = append(out[r.RefID], r.OriginSessionID)
		}
	}
	return out
}

// OwnConversations are the conversations the tasks ran in as their own, each with its task's id: a task's current
// run, and the runs in the history, except a conversation some task sends into (the user's, not the task's). None
// while the schedule cannot be read.
func (c *Component) OwnConversations(ctx context.Context) map[string]string {
	sc, err := c.LockedSchedule(ctx)
	if err != nil {
		return map[string]string{}
	}
	defer sc.Mu.Unlock()
	return ownConversations(sc.Tasks, sc.Runs)
}

func ownConversations(tasks []Task, runs []ScheduleRun) map[string]string {
	own, into := map[string]string{}, map[string]bool{}
	for _, t := range tasks {
		if t.SessionID != "" {
			into[t.SessionID] = true
		}
	}
	for _, t := range tasks {
		if t.RunSessionID != "" {
			own[t.RunSessionID] = t.ID
		}
	}
	for _, r := range runs {
		if r.SessionID != "" && !into[r.SessionID] && own[r.SessionID] == "" {
			own[r.SessionID] = r.RefID
		}
	}
	return own
}
