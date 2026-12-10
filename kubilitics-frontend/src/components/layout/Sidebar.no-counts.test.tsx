/**
 * The sidebar used to render a live count badge per resource kind and wrap the
 * whole nav in a "Cluster unreachable" banner, both driven by /summary polled
 * every 60s. On large clusters that summary is slow and flaky, so the nav —
 * the one thing that must always respond — flashed unreachable banners and
 * showed counts that disagreed with the list pages (e.g. 2437 vs 1947
 * ReplicaSets). Navigation must not depend on a cluster-wide aggregate:
 * list pages show their own accurate "Showing 1–10 of N".
 */
import React from 'react';
import { describe, it, expect, vi, beforeAll } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const useResourceCounts = vi.fn(() => {
  throw new Error('Sidebar must not subscribe to resource counts');
});
vi.mock('@/hooks/useResourceCounts', () => ({ useResourceCounts: () => useResourceCounts() }));
vi.mock('@/hooks/useMetalLBInstalled', () => ({ useMetalLBInstalled: () => ({ installed: false }) }));
vi.mock('@/hooks/useConnectionStatus', () => ({ useConnectionStatus: () => ({ isConnected: true }) }));
vi.mock('@/hooks/useHoverPrefetch', () => ({ useHoverPrefetch: () => ({ onMouseEnter: () => {}, onMouseLeave: () => {} }) }));

import { Sidebar } from './Sidebar';

beforeAll(() => {
  if (!window.matchMedia) {
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      value: (query: string) => ({
        matches: false, media: query, onchange: null,
        addListener: () => {}, removeListener: () => {},
        addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => true,
      }),
    });
  }
});

function renderSidebar() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/pods']}>
        <Sidebar />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Sidebar — navigation independent of cluster counts', () => {
  it('never subscribes to the resource-count summary', () => {
    expect(() => renderSidebar()).not.toThrow();
    expect(useResourceCounts).not.toHaveBeenCalled();
  });

  it('renders no unreachable banner around the nav', () => {
    renderSidebar();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('still renders the navigation links', () => {
    renderSidebar();
    expect(screen.getAllByText('Dashboard').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Pods').length).toBeGreaterThan(0);
  });

  it('renders no numeric count badges', () => {
    const { container } = renderSidebar();
    const badges = Array.from(container.querySelectorAll('span')).filter((s) => /^\d{1,6}$/.test((s.textContent ?? '').trim()));
    expect(badges).toHaveLength(0);
  });
});
