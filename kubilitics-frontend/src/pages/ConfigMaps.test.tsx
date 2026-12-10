/**
 * Core-layer scale-robustness follow-up (2026-12-05): ConfigMaps' stat
 * tiles (Total/In Use/Unused/Large) used to come from fetching every
 * ConfigMap client-side, plus one consumers HTTP call per ConfigMap
 * hardcoded to the first 100 — silently wrong on any cluster with more
 * ConfigMaps than that. Both are now replaced by a single backend
 * aggregate, getConfigMapStats. This test proves the page actually calls
 * that aggregate and renders its numbers, rather than recomputing stats
 * from the full list.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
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

function makeConfigMap(name: string) {
  return {
    apiVersion: 'v1',
    kind: 'ConfigMap',
    metadata: { name, namespace: 'default', uid: `uid-${name}`, creationTimestamp: new Date().toISOString() },
    data: { k: 'v' },
  };
}
const sampleConfigMaps = [makeConfigMap('cm-a'), makeConfigMap('cm-b')];

export const mockListResources = vi.fn(async () => ({
  items: sampleConfigMaps,
  metadata: { total: sampleConfigMaps.length },
}));
// The real bug this test exists to catch: if ConfigMaps.tsx regresses to
// computing its stat tiles from the full item list again, Total would
// read 2 (sampleConfigMaps.length) instead of the aggregate's 150.
export const mockGetConfigMapStats = vi.fn(async () => ({
  total: 150, large: 3, withBinary: 2, immutable: 15, inUse: 75, unused: 75,
}));
export const mockGetConfigMapConsumers = vi.fn(async () => ({
  pods: [], deployments: [], statefulSets: [], daemonSets: [], jobs: [], cronJobs: [],
}));

class MockBackendApiError extends Error {
  status: number;
  constructor(message: string, status = 500) {
    super(message);
    this.status = status;
  }
}

vi.mock('@/services/backendApiClient', () => ({
  listResources: (...args: unknown[]) => mockListResources(...args),
  getResource: vi.fn(async () => ({})),
  deleteResource: vi.fn(async () => ({ ok: true })),
  patchResource: vi.fn(async () => ({ ok: true })),
  applyManifest: vi.fn(async () => ({ ok: true })),
  getPodLogsUrl: vi.fn(() => 'http://localhost/logs'),
  getCronJobJobs: vi.fn(async () => ({ items: [] })),
  CONFIRM_DESTRUCTIVE_HEADER: 'X-Confirm-Destructive',
  BackendApiError: MockBackendApiError,
  getConfigMapConsumers: (...args: unknown[]) => mockGetConfigMapConsumers(...args),
  getConfigMapStats: (...args: unknown[]) => mockGetConfigMapStats(...args),
}));

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0 },
      mutations: { retry: false },
    },
  });
}

function renderConfigMaps() {
  const queryClient = createQueryClient();
  return render(
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <MemoryRouter initialEntries={['/configmaps']}>
          <ConfigMapsPage />
        </MemoryRouter>
      </TooltipProvider>
    </QueryClientProvider>
  );
}

let ConfigMapsPage: React.ComponentType;

beforeEach(async () => {
  vi.clearAllMocks();
  mockListResources.mockImplementation(async () => ({ items: sampleConfigMaps, metadata: { total: sampleConfigMaps.length } }));
  mockGetConfigMapStats.mockImplementation(async () => ({ total: 150, large: 3, withBinary: 2, immutable: 15, inUse: 75, unused: 75 }));
  mockGetConfigMapConsumers.mockImplementation(async () => ({ pods: [], deployments: [], statefulSets: [], daemonSets: [], jobs: [], cronJobs: [] }));
  ConfigMapsPage = (await import('./ConfigMaps')).default;
});

afterEach(() => {
  cleanup();
  document.body.innerHTML = '';
});

describe('ConfigMaps page — stat tiles sourced from the backend aggregate', () => {
  it('calls getConfigMapStats and renders its numbers, not a client-recomputed count', async () => {
    renderConfigMaps();

    await screen.findByText('cm-a');

    expect(mockGetConfigMapStats).toHaveBeenCalled();
    // 150 (aggregate's Total) must win over 2 (sampleConfigMaps.length) —
    // proves the stat tile is NOT derived from the row-level fetch.
    expect(await screen.findByText('150')).toBeInTheDocument();
    expect(screen.getAllByText('75')).toHaveLength(2); // inUse and unused tiles
  });

  it('does not undercount In Use past the old 100-item cap', async () => {
    mockGetConfigMapStats.mockImplementation(async () => ({
      total: 150, large: 0, withBinary: 0, immutable: 0, inUse: 149, unused: 1,
    }));
    renderConfigMaps();

    await screen.findByText('cm-a');

    // The old per-item-consumers-capped-at-100 approach could never report
    // more than 100 as "in use" — 149 proves the aggregate path, not that
    // legacy cap, is what's rendering.
    expect(await screen.findByText('149')).toBeInTheDocument();
  });

  it('makes zero per-row consumers requests and takes per-row usage from usedBy', async () => {
    mockGetConfigMapStats.mockImplementation(async () => ({
      total: 2, large: 0, withBinary: 0, immutable: 0, inUse: 1, unused: 1,
      usedBy: { 'default/cm-a': 7 },
    }));
    renderConfigMaps();

    const rowA = (await screen.findByText('cm-a')).closest('tr') as HTMLElement;
    const rowB = screen.getByText('cm-b').closest('tr') as HTMLElement;
    // cm-a is referenced by 7 pods, cm-b by none.
    await vi.waitFor(() => expect(rowA.textContent).toContain('7'));
    expect(rowB.textContent).not.toContain('7');
    // The N+1 fan-out is gone: one stats request replaces a consumers call per row.
    expect(mockGetConfigMapConsumers).not.toHaveBeenCalled();
  });
});
