import { useNavigate, useParams } from 'react-router-dom';
import { formatInTimeZone } from 'date-fns-tz';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { toggleDone } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { usePendingWrites } from '../data/WriteQueueContext';
import { formatTaskTime } from '../data/dayBucketing';
import type { Task } from '../types';

const DAY_MS = 24 * 60 * 60 * 1000;

// Everything assigned to one member — past and future, not just today.
// Reached via the "All tasks" link in the day header.
export function AllTasksView() {
  const navigate = useNavigate();
  const { memberId } = useParams<{ memberId: string }>();
  const { householdTimezone } = useAuth();
  const { tasks, loading, offline } = useTasks();
  const { attempt } = useToast();
  const pendingWrites = usePendingWrites();

  if ((loading && !offline) || !householdTimezone || !memberId) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  // Last-synced data (M5 read cache) still shows here even when offline —
  // this only fires on a genuinely cold, never-cached start.
  if (offline && tasks.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Offline — no data to show yet.</div>;
  }

  const mine = tasks.filter((t) => t.assignee === memberId);
  const noDate = mine.filter((t) => !t.due);
  const dated = mine
    .filter((t): t is Task & { due: string } => !!t.due)
    .sort((a, b) => new Date(a.due).getTime() - new Date(b.due).getTime());

  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');
  const yesterdayKey = formatInTimeZone(new Date(Date.now() - DAY_MS), householdTimezone, 'yyyy-MM-dd');
  const tomorrowKey = formatInTimeZone(new Date(Date.now() + DAY_MS), householdTimezone, 'yyyy-MM-dd');

  // Grouped by household-local calendar day, oldest -> newest — reasonable
  // default since no ordering was specified; flip the sort above if newest
  // first reads better in practice.
  const dateGroups: { key: string; label: string; tasks: Task[] }[] = [];
  for (const task of dated) {
    const key = formatInTimeZone(new Date(task.due), householdTimezone, 'yyyy-MM-dd');
    let group = dateGroups[dateGroups.length - 1];
    if (!group || group.key !== key) {
      const label =
        key === todayKey
          ? 'Today'
          : key === yesterdayKey
            ? 'Yesterday'
            : key === tomorrowKey
              ? 'Tomorrow'
              : formatInTimeZone(new Date(task.due), householdTimezone, 'EEE d MMM');
      group = { key, label, tasks: [] };
      dateGroups.push(group);
    }
    group.tasks.push(task);
  }

  const groups: { key: string; label: string; tasks: Task[] }[] =
    noDate.length > 0 ? [{ key: 'no-date', label: 'No date', tasks: noDate }, ...dateGroups] : dateGroups;

  if (groups.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">No tasks yet.</div>;
  }

  return (
    <div>
      {groups.map((group) => (
        <div key={group.key}>
          <div className="px-[18px] py-3 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            {group.label}
          </div>
          <div className="mx-[18px] mb-4 border-2 border-ink">
            {group.tasks.map((task) => {
              const time = task.due && !task.all_day ? formatTaskTime(task.due, householdTimezone) : '';
              const done = task.status === 'done';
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
                    <span className={`text-[15px] font-bold ${done ? 'text-ink/30 line-through' : 'text-ink'}`}>
                      {task.title}
                    </span>
                    {(time || pending) && (
                      <span className="flex items-center gap-2">
                        {time && <span className="font-mono text-xs text-ink/50">{time}</span>}
                        {pending && <span className="text-xs font-extrabold text-ink/40">SYNC</span>}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      attempt(() => toggleDone(task.id, !done), 'Could not update task');
                    }}
                    aria-label={done ? 'Mark not done' : 'Mark done'}
                    className="flex w-[28px] shrink-0 items-center justify-center"
                  >
                    {done ? (
                      <span className="flex h-5 w-5 items-center justify-center bg-ink text-xs font-bold text-white">
                        X
                      </span>
                    ) : (
                      <span className="h-6 w-6 border-2 border-ink" />
                    )}
                  </button>
                </div>
              );
            })}
          </div>
        </div>
      ))}
    </div>
  );
}
