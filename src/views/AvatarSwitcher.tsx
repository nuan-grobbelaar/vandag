import { NavLink } from 'react-router-dom';

// Top row: one tab per member + inbox tab w/ unclaimed-count badge (§2.8).
// Real members + live badge count wire up in M1 via useMembers/useTasks;
// this is a static demo of the tab visual states for now.
const DEMO_MEMBERS = [
  { id: 'maya', name: 'Maya' },
  { id: 'alex', name: 'Alex' },
  { id: 'sam', name: 'Sam' },
];

const tabClass = ({ isActive }: { isActive: boolean }) =>
  `flex-1 border-r-2 border-ink px-2 py-2.5 text-center text-[11px] font-extrabold uppercase tracking-wide last:border-r-0 ${
    isActive ? 'bg-ink text-white' : 'text-ink/40'
  }`;

export function AvatarSwitcher() {
  return (
    <nav className="flex border-b-2 border-ink">
      {DEMO_MEMBERS.map((m) => (
        <NavLink key={m.id} to={`/day/${m.id}`} className={tabClass}>
          {m.name}
        </NavLink>
      ))}
      <NavLink to="/inbox" className={tabClass}>
        Inbox&middot;3
      </NavLink>
    </nav>
  );
}
