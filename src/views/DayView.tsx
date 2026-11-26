import { useEffect, useState, type ReactNode } from 'react';
import { useParams } from 'react-router-dom';
import { formatInTimeZone } from 'date-fns-tz';
import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { useMembers } from '../data/useMembers';
import {
  bucketTasksForDay,
  bucketAssignedTasksForTomorrow,
  isTaskDoneFor,
  observerLabelFor,
  taskProgressFor,
} from '../data/dayBucketing';
import { toggleTaskDoneFor } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { TaskRow, AnytimeRow } from './TaskRow';
import type { Task } from '../types';

const TOMORROW_BUTTON_HOUR = 18;

/** Household-local "is it >= `hour` right now", re-checked once a minute so the Tomorrow button can appear on its own without needing a click/reload. */
function useIsAfterHour(hour: number, householdTimezone: string | null): boolean {
  const [, tick] = useState(0);
  useEffect(() => {
    const id = setInterval(() => tick((n) => n + 1), 60_000);
    return () => clearInterval(id);
  }, []);
  if (!householdTimezone) return false;
  return Number(formatInTimeZone(new Date(), householdTimezone, 'H')) >= hour;
}

// Per-person day: timed slots + "anytime today" bucket (§2.5). Only tasks
// actually assigned to this member show by default — anything they're
// only watching (created but assigned elsewhere/to several people/still
// unclaimed) lives in a collapsed "Watching" section instead, so the main
// view stays just their own load. A "Tomorrow" peek, appearing only in the
// evening, reuses the same collapsible panel.
export function DayView() {
  const { memberId } = useParams<{ memberId: string }>();
  const { householdTimezone } = useAuth();
  const { tasks, loading, offline } = useTasks();
  const { members } = useMembers();
  const { attempt } = useToast();

  const [expandedSection, setExpandedSection] = useState<'watching' | 'tomorrow' | null>(null);
  const showTomorrowButton = useIsAfterHour(TOMORROW_BUTTON_HOUR, householdTimezone);

  if ((loading && !offline) || !householdTimezone || !memberId) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  // No offline-first cache by design (§5.3) — a failed cold-start fetch
  // clears `loading` (so the app doesn't hang) but leaves nothing to show.
  if (offline && tasks.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Offline — no data to show yet.</div>;
  }

  const { timed: relevantTimed, anytime: relevantAnytime } = bucketTasksForDay(tasks, memberId, householdTimezone);
  const isAssigned = (t: Task) => t.assignee.includes(memberId);
  const timed = relevantTimed.filter(isAssigned);
  const anytime = relevantAnytime.filter(isAssigned);
  const watchingTimed = relevantTimed.filter((t) => !isAssigned(t));
  const watchingAnytime = relevantAnytime.filter((t) => !isAssigned(t));
  const watchingCount = watchingTimed.length + watchingAnytime.length;

  const { timed: tomorrowTimed, anytime: tomorrowAnytime } = bucketAssignedTasksForTomorrow(
    tasks,
    memberId,
    householdTimezone,
  );
  const tomorrowCount = tomorrowTimed.length + tomorrowAnytime.length;

  const now = Date.now();
  const nextUpId = timed.find((t) => !isTaskDoneFor(t, memberId) && new Date(t.due!).getTime() >= now)?.id;

  function toggleHandlerFor(task: Task) {
    const done = isTaskDoneFor(task, memberId!);
    return () => attempt(() => toggleTaskDoneFor(task, memberId!, !done), 'Could not update task');
  }

  return (
    <div>
      <div>
        {timed.map((task) => {
          const done = isTaskDoneFor(task, memberId);
          return (
            <TaskRow
              key={task.id}
              task={task}
              householdTimezone={householdTimezone}
              done={done}
              overdue={!done && new Date(task.due!).getTime() < now}
              current={task.id === nextUpId}
              onToggleDone={toggleHandlerFor(task)}
              progress={taskProgressFor(task, memberId)}
            />
          );
        })}
      </div>

      {anytime.length > 0 && (
        <>
          <div className="px-[18px] py-3 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Anytime
          </div>
          <div className="mx-[18px] border-2 border-ink">
            {anytime.map((task) => (
              <AnytimeRow
                key={task.id}
                task={task}
                householdTimezone={householdTimezone}
                done={isTaskDoneFor(task, memberId)}
                onToggleDone={toggleHandlerFor(task)}
                progress={taskProgressFor(task, memberId)}
              />
            ))}
          </div>
        </>
      )}

      {expandedSection === 'watching' && (
        <CollapsiblePanel title="Watching">
          {watchingCount === 0 ? (
            <EmptyPanelNote>Nothing you're watching right now.</EmptyPanelNote>
          ) : (
            <>
              {watchingTimed.map((task) => (
                <TaskRow
                  key={task.id}
                  task={task}
                  householdTimezone={householdTimezone}
                  done={isTaskDoneFor(task, memberId)}
                  observerLabel={observerLabelFor(task, members)}
                  progress={taskProgressFor(task, memberId)}
                />
              ))}
              {watchingAnytime.map((task) => (
                <AnytimeRow
                  key={task.id}
                  task={task}
                  householdTimezone={householdTimezone}
                  done={isTaskDoneFor(task, memberId)}
                  observerLabel={observerLabelFor(task, members)}
                  progress={taskProgressFor(task, memberId)}
                />
              ))}
            </>
          )}
        </CollapsiblePanel>
      )}

      {expandedSection === 'tomorrow' && (
        <CollapsiblePanel title="Tomorrow">
          {tomorrowCount === 0 ? (
            <EmptyPanelNote>Nothing due tomorrow yet.</EmptyPanelNote>
          ) : (
            <>
              {tomorrowTimed.map((task) => (
                <TaskRow
                  key={task.id}
                  task={task}
                  householdTimezone={householdTimezone}
                  done={isTaskDoneFor(task, memberId)}
                  onToggleDone={toggleHandlerFor(task)}
                  progress={taskProgressFor(task, memberId)}
                />
              ))}
              {tomorrowAnytime.map((task) => (
                <AnytimeRow
                  key={task.id}
                  task={task}
                  householdTimezone={householdTimezone}
                  done={isTaskDoneFor(task, memberId)}
                  onToggleDone={toggleHandlerFor(task)}
                  progress={taskProgressFor(task, memberId)}
                />
              ))}
            </>
          )}
        </CollapsiblePanel>
      )}

      <div className="flex items-center justify-between px-[18px] py-4">
        <button
          type="button"
          onClick={() => setExpandedSection((prev) => (prev === 'watching' ? null : 'watching'))}
          className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50"
        >
          {expandedSection === 'watching' ? '▴' : '▾'} Watching{watchingCount > 0 ? ` · ${watchingCount}` : ''}
        </button>
        {showTomorrowButton && (
          <button
            type="button"
            onClick={() => setExpandedSection((prev) => (prev === 'tomorrow' ? null : 'tomorrow'))}
            className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50"
          >
            Tomorrow{tomorrowCount > 0 ? ` · ${tomorrowCount}` : ''} {expandedSection === 'tomorrow' ? '▴' : '▾'}
          </button>
        )}
      </div>
    </div>
  );
}

function CollapsiblePanel({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="mx-[18px] mt-4 border-2 border-ink">
      <div className="border-b-2 border-ink bg-canvas px-[14px] py-2 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
        {title}
      </div>
      {children}
    </div>
  );
}

function EmptyPanelNote({ children }: { children: ReactNode }) {
  return <div className="px-[14px] py-3 text-[13px] font-bold text-ink/40">{children}</div>;
}
