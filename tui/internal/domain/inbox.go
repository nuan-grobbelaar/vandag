package domain

// InboxTasks is the Inbox list: open tasks nobody is assigned to, in the
// order given (InboxView.tsx: `assignee.length === 0 && status === 'open'`,
// no sort of its own). It is also what the INBOX·N tab counts
// (AvatarSwitcher.tsx).
func InboxTasks(tasks []Task) []Task {
	var out []Task
	for _, t := range tasks {
		if len(t.Assignee) == 0 && t.Status == StatusOpen {
			out = append(out, t)
		}
	}
	return out
}
