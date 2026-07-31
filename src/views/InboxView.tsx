import { useAuth } from '../auth/AuthContext';
import { useTasks } from '../data/useTasks';
import { claim } from '../data/mutations';

// Unassigned pool — anyone can add, anyone can claim (§2.3, §2.4).
export function InboxView() {
  const { me } = useAuth();
  const { tasks, loading } = useTasks();

  if (loading) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  const inbox = tasks.filter((t) => !t.assignee && t.status === 'open');

  if (inbox.length === 0) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Inbox is empty.</div>;
  }

  return (
    <div className="mx-[18px] my-4 border-2 border-ink">
      {inbox.map((task) => (
        <div
          key={task.id}
          className="flex items-center justify-between border-b-2 border-ink px-[14px] py-[14px] last:border-b-0"
        >
          <span className="text-[15px] font-bold text-ink">{task.title}</span>
          <button
            type="button"
            disabled={!me}
            onClick={() => me && claim(task.id, me.id)}
            className="border-2 border-ink bg-paper px-2 py-1 text-[11px] font-extrabold uppercase text-ink disabled:opacity-40"
          >
            Claim
          </button>
        </div>
      ))}
    </div>
  );
}
