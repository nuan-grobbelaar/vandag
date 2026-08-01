import { registerSW } from 'virtual:pwa-register';

const CHECK_INTERVAL_MS = 60_000;

/**
 * `registerType: 'autoUpdate'` (vite.config.ts) only updates the app when the
 * browser re-checks the SW script — which by default only happens on a fresh
 * navigation/reload. A kiosk tablet (or any tab left open for days, §5.6)
 * never navigates, so it never notices a new deploy exists. Polling
 * registration.update() forces that check periodically instead, and
 * onNeedRefresh forces the reload once an update is actually found — this
 * doesn't rely on registerType's own implicit reload behavior at all.
 */
export function registerServiceWorker(): void {
  const updateSW = registerSW({
    immediate: true,
    onRegisteredSW(_url, registration) {
      if (!registration) return;
      setInterval(() => {
        registration.update().catch(() => {});
      }, CHECK_INTERVAL_MS);
    },
    onNeedRefresh() {
      updateSW(true);
    },
  });
}
