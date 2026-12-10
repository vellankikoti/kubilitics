/**
 * Regression: in a window 1024–1279px wide the sidebar must not ping-pong.
 *
 * useSidebarAutoCollapse collapses below 1280px. The sidebar's "expand on
 * section route" rule used a 1024px cutoff, so on /pods, /secrets, /topology…
 * the two rules fought forever → React "Maximum update depth exceeded" and a
 * blank "Page error" on every list page.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { useUIStore, useSidebarAutoCollapse, useExpandSidebarOnSectionRoute } from './uiStore';

function mockViewport(width: number) {
  window.matchMedia = vi.fn().mockImplementation((query: string) => {
    const m = /max-width:\s*(\d+)px/.exec(query);
    const matches = m ? width <= Number(m[1]) : false;
    return {
      matches, media: query, onchange: null,
      addEventListener: vi.fn(), removeEventListener: vi.fn(),
      addListener: vi.fn(), removeListener: vi.fn(), dispatchEvent: vi.fn(),
    };
  }) as unknown as typeof window.matchMedia;
}

const SECTION_ROUTES = ['/pods', '/secrets', '/topology'];

function useBoth(pathname: string) {
  useSidebarAutoCollapse();
  useExpandSidebarOnSectionRoute(pathname, SECTION_ROUTES);
}

describe('sidebar auto-collapse vs expand-on-section-route', () => {
  beforeEach(() => {
    localStorage.clear();
    useUIStore.setState({ isSidebarCollapsed: false, isAutoCollapsed: false });
  });

  it.each([1024, 1100, 1279])('is stable on a section route at %ipx (no update loop)', (w) => {
    mockViewport(w);
    const errors: unknown[] = [];
    const spy = vi.spyOn(console, 'error').mockImplementation((...a) => { errors.push(a); });
    expect(() => {
      renderHook(() => useBoth('/pods'));
      act(() => {});
    }).not.toThrow();
    spy.mockRestore();
    expect(errors.join(' ')).not.toMatch(/Maximum update depth/);
    expect(useUIStore.getState().isSidebarCollapsed).toBe(true);
  });

  it('still expands on a section route when the window is wide', () => {
    mockViewport(1600);
    useUIStore.setState({ isSidebarCollapsed: true, isAutoCollapsed: false });
    renderHook(() => useBoth('/pods'));
    expect(useUIStore.getState().isSidebarCollapsed).toBe(false);
  });
});
