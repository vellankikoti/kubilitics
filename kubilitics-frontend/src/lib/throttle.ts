/**
 * Leading + trailing throttle.
 *
 * Fires immediately on the first call, then at most once per `waitMs`; a call
 * made inside the window schedules one trailing run so the final state is never
 * missed. Unlike a debounce, a continuous stream of events cannot postpone the
 * run forever (the old topology debounce reset on every pod event, so on a busy
 * cluster it either never fired or, combined with a second 200ms flush, fired
 * constantly — FE-1).
 */
export interface Throttled {
  (): void;
  cancel(): void;
}

export function throttleLeadingTrailing(fn: () => void, waitMs: number, now: () => number = Date.now): Throttled {
  let last = Number.NEGATIVE_INFINITY;
  let timer: ReturnType<typeof setTimeout> | null = null;

  const run = () => {
    last = now();
    timer = null;
    fn();
  };

  const throttled = (() => {
    if (timer) return; // trailing run already scheduled
    const elapsed = now() - last;
    if (elapsed >= waitMs) {
      run();
    } else {
      timer = setTimeout(run, waitMs - elapsed);
    }
  }) as Throttled;

  throttled.cancel = () => {
    if (timer) clearTimeout(timer);
    timer = null;
  };
  return throttled;
}
