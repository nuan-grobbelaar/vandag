import { useNavigate } from 'react-router-dom';
import type { Task } from '../types';
import { formatTaskTime, daysOverdue, effectiveDue } from '../data/dayBucketing';
import { usePendingWrites } from '../data/WriteQueueContext';

/** M5: small muted badge for a task with a queued-but-not-synced write. */
function SyncBadge() {
  return <span className="shrink-0 text-xs font-extrabold text-ink/40">SYNC</span>;
}

interface TaskRowProps {
  task: Task;
  /** IANA tz (§6): times render in the household's day, not the device's. */
  householdTimezone: string;
  /**
   * Whether this row counts as done — from the viewing member's own point
   * of view (`dayBucketing.ts`'s `isTaskDoneFor`), not always `task.status`
   * directly: a multi-assign task can be done for one assignee and still
   * open for another. Computed by the caller, not derived here.
   */
  done: boolean;
  /** Time has passed and the task is still open. Derived by the caller (dayBucketing). */
  overdue?: boolean;
  /** The next upcoming timed item today. Derived by the caller (dayBucketing). */
  current?: boolean;
  /** Left undefined for a row the viewer can't personally complete (e.g. a creator only observing a task) — the checkbox then no-ops. */
  onToggleDone?: () => void;
  /**
   * Set only for a creator-observer row (`dayBucketing.ts`'s
   * `isObserverRow`/`observerLabelFor`) — replaces the checkbox entirely
   * with this instead (the assignee's name, or "Inbox"), since there's
   * nothing for the viewer to personally toggle.
   */
  observerLabel?: string;
  /** Multi-assign "x/y" completed count for its creator (`taskProgressFor`) — shown next to the late-days badge, whether or not they're also an assignee. */
  progress?: string;
}

// Single task line — timed slot (checkbox, time, title). §2.6, wired to
// mutations.toggleDone/toggleTaskDoneFor. See src/styles/index.css for the token reference.
export function TaskRow({
  task,
  householdTimezone,
  done,
  overdue,
  current,
  onToggleDone,
  observerLabel,
  progress,
}: TaskRowProps) {
  const navigate = useNavigate();
  const textClass = done ? 'text-ink/30 line-through' : overdue ? 'text-danger' : 'text-ink';
  const lateDays = !done && task.due ? daysOverdue(task.due, householdTimezone) : 0;
  const pending = usePendingWrites().has(task.id);
  const displayDue = effectiveDue(task);

  return (
    <div
      role="button"
      tabIndex={0}
      onClick={() => navigate(`/task/${task.id}`)}
      className={`flex items-stretch border-b-2 border-ink ${current && !done ? 'bg-accent' : ''}`}
    >
      <div className={`w-[84px] shrink-0 border-r-2 border-ink px-[14px] py-[14px] font-mono text-base ${textClass}`}>
        {displayDue ? formatTaskTime(displayDue, householdTimezone) : ''}
      </div>
      <div className={`flex flex-1 items-center justify-between gap-2 border-r-2 border-ink px-[14px] py-[14px] text-[15px] font-bold ${textClass}`}>
        <span>{task.title}</span>
        <span className="flex shrink-0 gap-2">
          {pending && <SyncBadge />}
          {progress && <span className="text-xs font-extrabold text-ink no-underline">{progress}</span>}
          {lateDays > 0 && <span className="text-xs font-extrabold text-danger">{lateDays}D</span>}
        </span>
      </div>
      {observerLabel !== undefined ? (
        <div className="flex w-[54px] shrink-0 items-center justify-center px-1 text-center text-[10px] font-extrabold uppercase leading-tight text-ink/40">
          <span className="min-w-0 break-words">{observerLabel}</span>
        </div>
      ) : (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onToggleDone?.();
          }}
          aria-label={done ? 'Mark not done' : 'Mark done'}
          className="flex w-[54px] shrink-0 items-center justify-center"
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
    </div>
  );
}

/** Anytime-bucket item — matches the wireframe's bordered list, with an explicit checkbox. */
export function AnytimeRow({
  task,
  householdTimezone,
  done,
  onToggleDone,
  observerLabel,
  progress,
}: {
  task: Task;
  householdTimezone: string;
  /** See TaskRowProps.done — computed by the caller, not derived here. */
  done: boolean;
  onToggleDone?: () => void;
  /** See TaskRowProps.observerLabel. */
  observerLabel?: string;
  /** See TaskRowProps.progress. */
  progress?: string;
}) {
  const navigate = useNavigate();
  const lateDays = !done && task.due ? daysOverdue(task.due, householdTimezone) : 0;
  const pending = usePendingWrites().has(task.id);
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={() => navigate(`/task/${task.id}`)}
      className="flex items-stretch border-b-2 border-ink last:border-b-0"
    >
      <div
        className={`flex flex-1 items-center justify-between gap-2 px-[14px] py-[10px] text-[13px] font-bold ${done ? 'text-ink/30 line-through' : 'text-ink'}`}
      >
        <span>{task.title}</span>
        <span className="flex shrink-0 gap-2">
          {pending && <SyncBadge />}
          {progress && <span className="text-xs font-extrabold text-ink no-underline">{progress}</span>}
          {lateDays > 0 && <span className="text-xs font-extrabold text-danger">{lateDays}D</span>}
        </span>
      </div>
      {observerLabel !== undefined ? (
        <div className="flex w-[40px] shrink-0 items-center justify-center px-1 text-center text-[9px] font-extrabold uppercase leading-tight text-ink/40">
          <span className="min-w-0 break-words">{observerLabel}</span>
        </div>
      ) : (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onToggleDone?.();
          }}
          aria-label={done ? 'Mark not done' : 'Mark done'}
          className="flex w-[40px] shrink-0 items-center justify-center border-l-2 border-ink"
        >
          {done ? (
            <span className="flex h-4 w-4 items-center justify-center bg-ink text-[10px] font-bold text-white">
              X
            </span>
          ) : (
            <span className="h-4 w-4 border-2 border-ink" />
          )}
        </button>
      )}
    </div>
  );
}
