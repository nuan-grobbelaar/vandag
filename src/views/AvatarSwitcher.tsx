import { NavLink } from 'react-router-dom';
import { useMembers } from '../data/useMembers';
import { useTasks } from '../data/useTasks';

const tabClass = ({ isActive }: { isActive: boolean }) =>
  `flex-1 border-r-2 border-ink px-2 py-2.5 text-center text-[11px] font-extrabold uppercase tracking-wide last:border-r-0 ${
    isActive ? 'bg-ink text-white' : 'text-ink/40'
  }`;

// Top row: one tab per member + inbox tab w/ live unclaimed-count badge (§2.8).
export function AvatarSwitcher() {
  const { members } = useMembers();
  const { tasks } = useTasks();

  const inboxCount = tasks.filter((t) => t.assignee.length === 0 && t.status === 'open').length;

  return (
    <nav className="flex border-b-2 border-ink">
      {members.map((m) => (
        <NavLink key={m.id} to={`/day/${m.id}`} className={tabClass}>
          {m.name}
        </NavLink>
      ))}
      <NavLink to="/inbox" className={tabClass}>
        Inbox&middot;{inboxCount}
      </NavLink>
    </nav>
  );
}
