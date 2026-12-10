/**
 * Services list: the "Unhealthy Endpoints" card was a hardcoded 0 and the
 * Endpoints column cost one /endpoints request per visible row. Both now come
 * from one getServiceStats call; the card, the column and the filter agree.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, cleanup, fireEvent } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';
import React from 'react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { TooltipProvider } from '@/components/ui/tooltip';

vi.mock('framer-motion', () => ({
  AnimatePresence: ({ children }: { children?: React.ReactNode }) => <>{children}</>,
  motion: new Proxy({}, {
    get: (_target, prop) => {
      return React.forwardRef((props: Record<string, unknown>, ref: React.Ref<HTMLElement>) => {
        const { variants, initial, animate, whileHover, whileTap, whileInView, exit, layout, layoutId, transition, ...rest } = props;
        const Tag = String(prop) as keyof JSX.IntrinsicElements;
        return React.createElement(Tag, { ...rest, ref });
      });
    },
  }),
  useReducedMotion: () => true,
  useMotionValue: (initial: number) => ({ get: () => initial, set: () => {} }),
  useTransform: () => ({ on: () => (() => {}) }),
  useAnimation: () => ({ start: vi.fn(), stop: vi.fn() }),
  useInView: () => true,
  animate: () => ({ stop: vi.fn() }),
}));

vi.mock('@/stores/backendConfigStore', () => ({
  useBackendConfigStore: (selector?: (s: Record<string, unknown>) => unknown) => {
    const state: Record<string, unknown> = {
      backendBaseUrl: 'http://localhost:8190',
      isBackendConfigured: () => true,
    };
    return selector ? selector(state) : state;
  },
  getEffectiveBackendBaseUrl: () => 'http://localhost:8190',
}));

vi.mock('@/stores/clusterPresenceStore', () => ({
  useActiveCluster: () => ({ id: 'test-cluster-id', name: 'test-cluster', serverUrl: 'https://test', provider: '' }),
  getActiveCluster: () => ({ id: 'test-cluster-id', name: 'test-cluster', serverUrl: 'https://test', provider: '' }),
}));

vi.mock('@/hooks/useActiveClusterId', () => ({
  useActiveClusterId: () => 'test-cluster-id',
}));

vi.mock('@/hooks/useConnectionStatus', () => ({
  useConnectionStatus: () => ({ isConnected: true }),
}));


function svc(name: string) {
  return {
    apiVersion: 'v1', kind: 'Service',
    metadata: { name, namespace: 'default', uid: `uid-${name}`, creationTimestamp: new Date().toISOString() },
    spec: { type: 'ClusterIP', clusterIP: '10.0.0.1', selector: { app: name }, ports: [{ port: 80, protocol: 'TCP' }] },
  };
}
const items = [svc('web'), svc('api'), svc('db')];
export const mockListResources = vi.fn(async () => ({ items, metadata: { total: items.length } }));
export const mockGetServiceStats = vi.fn(async () => ({
  endpoints: { 'default/web': { ready: 2, total: 2 }, 'default/api': { ready: 1, total: 2 }, 'default/db': { ready: 0, total: 0 } },
  unhealthy: ['default/api', 'default/db'],
}));
export const mockGetServiceEndpoints = vi.fn(async () => ({}));

class MockBackendApiError extends Error {
  status: number;
  constructor(message: string, status = 500) { super(message); this.status = status; }
}

vi.mock('@/services/backendApiClient', () => ({
  listResources: (...args: unknown[]) => (mockListResources as (...a: unknown[]) => unknown)(...args),
  getResource: vi.fn(async () => ({})),
  deleteResource: vi.fn(async () => ({ ok: true })),
  patchResource: vi.fn(async () => ({ ok: true })),
  applyManifest: vi.fn(async () => ({ ok: true })),
  getPodLogsUrl: vi.fn(() => 'http://localhost/logs'),
  CONFIRM_DESTRUCTIVE_HEADER: 'X-Confirm-Destructive',
  BackendApiError: MockBackendApiError,
  getServiceEndpoints: (...args: unknown[]) => (mockGetServiceEndpoints as (...a: unknown[]) => unknown)(...args),
  getServiceStats: (...args: unknown[]) => (mockGetServiceStats as (...a: unknown[]) => unknown)(...args),
}));

let ServicesPage: React.ComponentType;
function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider><MemoryRouter initialEntries={['/services']}><ServicesPage /></MemoryRouter></TooltipProvider>
    </QueryClientProvider>
  );
}

beforeEach(async () => {
  vi.clearAllMocks();
  mockListResources.mockImplementation(async () => ({ items, metadata: { total: items.length } }));
  ServicesPage = (await import('./Services')).default;
});
afterEach(() => { cleanup(); document.body.innerHTML = ''; });

describe('Services page — endpoint health from one stats call', () => {
  it('shows the real unhealthy count and filters rows when the card is clicked', async () => {
    renderPage();
    await screen.findByText('web');

    const card = await screen.findByRole('button', { name: /unhealthy endpoints/i });
    await vi.waitFor(() => expect(card.textContent).toContain('2'));

    fireEvent.click(card);
    await vi.waitFor(() => {
      expect(screen.queryByText('web')).not.toBeInTheDocument();
      expect(screen.getByText('api')).toBeInTheDocument();
      expect(screen.getByText('db')).toBeInTheDocument();
    });
  });

  it('renders ready/total from the stats response and makes no per-row endpoints requests', async () => {
    renderPage();
    const rowApi = (await screen.findByText('api')).closest('tr') as HTMLElement;
    await vi.waitFor(() => expect(rowApi.textContent).toContain('1/2'));
    expect(mockGetServiceEndpoints).not.toHaveBeenCalled();
    expect(mockGetServiceStats).toHaveBeenCalledTimes(1);
  });

  it('on a list past the full-set limit, cards show server-side counts and clicks filter on the server', async () => {
    const many = Array.from({ length: 5000 }, (_, n) => svc(`svc-${n}`));
    const facets = { all: 7200, clusterip: 7000, nodeport: 100, loadbalancer: 100, externalname: 0, unhealthyendpoints: 9 };
    // like the real backend: honour limit and facet, report the true total + facet counts
    mockListResources.mockImplementation((async (_b: string, _c: string, _k: string, p?: { limit?: number; facet?: string; facets?: boolean }) => ({
      items: many.slice(0, p?.limit ?? 10),
      metadata: { total: p?.facet ? facets[p.facet as keyof typeof facets] : 7200, ...(p?.facets ? { facets } : {}) },
    })) as never);
    renderPage();

    // re-query each time: the card node is replaced when the server counts arrive
    const unhealthy = () => screen.getByRole('button', { name: /unhealthy endpoints/i });
    await vi.waitFor(() => expect(unhealthy().textContent).toContain('9'), { timeout: 8000 });
    expect(screen.getByRole('button', { name: /total services/i }).textContent).toContain('7200');

    fireEvent.click(unhealthy());
    await vi.waitFor(() => {
      const calls = mockListResources.mock.calls as unknown as Array<[string, string, string, { facet?: string; facets?: boolean }?]>;
      expect(calls.some((c) => c[3]?.facet === 'unhealthyendpoints' && c[3]?.facets === true)).toBe(true);
    }, { timeout: 8000 });
  });

  it('below the limit it makes no facet requests (the browser holds the whole list)', async () => {
    renderPage();
    await screen.findByText('web');
    const calls = mockListResources.mock.calls as unknown as Array<[string, string, string, { facet?: string; facets?: boolean }?]>;
    expect(calls.every((c) => !c[3]?.facet && !c[3]?.facets)).toBe(true);
  });
});
