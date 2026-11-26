import { useEffect, useRef } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { formatInTimeZone } from 'date-fns-tz';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { useMembers } from '../data/useMembers';
import { toggleTaskDoneFor } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { usePendingWrites } from '../data/WriteQueueContext';
import {
  formatTaskTime,
  effectiveDue,
  isRelevantToMember,
  isTaskDoneFor,
  isObserverRow,
  observerLabelFor,
  taskProgressFor,
} from '../data/dayBucketing';
import type { Task } from '../types';

const DAY_MS = 24 * 60 * 60 * 1000;

// Everything assigned to one member — past and future, not just today.
// Reached via the "All tasks" link in the day header.
export function AllTasksView() {
  const navigate = useNavigate();
  const { memberId } = useParams<{ memberId: string }>();
  const { householdTimezone } = useAuth();
  const { tasks, loading, offline } = useTasks();
  const { members } = useMembers();
  const { attempt } = useToast();
  const pendingWrites = usePendingWrites();

  // Scrolls to "today" (or the nearest group to it) once on load — without
  // this the list starts at its oldest record and needs a long manual
  // scroll to reach anything current.
  const groupRefs = useRef<Record<string, HTMLDivElement | null>>({});
  const scrolledRef = useRef(false);
  const targetKeyRef = useRef<string | null>(null);

  useEffect(() => {
    scrolledRef.current = false;
  }, [memberId]);

  useEffect(() => {
    if (scrolledRef.current) return;
    const key = targetKeyRef.current;
    const el = key ? groupRefs.current[key] : null;
    if (el) {
      el.scrollIntoView({ block: 'start' });
      scrolledRef.current = true;
    }
  });

  if ((loading && !offline) || !householdTimezone || !memberId) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  // Last-synced data (M5 read cache) still shows here even when offline —
  // this only fires on a genuinely cold, never-cached start.
  if (offline && tasks.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Offline — no data to show yet.</div>;
  }

  const mine = tasks.filter((t) => isRelevantToMember(t, memberId));
  const noDate = mine.filter((t) => !t.due);
  // Sorted/grouped by effectiveDue, not raw `due` — a task completed days
  // late sits under the day it was actually finished, not its original due
  // day (see dayBucketing.ts's effectiveDue).
  const dated = mine
    .filter((t): t is Task & { due: string } => !!t.due)
    .sort((a, b) => new Date(effectiveDue(a)!).getTime() - new Date(effectiveDue(b)!).getTime());

  const todayKey = formatInTimeZone(new Date(), householdTimezone, 'yyyy-MM-dd');
  const yesterdayKey = formatInTimeZone(new Date(Date.now() - DAY_MS), householdTimezone, 'yyyy-MM-dd');
  const tomorrowKey = formatInTimeZone(new Date(Date.now() + DAY_MS), householdTimezone, 'yyyy-MM-dd');

  // Grouped by household-local calendar day, oldest -> newest — reasonable
  // default since no ordering was specified; flip the sort above if newest
  // first reads better in practice.
  const dateGroups: { key: string; label: string; tasks: Task[] }[] = [];
  for (const task of dated) {
    const due = effectiveDue(task)!;
    const key = formatInTimeZone(new Date(due), householdTimezone, 'yyyy-MM-dd');
    let group = dateGroups[dateGroups.length - 1];
    if (!group || group.key !== key) {
      const label =
        key === todayKey
          ? 'Today'
          : key === yesterdayKey
            ? 'Yesterday'
            : key === tomorrowKey
              ? 'Tomorrow'
              : formatInTimeZone(new Date(due), householdTimezone, 'EEE d MMM');
      group = { key, label, tasks: [] };
      dateGroups.push(group);
    }
    group.tasks.push(task);
  }

  const groups: { key: string; label: string; tasks: Task[] }[] =
    noDate.length > 0 ? [{ key: 'no-date', label: 'No date', tasks: noDate }, ...dateGroups] : dateGroups;

  // Prefer an exact "today" group; otherwise the nearest upcoming one;
  // otherwise the most recent past one (dateGroups is oldest -> newest, so
  // that's the last entry). Searched over dateGroups, not groups — the
  // "no-date" key sorts after every date key lexicographically and would
  // otherwise wrongly win as "upcoming".
  const todayGroup = dateGroups.find((g) => g.key === todayKey);
  const upcomingGroup = dateGroups.find((g) => g.key > todayKey);
  targetKeyRef.current = todayGroup?.key ?? upcomingGroup?.key ?? dateGroups[dateGroups.length - 1]?.key ?? null;

  if (groups.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">No tasks yet.</div>;
  }

  return (
    <div>
      {groups.map((group) => (
        <div key={group.key} ref={(el) => { groupRefs.current[group.key] = el; }}>
          <div className="px-[18px] py-3 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            {group.label}
          </div>
          <div className="mx-[18px] mb-4 border-2 border-ink">
            {group.tasks.map((task) => {
              const time = task.due && !task.all_day ? formatTaskTime(effectiveDue(task)!, householdTimezone) : '';
              const done = isTaskDoneFor(task, memberId);
              const isObserver = isObserverRow(task, memberId);
              const progress = taskProgressFor(task, memberId);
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
                  <span className="flex shrink-0 items-center gap-2">
                    {progress && <span className="text-xs font-extrabold text-ink no-underline">{progress}</span>}
                    {isObserver ? (
                      <div className="w-[64px] min-w-0 shrink-0 break-words text-right text-[10px] font-extrabold uppercase leading-tight text-ink/40">
                        {observerLabelFor(task, members)}
                      </div>
                    ) : (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          attempt(() => toggleTaskDoneFor(task, memberId, !done), 'Could not update task');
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
                    )}
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      ))}
    </div>
  );
}
