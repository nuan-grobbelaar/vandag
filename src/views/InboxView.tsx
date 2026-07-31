import type { Task } from '../types';

// Unassigned pool — anyone can add, anyone can claim (§2.3, §2.4).
// Demo data only; M1 wires this to useTasks (assignee == null) + claim().
const DEMO_INBOX: Task[] = [
  { id: 'i1', household: 'h', title: 'Order acoustic panels', status: 'open' },
  { id: 'i2', household: 'h', title: 'Book dentist for Sam', status: 'open' },
  { id: 'i3', household: 'h', title: 'Renew car insurance', status: 'open' },
] as Task[];

export function InboxView() {
  return (
    <div className="mx-[18px] my-4 border-2 border-ink">
      {DEMO_INBOX.map((task) => (
        <div
          key={task.id}
          className="flex items-center justify-between border-b-2 border-ink px-[14px] py-[14px] last:border-b-0"
        >
          <span className="text-[15px] font-bold text-ink">{task.title}</span>
          <button
            type="button"
            className="border-2 border-ink bg-paper px-2 py-1 text-[11px] font-extrabold uppercase text-ink"
          >
            Claim
          </button>
        </div>
      ))}
    </div>
  );
}
