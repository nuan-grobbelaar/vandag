import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from 'react';

interface Toast {
  id: number;
  message: string;
  retry: () => void;
}

interface ToastContextValue {
  /** Run a write; on failure, show a retry toast that re-runs the exact same call. */
  attempt: (fn: () => Promise<unknown>, message: string) => void;
}

const ToastContext = createContext<ToastContextValue | undefined>(undefined);

// Failed writes need connectivity to retry — no offline queue (§5.3). This
// just surfaces the failure with a one-tap retry instead of failing silently,
// which every mutation call site (toggleDone, claim) was doing before.
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(0);

  const dismiss = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const attempt = useCallback(
    (fn: () => Promise<unknown>, message: string) => {
      fn().catch(() => {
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

  return (
    <ToastContext.Provider value={{ attempt }}>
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
                <button
                  type="button"
                  onClick={t.retry}
                  className="border-2 border-ink bg-ink px-2 py-1 text-[11px] font-extrabold uppercase text-accent"
                >
                  Retry
                </button>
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
