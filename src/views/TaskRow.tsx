import type { Task } from '../types';
import { formatTaskTime } from '../data/dayBucketing';

interface TaskRowProps {
  task: Task;
  /** IANA tz (§6): times render in the household's day, not the device's. */
  householdTimezone: string;
  /** Time has passed and the task is still open. Derived by the caller (dayBucketing). */
  overdue?: boolean;
  /** The next upcoming timed item today. Derived by the caller (dayBucketing). */
  current?: boolean;
  onToggleDone?: () => void;
}

// Single task line — timed slot (checkbox, time, title). §2.6, wired to
// mutations.toggleDone. See src/styles/index.css for the token reference.
export function TaskRow({ task, householdTimezone, overdue, current, onToggleDone }: TaskRowProps) {
  const done = task.status === 'done';
  const textClass = done ? 'text-ink/30 line-through' : overdue ? 'text-danger' : 'text-ink';

  return (
    <div className={`flex items-stretch border-b-2 border-ink last:border-b-0 ${current && !done ? 'bg-accent' : ''}`}>
      <div className={`w-[84px] shrink-0 border-r-2 border-ink px-[14px] py-[14px] font-mono text-base ${textClass}`}>
        {task.due ? formatTaskTime(task.due, householdTimezone) : ''}
      </div>
      <div className={`flex-1 border-r-2 border-ink px-[14px] py-[14px] text-[15px] font-bold ${textClass}`}>
        {task.title}
      </div>
      <button
        type="button"
        onClick={onToggleDone}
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
    </div>
  );
}

/** Anytime-bucket item — no time/checkbox chrome, matches the wireframe's bordered list. */
export function AnytimeRow({ task, onToggleDone }: { task: Task; onToggleDone?: () => void }) {
  const done = task.status === 'done';
  return (
    <button
      type="button"
      onClick={onToggleDone}
      className={`block w-full border-b-2 border-ink px-[14px] py-[10px] text-left text-[13px] font-bold last:border-b-0 ${
        done ? 'text-ink/30 line-through' : 'text-ink'
      }`}
    >
      {task.title}
    </button>
  );
}
