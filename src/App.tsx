import { Outlet, useMatch } from 'react-router-dom';
import { AvatarSwitcher } from './views/AvatarSwitcher';

// Neo-brutalist shell (see src/styles/index.css for the token reference).
// Title bar + tabs are persistent chrome; the route content is just rows.
export function App() {
  const dayMatch = useMatch('/day/:memberId');
  const today = new Date().toLocaleDateString('en-GB', {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
  });

  // M1 will resolve memberId -> the member's real name via useMembers.
  const title = dayMatch ? `${dayMatch.params.memberId ?? 'DAY'}'S DAY` : 'INBOX';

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
            className="text-[15px] font-extrabold uppercase tracking-wide text-accent"
          >
            [ + Quick add ]
          </button>
        </footer>
      </div>
    </div>
  );
}
