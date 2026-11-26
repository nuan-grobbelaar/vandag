import { useEffect, useState, type FormEvent } from 'react';
import { useSearchParams } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';
import { pb } from '../pb';
import { useAuth } from '../auth/AuthContext';

// Approve page for the device-code sign-in flow (docs/tui-design.md §9.3). A TUI
// shows a code; a signed-in user confirms it here. §9.1: this page never reads
// or shows the browser's own auth token (pb.send attaches it to the request
// internally) — the server mints a separate token for the terminal.

const ALPHABET = 'BCDFGHJKLMNPQRSTVWXZ';
const CODE_LENGTH = 8;

/** Mirrors the server's normalisation: uppercase, drop non-alphabet chars, reinsert the dash. */
function normalizeUserCode(raw: string): string {
  const chars = raw
    .toUpperCase()
    .split('')
    .filter((c) => ALPHABET.includes(c))
    .slice(0, CODE_LENGTH)
    .join('');
  return chars.length > 4 ? `${chars.slice(0, 4)}-${chars.slice(4)}` : chars;
}

const isComplete = (code: string) => code.length === CODE_LENGTH + 1;

interface Lookup {
  device_name: string;
  user_code: string;
  expires_at: string;
}

type Phase =
  | { kind: 'idle' }
  | { kind: 'looking' }
  | { kind: 'found'; lookup: Lookup }
  | { kind: 'submitting'; lookup: Lookup }
  | { kind: 'done' }
  | { kind: 'denied' }
  | { kind: 'notfound' }
  | { kind: 'error' };

export function LinkDevicePage() {
  const { me } = useAuth();
  const [searchParams] = useSearchParams();
  const initialCode = normalizeUserCode(searchParams.get('code') ?? '');
  const [code, setCode] = useState(initialCode);
  const [phase, setPhase] = useState<Phase>({ kind: 'idle' });

  async function lookup(userCode: string, isCancelled: () => boolean = () => false) {
    setPhase({ kind: 'looking' });
    try {
      const res = await pb.send<Lookup>('/api/vandag/device/lookup', {
        method: 'GET',
        query: { code: userCode },
      });
      if (!isCancelled()) setPhase({ kind: 'found', lookup: res });
    } catch (err) {
      if (isCancelled()) return;
      setPhase(err instanceof ClientResponseError && err.status === 404 ? { kind: 'notfound' } : { kind: 'error' });
    }
  }

  // A code that arrived via the link (?code=) is looked up automatically — a
  // read-only GET. A hand-typed code waits for the user to press "Continue".
  // Nothing is ever approved without a click on Approve/Deny.
  useEffect(() => {
    if (!isComplete(initialCode)) return;
    let cancelled = false;
    void lookup(initialCode, () => cancelled);
    return () => {
      cancelled = true;
    };
  }, [initialCode]);

  function handleCodeChange(value: string) {
    setCode(normalizeUserCode(value));
    // Editing the code invalidates whatever was looked up for the old one.
    setPhase({ kind: 'idle' });
  }

  function handleLookup(e: FormEvent) {
    e.preventDefault();
    if (isComplete(code)) void lookup(code);
  }

  async function respond(info: Lookup, approve: boolean) {
    setPhase({ kind: 'submitting', lookup: info });
    try {
      await pb.send('/api/vandag/device/approve', {
        method: 'POST',
        body: { user_code: info.user_code, approve },
      });
      setPhase({ kind: approve ? 'done' : 'denied' });
    } catch (err) {
      setPhase(err instanceof ClientResponseError && err.status === 404 ? { kind: 'notfound' } : { kind: 'error' });
    }
  }

  const info = phase.kind === 'found' || phase.kind === 'submitting' ? phase.lookup : null;
  const busy = phase.kind === 'looking' || phase.kind === 'submitting';

  return (
    <div className="flex flex-col gap-4 p-[18px]">
      {phase.kind === 'done' && (
        <p role="status" className="border-2 border-ink bg-accent px-[14px] py-[14px] text-[15px] font-bold text-ink">
          Done — you can close this tab and return to the terminal.
        </p>
      )}
      {phase.kind === 'denied' && (
        <p role="status" className="border-2 border-ink px-[14px] py-[14px] text-[15px] font-bold text-ink">
          Denied.
        </p>
      )}
      {phase.kind === 'notfound' && (
        <p role="alert" className="text-[13px] font-bold text-danger">
          Code not found or expired.
        </p>
      )}
      {phase.kind === 'error' && (
        <p role="alert" className="text-[13px] font-bold text-danger">
          Something went wrong. Try again.
        </p>
      )}

      {info && (
        <div className="flex flex-col gap-4 border-2 border-ink px-[14px] py-[14px]">
          <p className="text-[15px] text-ink">
            Allow <strong className="font-extrabold">{info.device_name}</strong> to sign in as{' '}
            <strong className="font-extrabold">{me?.name ?? 'you'}</strong>? Code{' '}
            <strong className="font-mono font-extrabold">{info.user_code}</strong> — only approve if you
            started this on your own device.
          </p>
          <div className="flex gap-3">
            <button
              type="button"
              disabled={busy}
              onClick={() => void respond(info, true)}
              className="flex-1 border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50"
            >
              Approve
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => void respond(info, false)}
              className="flex-1 border-2 border-ink bg-paper py-3 text-[15px] font-extrabold uppercase tracking-wide text-ink disabled:opacity-50"
            >
              Deny
            </button>
          </div>
        </div>
      )}

      {phase.kind !== 'done' && phase.kind !== 'denied' && !info && (
        <form onSubmit={handleLookup} className="flex flex-col gap-4">
          <label className="flex flex-col gap-1">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
              Code from your terminal
            </span>
            <input
              type="text"
              value={code}
              onChange={(e) => handleCodeChange(e.target.value)}
              placeholder="XXXX-XXXX"
              autoComplete="off"
              autoCapitalize="characters"
              spellCheck={false}
              className="border-2 border-ink bg-paper px-3 py-2 font-mono text-[15px] font-bold uppercase text-ink outline-none"
            />
          </label>
          <button
            type="submit"
            disabled={busy || !isComplete(code)}
            className="border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50"
          >
            {phase.kind === 'looking' ? 'Looking up…' : 'Continue'}
          </button>
        </form>
      )}
    </div>
  );
}
