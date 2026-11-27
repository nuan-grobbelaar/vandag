import { useNavigate } from 'react-router-dom';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { claim } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { usePendingWrites } from '../data/WriteQueueContext';
import { formatTaskDueDateTime } from '../data/dayBucketing';

// Unassigned pool — anyone can add, anyone can claim (§2.3, §2.4).
export function InboxView() {
  const navigate = useNavigate();
  const { me, householdTimezone } = useAuth();
  const { tasks, loading, offline } = useTasks();
  const { attempt } = useToast();
  const pendingWrites = usePendingWrites();

  if ((loading && !offline) || !householdTimezone) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  // No offline-first cache by design (§5.3) — distinguish "nothing to
  // fetch" (never loaded) from a genuinely empty inbox.
  if (offline && tasks.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Offline — no data to show yet.</div>;
  }

  const inbox = tasks.filter((t) => t.assignee.length === 0 && t.status === 'open');

  if (inbox.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Inbox is empty.</div>;
  }

  return (
    <div className="mx-[18px] my-4 border-2 border-ink">
      {inbox.map((task) => {
        const due = formatTaskDueDateTime(task, householdTimezone);
        const pending = pendingWrites.has(task.id);
        return (
          <div
            key={task.id}
            role="button"
            tabIndex={0}
            onClick={() => navigate(`/task/${task.id}`)}
            className="flex items-center justify-between border-b-2 border-ink px-[14px] py-[14px] last:border-b-0"
          >
            <div className="flex flex-col gap-0.5">
              <span className="text-[15px] font-bold text-ink">{task.title}</span>
              {due && <span className="font-mono text-xs text-ink/50">{due}</span>}
            </div>
            {pending ? (
              <span className="text-xs font-extrabold text-ink/40">SYNC</span>
            ) : (
              <button
                type="button"
                disabled={!me}
                onClick={(e) => {
                  e.stopPropagation();
                  if (me) attempt(() => claim(task.id, me.id, task.title), 'Could not claim task');
                }}
                className="border-2 border-ink bg-paper px-2 py-1 text-[11px] font-extrabold uppercase text-ink disabled:opacity-40"
              >
                Claim
              </button>
            )}
          </div>
        );
      })}
    </div>
  );
}
