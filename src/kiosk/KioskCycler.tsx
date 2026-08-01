import { useEffect, useRef } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { useMembers } from '../data/useMembers';

// Default cycle interval per design doc §5.6 (explicitly marked `[?]` there,
// so this is the picked default — not a hard requirement).
const CYCLE_INTERVAL_MS = 20_000;

// Whether/how long to pause on touch isn't specified in the doc at all (a
// second `[?]` in §5.6 with no stated default) — our own choice: a tap
// pauses auto-cycling for a bit rather than fighting whoever's using the
// tablet, then resumes on its own.
const RESUME_AFTER_TOUCH_MS = 30_000;

/**
 * Auto-rotates through each member's day view in kiosk mode (§5.1a, §5.6) by
 * driving the existing /day/:memberId route — no separate rendering path,
 * so the kiosk tablet gets the exact same DayView/AvatarSwitcher/QuickAdd
 * chrome as a phone, just auto-advancing. Also holds the Screen Wake Lock
 * while the tab is visible, re-acquiring it on visibilitychange (locks are
 * released automatically when a tab backgrounds/the screen locks).
 */
export function KioskCycler() {
  const navigate = useNavigate();
  const { memberId } = useParams<{ memberId: string }>();
  const { members } = useMembers();
  const pausedUntil = useRef(0);

  useEffect(() => {
    function onInteraction() {
      pausedUntil.current = Date.now() + RESUME_AFTER_TOUCH_MS;
    }
    window.addEventListener('pointerdown', onInteraction);
    return () => window.removeEventListener('pointerdown', onInteraction);
  }, []);

  useEffect(() => {
    if (members.length === 0) return;

    const interval = setInterval(() => {
      if (Date.now() < pausedUntil.current) return;
      const currentIndex = members.findIndex((m) => m.id === memberId);
      const nextIndex = (currentIndex + 1) % members.length;
      navigate(`/day/${members[nextIndex].id}`);
    }, CYCLE_INTERVAL_MS);

    return () => clearInterval(interval);
  }, [members, memberId, navigate]);

  useEffect(() => {
    let wakeLock: WakeLockSentinel | null = null;

    async function acquire() {
      try {
        wakeLock = await navigator.wakeLock?.request('screen');
      } catch {
        // Not supported, or denied (e.g. low battery) — kiosk still works,
        // the screen just might sleep on its own timeout.
      }
    }

    function onVisibilityChange() {
      if (document.visibilityState === 'visible') acquire();
    }

    acquire();
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      document.removeEventListener('visibilitychange', onVisibilityChange);
      wakeLock?.release().catch(() => {});
    };
  }, []);

  return null;
}
