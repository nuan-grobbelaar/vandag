import type { Task } from '../types';
import { TaskRow, AnytimeRow } from './TaskRow';

// Per-person day: timed slots + "anytime today" bucket (§2.5).
// Demo data only — M1 replaces this with useTasks + dayBucketing.ts, real
// due dates, and a real "next up"/"overdue" computation.
const DEMO_TIMED: Task[] = [
  { id: 'd1', household: 'h', title: 'Swim practice pickup', status: 'open', due: todayAt(8, 0) },
  { id: 'd2', household: 'h', title: 'Piano lesson', status: 'open', due: todayAt(10, 30) },
  { id: 'd3', household: 'h', title: 'Pack lunch', status: 'done', due: todayAt(12, 0) },
  { id: 'd4', household: 'h', title: 'Homework check', status: 'open', due: todayAt(15, 45) },
] as Task[];

const DEMO_ANYTIME: Task[] = [
  { id: 'd5', household: 'h', title: 'Return library books', status: 'open', all_day: true },
  { id: 'd6', household: 'h', title: 'Feed the fish', status: 'open', all_day: true },
] as Task[];

function todayAt(hours: number, minutes: number): string {
  const d = new Date();
  d.setHours(hours, minutes, 0, 0);
  return d.toISOString();
}

export function DayView() {
  return (
    <div>
      <div>
        {DEMO_TIMED.map((task, i) => (
          <TaskRow key={task.id} task={task} overdue={i === 0} current={i === 1} />
        ))}
      </div>
      <div className="px-[18px] py-3 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
        Anytime
      </div>
      <div className="mx-[18px] mb-4 border-2 border-ink">
        {DEMO_ANYTIME.map((task) => (
          <AnytimeRow key={task.id} task={task} />
        ))}
      </div>
    </div>
  );
}
