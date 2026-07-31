import { Link } from 'react-router-dom';

// Top row: avatar per member + inbox tab with unclaimed-count badge (§2.8).
// Full member/badge wiring lands in M1; this is the M0 shell placeholder.
export function AvatarSwitcher() {
  return (
    <nav className="flex items-center gap-3 border-b border-slate-800 bg-slate-950 px-4 py-3 text-slate-100">
      <Link to="/" className="text-sm font-semibold tracking-tight">
        Vandag
      </Link>
      <div className="ml-auto flex items-center gap-2">
        <Link
          to="/inbox"
          className="rounded-full bg-slate-800 px-3 py-1 text-xs text-slate-300 hover:bg-slate-700"
        >
          Inbox
        </Link>
      </div>
    </nav>
  );
}
