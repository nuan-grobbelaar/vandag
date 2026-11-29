import { Link, Navigate, Outlet, useLocation, useMatch, useNavigate } from 'react-router-dom';
import { useAuth } from './auth/AuthContext';
import { useMembers } from './data/useMembers';
import { useUpdates } from './data/UpdatesContext';
import { AvatarSwitcher } from './views/AvatarSwitcher';
import { KioskCycler } from './kiosk/KioskCycler';

// Neo-brutalist shell (see src/styles/index.css for the token reference).
// Title bar + tabs are persistent chrome; the route content is just rows.
export function App() {
  const location = useLocation();
  const navigate = useNavigate();
  const { isAuthenticated, ready, isKiosk, needsSpaceChoice, space, me } = useAuth();
  const { members } = useMembers();
  const { newTasks, markSeen } = useUpdates();
  const dayMatch = useMatch('/day/:memberId');
  const allMatch = useMatch('/day/:memberId/all');
  const newTaskMatch = useMatch('/task/new');
  // Also matches "/task/new" (":taskId" is a wildcard) — always check
  // newTaskMatch first wherever the two might disagree (see `title` below).
  const taskMatch = useMatch('/task/:taskId');
  const updatesMatch = useMatch('/updates');
  const linkMatch = useMatch('/link');
  const accountMatch = useMatch('/account');

  const today = new Date().toLocaleDateString('en-GB', {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
  });

  if (!ready) return null;
  if (!isAuthenticated) return <Navigate to="/login" replace state={{ from: location.pathname + location.search + location.hash }} />;

  const memberId = dayMatch?.params.memberId ?? allMatch?.params.memberId;
  const activeMember = memberId ? members.find((m) => m.id === memberId) : undefined;
  // "MY DAY" for yourself, "ALEX'S DAY" for anyone else. A kiosk is shared, so
  // it always uses names.
  const whose =
    !isKiosk && activeMember && me && activeMember.id === me.id
      ? 'MY'
      : `${(activeMember?.name ?? '').toUpperCase()}'S`;
  const title = newTaskMatch
    ? 'NEW TASK'
    : accountMatch
      ? 'ACCOUNT'
      : linkMatch
      ? 'LINK DEVICE'
      : updatesMatch
      ? 'UPDATES'
      : taskMatch
        ? 'TASK'
        : allMatch
          ? `${whose} TASKS`
          : dayMatch
            ? `${whose} DAY`
            : 'INBOX';

  return (
    <div className="flex min-h-dvh justify-center bg-canvas sm:py-10">
      {isKiosk && <KioskCycler />}
      <div className="flex w-full max-w-md flex-col bg-paper sm:border-[3px] sm:border-ink sm:shadow-hard">
        <header className="flex items-start justify-between border-b-2 border-ink px-[18px] py-4">
          <h1 className="text-2xl font-extrabold uppercase tracking-tight">{title}</h1>
          {newTasks.length > 0 && !updatesMatch && (
            <Link
              to="/updates"
              className="animate-update-shake ml-auto mr-3 self-center border-2 border-ink px-2 py-0.5 text-[13px] font-extrabold uppercase tracking-wide text-ink"
            >
              New
            </Link>
          )}
          <div className="flex flex-col items-end gap-1">
            <span className="text-xs font-extrabold uppercase text-ink/40">{today}</span>
            {/* Always two lines here, even on /inbox — an invisible placeholder
                keeps the header the same height everywhere instead of growing
                only on day views. */}
            {taskMatch || updatesMatch || accountMatch ? (
              <button
                type="button"
                onClick={() => {
                  // Only leaving the updates screen itself counts as "seen"
                  // — not opening a task from it (that button's own Back
                  // just returns here, and this list must still be intact).
                  if (updatesMatch) markSeen();
                  navigate(-1);
                }}
                className="text-[11px] font-extrabold uppercase tracking-wide text-ink underline"
              >
                ← Back
              </button>
            ) : memberId ? (
              <Link
                to={allMatch ? `/day/${memberId}` : `/day/${memberId}/all`}
                className="text-[11px] font-extrabold uppercase tracking-wide text-ink underline"
              >
                {allMatch ? '← Today' : 'All tasks →'}
              </Link>
            ) : (
              <span className="invisible text-[11px] font-extrabold uppercase tracking-wide" aria-hidden="true">
                All tasks →
              </span>
            )}
          </div>
        </header>
        {needsSpaceChoice && !isKiosk && !accountMatch && (
          <Link
            to="/account"
            className="border-b-2 border-ink bg-accent px-[18px] py-2 text-[13px] font-extrabold uppercase tracking-wide text-ink"
          >
            Showing {space?.name ?? 'a space'} — you are in several. Choose →
          </Link>
        )}
        <AvatarSwitcher />
        <main className="flex-1">
          <Outlet />
        </main>
        <footer className="border-t-2 border-ink bg-ink py-5 text-center">
          <Link to="/task/new" className="text-[15px] font-extrabold uppercase tracking-wide text-accent">
            [ + Quick add ]
          </Link>
          {!isKiosk && (
            <Link to="/account" className="mt-3 block text-[11px] font-extrabold uppercase tracking-wide text-white/60 underline">
              Account
            </Link>
          )}
        </footer>
      </div>
    </div>
  );
}
