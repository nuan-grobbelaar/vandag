import { useNavigate } from 'react-router-dom';
import { useAuth } from '../auth/AuthContext';
import { useMembers } from '../data/useMembers';
import { useUpdates } from '../data/UpdatesContext';
import { formatTaskDueDateTime } from '../data/dayBucketing';

// Feed of tasks someone else added — assigned to you or dropped in the
// inbox — since you last opened this screen. Reached via the header's
// shaking "Update" link (App.tsx), which only shows when there's something
// unseen. Renders `newTasks` live rather than a snapshot: `markSeen()` only
// fires when the header's "← Back" button is used to leave THIS screen
// (App.tsx), not just from mounting here — so opening a task from this list
// and coming back (a remount) still shows the same items, not an emptied
// list.
export function UpdatesView() {
  const navigate = useNavigate();
  const { householdTimezone } = useAuth();
  const { members } = useMembers();
  const { newTasks } = useUpdates();

  if (!householdTimezone) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  if (newTasks.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">No updates.</div>;
  }

  const sorted = [...newTasks].sort((a, b) => new Date(b.created).getTime() - new Date(a.created).getTime());

  return (
    <div className="mx-[18px] my-4 border-2 border-ink">
      {sorted.map((task) => {
        const due = formatTaskDueDateTime(task, householdTimezone);
        const creatorName = members.find((m) => m.id === task.created_by)?.name ?? 'Someone';
        return (
          <div
            key={task.id}
            role="button"
            tabIndex={0}
            onClick={() => navigate(`/task/${task.id}`)}
            className="flex flex-col gap-0.5 border-b-2 border-ink px-[14px] py-[14px] last:border-b-0"
          >
            <span className="text-[15px] font-bold text-ink">{task.title}</span>
            <span className="font-mono text-xs text-ink/50">
              {due && `${due} · `}by {creatorName}
            </span>
          </div>
        );
      })}
    </div>
  );
}
