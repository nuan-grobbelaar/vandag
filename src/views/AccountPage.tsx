import { useState, type FormEvent } from 'react';
import { Navigate, useNavigate } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';
import { useAuth } from '../auth/AuthContext';
import { useMembers } from '../data/useMembers';
import { useToast } from '../data/ToastContext';
import { usePendingCounts } from '../data/usePendingCounts';
import { clearQueue } from '../data/writeQueue';

// The account page (docs/tui-design.md §11.10.2): who is signed in, which
// household is active (and a switcher when there are several), the connection,
// unsent changes, sign out, and a form to start another household.

// What the server's POST /api/vandag/households accepts (§11.9.3): the zone by shape only.
const ZONE_SHAPE = /^(UTC|[A-Z][A-Za-z_]*(\/[A-Za-z0-9_+-]+){1,2})$/;
const MAX_NAME = 64;

function validZone(zone: string): boolean {
  if (zone.length > 64 || !ZONE_SHAPE.test(zone)) return false;
  try {
    new Intl.DateTimeFormat('en', { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f]/;

function checkName(value: string, what: string): string | null {
  if (!value) return `Enter ${what}.`;
  if ([...value].length > MAX_NAME) return `${what[0].toUpperCase()}${what.slice(1)} can be at most ${MAX_NAME} characters.`;
  if (CONTROL.test(value)) return `${what[0].toUpperCase()}${what.slice(1)} has characters that are not allowed.`;
  return null;
}

function describeFailure(err: unknown): string {
  if (err instanceof ClientResponseError) {
    if (err.status === 0) return 'Could not reach the server. Try again when you are online.';
    const message = (err.response as { message?: unknown } | undefined)?.message;
    if (typeof message === 'string' && message) return message;
  }
  return 'Could not create the household.';
}

const labelClass = 'text-[11px] font-extrabold uppercase tracking-wide text-ink/50';
const inputClass = 'border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none';
const buttonClass = 'border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50';
const quietButtonClass = 'border-2 border-ink bg-paper py-3 text-[15px] font-extrabold uppercase tracking-wide text-ink disabled:opacity-50';

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 border-b-2 border-ink/15 py-3">
      <dt className={labelClass}>{label}</dt>
      <dd className="min-w-0 break-words text-right text-[15px] font-bold text-ink">{children}</dd>
    </div>
  );
}

export function AccountPage() {
  const navigate = useNavigate();
  const { isKiosk, email, household, households, needsHouseholdChoice, switchHousehold, createHousehold, logout, me } = useAuth();
  const { members, offline } = useMembers();
  const { notify } = useToast();
  const pending = usePendingCounts();
  const [confirmingSignOut, setConfirmingSignOut] = useState(false);
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState('');
  const [memberName, setMemberName] = useState(me?.name ?? '');
  const [zone, setZone] = useState(() => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC');
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [signOutError, setSignOutError] = useState<string | null>(null);

  // The wall tablet has no account page: it uses whatever household it resolved.
  if (isKiosk) return <Navigate to="/" replace />;

  async function handleSwitch(id: string) {
    if (id === household?.id && !needsHouseholdChoice) return;
    await switchHousehold(id);
    navigate('/'); // the old household's day page does not exist in the new one
  }

  async function handleSignOut() {
    // The queue lives on this device and signing out is the user's say-so:
    // what was never sent is discarded, as the warning said.
    if (pending.total > 0) {
      try {
        await clearQueue();
      } catch (err) {
        // Signing out with the changes still queued would break the promise made
        // above: stay signed in and say so.
        console.warn('writeQueue: could not clear before sign-out', err);
        setSignOutError('Could not discard the unsent changes, so you are still signed in. Try again.');
        return;
      }
    }
    setSignOutError(null);
    logout();
  }

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    const n = name.trim();
    const m = memberName.trim();
    const z = zone.trim();
    const problem = checkName(n, 'a household name') ?? checkName(m, 'your name') ?? (validZone(z) ? null : 'Enter a time zone such as Europe/London.');
    if (problem) {
      setError(problem);
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await createHousehold({ name: n, member_name: m, timezone: z });
      notify(`Created “${n}”`);
      navigate('/');
    } catch (err) {
      setError(describeFailure(err));
      setSubmitting(false);
    }
  }

  return (
    <div className="flex flex-col gap-6 p-[18px]">
      <dl>
        <Row label="Signed in as">{email ?? '—'}</Row>
        <Row label="Household">
          {household ? `${household.name} · ${members.length} ${members.length === 1 ? 'member' : 'members'}` : '—'}
        </Row>
        <Row label="Connection">{offline ? 'Offline' : 'Live'}</Row>
        <Row label="Pending writes">
          {pending.active}
          {pending.total > pending.active && (
            <span className="block text-[11px] font-extrabold uppercase text-ink/50">
              +{pending.total - pending.active} in other households
            </span>
          )}
        </Row>
      </dl>

      {households.length > 1 && (
        <section aria-label="Households" className="flex flex-col gap-2">
          <h2 className={labelClass}>Switch household</h2>
          {needsHouseholdChoice && (
            <p role="status" className="border-2 border-ink bg-accent px-[14px] py-[10px] text-[13px] font-bold text-ink">
              You are in several households. Pick the one to use; it is remembered on this device.
            </p>
          )}
          <ul className="flex flex-col border-2 border-ink">
            {households.map((h) => {
              const isActive = h.id === household?.id && !needsHouseholdChoice;
              return (
                <li key={h.id} className="border-b-2 border-ink last:border-b-0">
                  <button
                    type="button"
                    aria-pressed={isActive}
                    onClick={() => void handleSwitch(h.id)}
                    className={`w-full px-3 py-3 text-left text-[15px] font-extrabold uppercase tracking-wide ${
                      isActive ? 'bg-ink text-white' : 'bg-paper text-ink'
                    }`}
                  >
                    {h.name}
                  </button>
                </li>
              );
            })}
          </ul>
        </section>
      )}

      {creating ? (
        <form onSubmit={handleCreate} className="flex flex-col gap-4 border-2 border-ink p-[14px]">
          <h2 className={labelClass}>New household</h2>
          <label className="flex flex-col gap-1">
            <span className={labelClass}>Household name</span>
            <input value={name} onChange={(e) => setName(e.target.value)} maxLength={MAX_NAME} autoFocus className={inputClass} />
          </label>
          <label className="flex flex-col gap-1">
            <span className={labelClass}>Your name there</span>
            <input value={memberName} onChange={(e) => setMemberName(e.target.value)} maxLength={MAX_NAME} className={inputClass} />
          </label>
          <label className="flex flex-col gap-1">
            <span className={labelClass}>Time zone</span>
            <input
              value={zone}
              onChange={(e) => setZone(e.target.value)}
              autoCapitalize="none"
              spellCheck={false}
              className={inputClass}
            />
          </label>
          {error && (
            <p role="alert" className="text-[13px] font-bold text-danger">
              {error}
            </p>
          )}
          <div className="flex gap-3">
            <button type="submit" disabled={submitting} className={`flex-1 ${buttonClass}`}>
              {submitting ? 'Creating…' : 'Create household'}
            </button>
            <button
              type="button"
              disabled={submitting}
              onClick={() => {
                setCreating(false);
                setError(null);
              }}
              className={`flex-1 ${quietButtonClass}`}
            >
              Cancel
            </button>
          </div>
        </form>
      ) : (
        <button type="button" onClick={() => setCreating(true)} className={quietButtonClass}>
          + Create household
        </button>
      )}

      {signOutError && (
        <p role="alert" className="text-[13px] font-bold text-danger">
          {signOutError}
        </p>
      )}
      {confirmingSignOut ? (
        <div className="flex flex-col gap-3 border-2 border-ink px-[14px] py-[14px]">
          <p role="alert" className="text-[15px] font-bold text-danger">
            {pending.total} unsent {pending.total === 1 ? 'change' : 'changes'} will be lost.
          </p>
          <div className="flex gap-3">
            <button type="button" onClick={() => void handleSignOut()} className={`flex-1 ${buttonClass}`}>
              Sign out anyway
            </button>
            <button type="button" onClick={() => setConfirmingSignOut(false)} className={`flex-1 ${quietButtonClass}`}>
              Cancel
            </button>
          </div>
        </div>
      ) : (
        <button
          type="button"
          onClick={() => (pending.total > 0 ? setConfirmingSignOut(true) : void handleSignOut())}
          className={quietButtonClass}
        >
          Sign out
        </button>
      )}
    </div>
  );
}
