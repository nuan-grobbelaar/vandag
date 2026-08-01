/**
 * Stops pinch-zoom, on top of the viewport meta tag in index.html
 * (`maximum-scale=1, user-scalable=no`) which modern iOS Safari ignores for
 * pinch specifically — it still needs an explicit gesture handler there.
 * Call once at startup.
 */
export function disableZoom(): void {
  // Safari-only gesture events (pinch), not in the standard DOM event map.
  const preventGesture = (e: Event) => e.preventDefault();
  document.addEventListener('gesturestart', preventGesture);
  document.addEventListener('gesturechange', preventGesture);

  // Cross-browser fallback: block any multi-touch move, which is what a
  // pinch gesture actually is on non-Safari engines too. Must be a
  // non-passive listener for preventDefault() to have any effect.
  document.addEventListener(
    'touchmove',
    (e: TouchEvent) => {
      if (e.touches.length > 1) e.preventDefault();
    },
    { passive: false },
  );
}
