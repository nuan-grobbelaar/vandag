// Single task line: checkbox, time, title (§2.6). Wired in M1.
import type { Task } from '../types';

export function TaskRow({ task }: { task: Task }) {
  return <div className="text-sm text-slate-200">{task.title}</div>;
}
