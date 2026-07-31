import { useState } from 'react';
import { Navigate, Outlet, useLocation, useMatch } from 'react-router-dom';
import { useAuth } from './auth/AuthContext';
import { useMembers } from './data/useMembers';
import { AvatarSwitcher } from './views/AvatarSwitcher';
import { QuickAdd } from './views/QuickAdd';

// Neo-brutalist shell (see src/styles/index.css for the token reference).
// Title bar + tabs are persistent chrome; the route content is just rows.
export function App() {
  const location = useLocation();
  const { isAuthenticated, ready } = useAuth();
  const { members } = useMembers();
  const dayMatch = useMatch('/day/:memberId');
  const [quickAddOpen, setQuickAddOpen] = useState(false);

  const today = new Date().toLocaleDateString('en-GB', {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
  });

  if (!ready) return null;
  if (!isAuthenticated) return <Navigate to="/login" replace state={{ from: location.pathname }} />;

  const activeMember = dayMatch ? members.find((m) => m.id === dayMatch.params.memberId) : undefined;
  const title = dayMatch ? `${(activeMember?.name ?? '').toUpperCase()}'S DAY` : 'INBOX';

  return (
    <div className="flex min-h-dvh justify-center bg-canvas sm:py-10">
      <div className="flex w-full max-w-md flex-col bg-paper sm:border-[3px] sm:border-ink sm:shadow-hard">
        <header className="flex items-baseline justify-between border-b-2 border-ink px-[18px] py-4">
          <h1 className="text-2xl font-extrabold uppercase tracking-tight">{title}</h1>
          <span className="text-xs font-extrabold uppercase text-ink/40">{today}</span>
        </header>
        <AvatarSwitcher />
        <main className="flex-1">
          <Outlet />
        </main>
        <footer className="border-t-2 border-ink bg-ink py-4 text-center">
          <button
            type="button"
            onClick={() => setQuickAddOpen(true)}
            className="text-[15px] font-extrabold uppercase tracking-wide text-accent"
          >
            [ + Quick add ]
          </button>
        </footer>
      </div>

      {quickAddOpen && <QuickAdd onClose={() => setQuickAddOpen(false)} />}
    </div>
  );
}
