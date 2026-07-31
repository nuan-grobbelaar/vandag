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
    <div className={`flex items-stretch border-b-2 border-ink ${current && !done ? 'bg-accent' : ''}`}>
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

/** Anytime-bucket item — matches the wireframe's bordered list, with an explicit checkbox. */
export function AnytimeRow({ task, onToggleDone }: { task: Task; onToggleDone?: () => void }) {
  const done = task.status === 'done';
  return (
    <div className="flex items-stretch border-b-2 border-ink last:border-b-0">
      <div className={`flex-1 px-[14px] py-[10px] text-[13px] font-bold ${done ? 'text-ink/30 line-through' : 'text-ink'}`}>
        {task.title}
      </div>
      <button
        type="button"
        onClick={onToggleDone}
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
    </div>
  );
}
