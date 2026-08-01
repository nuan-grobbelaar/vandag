import { useParams } from 'react-router-dom';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { bucketTasksForDay } from '../data/dayBucketing';
import { toggleDone } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { TaskRow, AnytimeRow } from './TaskRow';

// Per-person day: timed slots + "anytime today" bucket (§2.5).
export function DayView() {
  const { memberId } = useParams<{ memberId: string }>();
  const { householdTimezone } = useAuth();
  const { tasks, loading, offline } = useTasks();
  const { attempt } = useToast();

  if ((loading && !offline) || !householdTimezone || !memberId) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  // No offline-first cache by design (§5.3) — a failed cold-start fetch
  // clears `loading` (so the app doesn't hang) but leaves nothing to show.
  if (offline && tasks.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Offline — no data to show yet.</div>;
  }

  const { timed, anytime } = bucketTasksForDay(tasks, memberId, householdTimezone);

  const now = Date.now();
  const nextUpId = timed.find((t) => t.status === 'open' && new Date(t.due!).getTime() >= now)?.id;

  return (
    <div>
      <div>
        {timed.map((task) => (
          <TaskRow
            key={task.id}
            task={task}
            householdTimezone={householdTimezone}
            overdue={task.status === 'open' && new Date(task.due!).getTime() < now}
            current={task.id === nextUpId}
            onToggleDone={() =>
              attempt(() => toggleDone(task.id, task.status !== 'done'), 'Could not update task')
            }
          />
        ))}
      </div>

      {anytime.length > 0 && (
        <>
          <div className="px-[18px] py-3 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Anytime
          </div>
          <div className="mx-[18px] mb-4 border-2 border-ink">
            {anytime.map((task) => (
              <AnytimeRow
                key={task.id}
                task={task}
                householdTimezone={householdTimezone}
                onToggleDone={() =>
                  attempt(() => toggleDone(task.id, task.status !== 'done'), 'Could not update task')
                }
              />
            ))}
          </div>
        </>
      )}
    </div>
  );
}
