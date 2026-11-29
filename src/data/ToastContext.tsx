import { NoHouseholdError } from './queueScope';
import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from 'react';

interface Toast {
  id: number;
  message: string;
  /** Absent for a plain info toast (M5 queued-write confirmation) — no retry button, just dismiss. */
  retry?: () => void;
  /** An extra action button (e.g. Discard). A toast with one stays until dismissed. */
  action?: ToastAction;
}

export interface ToastAction {
  label: string;
  onClick: () => void;
}

interface ToastContextValue {
  /** Run a write; on failure, show a retry toast that re-runs the exact same call. */
  attempt: (fn: () => Promise<unknown>, message: string) => void;
  /**
   * Plain confirmation toast, no retry action (M5: "will add once back
   * online" after a create gets queued). Auto-dismisses after a few
   * seconds — nothing for the user to act on, unlike a failure.
   */
  notify: (message: string, action?: ToastAction) => void;
}

const INFO_AUTO_DISMISS_MS = 4000;

const ToastContext = createContext<ToastContextValue | undefined>(undefined);

// Failed writes need connectivity to retry — no offline queue for non-network
// failures (§5.3); network failures specifically get queued instead (M5,
// mutations.ts) and surface via `notify` here, not `attempt`.
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(0);

  const dismiss = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const attempt = useCallback(
    (fn: () => Promise<unknown>, message: string) => {
      fn().catch((err) => {
        if (err instanceof NoHouseholdError) message = err.message; // say why, not the generic line
        const id = nextId.current++;
        const retry = () => {
          dismiss(id);
          attempt(fn, message);
        };
        setToasts((prev) => [...prev, { id, message, retry }]);
      });
    },
    [dismiss],
  );

  const notify = useCallback(
    (message: string, action?: ToastAction) => {
      const id = nextId.current++;
      setToasts((prev) => [...prev, { id, message, action }]);
      if (!action) setTimeout(() => dismiss(id), INFO_AUTO_DISMISS_MS);
    },
    [dismiss],
  );

  return (
    <ToastContext.Provider value={{ attempt, notify }}>
      {children}
      {toasts.length > 0 && (
        <div className="fixed inset-x-0 bottom-[76px] z-40 mx-auto flex w-full max-w-md flex-col gap-2 px-[18px]">
          {toasts.map((t) => (
            <div
              key={t.id}
              className="flex items-center justify-between gap-3 border-2 border-ink bg-paper px-3 py-2 shadow-hard"
            >
              <span className="text-[13px] font-bold text-ink">{t.message}</span>
              <div className="flex shrink-0 gap-2">
                {t.action && (
                  <button
                    type="button"
                    onClick={() => {
                      dismiss(t.id);
                      t.action?.onClick();
                    }}
                    className="border-2 border-ink bg-ink px-2 py-1 text-[11px] font-extrabold uppercase text-accent"
                  >
                    {t.action.label}
                  </button>
                )}
                {t.retry && (
                  <button
                    type="button"
                    onClick={t.retry}
                    className="border-2 border-ink bg-ink px-2 py-1 text-[11px] font-extrabold uppercase text-accent"
                  >
                    Retry
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => dismiss(t.id)}
                  aria-label="Dismiss"
                  className="px-1 text-sm font-extrabold text-ink/40"
                >
                  &times;
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </ToastContext.Provider>
  );
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error('useToast must be used within ToastProvider');
  return ctx;
}
