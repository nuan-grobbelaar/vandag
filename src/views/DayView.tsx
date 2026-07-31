import { useParams } from 'react-router-dom';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { bucketTasksForDay } from '../data/dayBucketing';
import { toggleDone } from '../data/mutations';
import { TaskRow, AnytimeRow } from './TaskRow';

// Per-person day: timed slots + "anytime today" bucket (§2.5).
export function DayView() {
  const { memberId } = useParams<{ memberId: string }>();
  const { householdTimezone } = useAuth();
  const { tasks, loading } = useTasks();

  if (loading || !householdTimezone || !memberId) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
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
            onToggleDone={() => toggleDone(task.id, task.status !== 'done')}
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
                onToggleDone={() => toggleDone(task.id, task.status !== 'done')}
              />
            ))}
          </div>
        </>
      )}
    </div>
  );
}
