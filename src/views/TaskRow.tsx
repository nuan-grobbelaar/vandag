import type { Task } from '../types';

interface TaskRowProps {
  task: Task;
  /** Time has passed and the task is still open. Derived by the caller (M1 dayBucketing). */
  overdue?: boolean;
  /** The next upcoming timed item today. Derived by the caller (M1 dayBucketing). */
  current?: boolean;
  onToggleDone?: () => void;
}

// Single task line — timed slot (checkbox, time, title). §2.6, wired to
// mutations.toggleDone in M1. See src/styles/index.css for the token reference.
export function TaskRow({ task, overdue, current, onToggleDone }: TaskRowProps) {
  const done = task.status === 'done';
  const textClass = done ? 'text-ink/30 line-through' : overdue ? 'text-danger' : 'text-ink';

  return (
    <div className={`flex items-stretch border-b-2 border-ink last:border-b-0 ${current && !done ? 'bg-accent' : ''}`}>
      <div className={`w-[84px] shrink-0 border-r-2 border-ink px-[14px] py-[14px] font-mono text-base ${textClass}`}>
        {task.due ? formatTime(task.due) : ''}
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
export function AnytimeRow({ task }: { task: Task }) {
  return (
    <div className="border-b-2 border-ink px-[14px] py-[10px] text-[13px] font-bold text-ink last:border-b-0">
      {task.title}
    </div>
  );
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}
