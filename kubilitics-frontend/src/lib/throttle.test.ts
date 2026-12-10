import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { throttleLeadingTrailing } from './throttle';

describe('throttleLeadingTrailing', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('fires immediately, then at most once per window, with a trailing run', () => {
    const fn = vi.fn();
    const t = throttleLeadingTrailing(fn, 1000, () => Date.now());
    t(); // leading
    expect(fn).toHaveBeenCalledTimes(1);
    for (let i = 0; i < 50; i++) { t(); vi.advanceTimersByTime(10); } // 500ms of events
    expect(fn).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(600);
    expect(fn).toHaveBeenCalledTimes(2); // trailing, not starved by continuous events
    vi.advanceTimersByTime(5000);
    expect(fn).toHaveBeenCalledTimes(2); // no event, no run
  });

  it('cancel drops a pending trailing run', () => {
    const fn = vi.fn();
    const t = throttleLeadingTrailing(fn, 1000, () => Date.now());
    t(); t();
    t.cancel();
    vi.advanceTimersByTime(2000);
    expect(fn).toHaveBeenCalledTimes(1);
  });
});
