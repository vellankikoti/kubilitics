/**
 * DaemonSets cards: Fully + Partially + Not Ready must add up to Total, and each
 * card's number must equal the rows its click shows (a DaemonSet with 0 ready
 * pods used to appear in no card).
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


function ds(name: string, desired: number, ready: number, updated = desired) {
  return {
    apiVersion: 'apps/v1', kind: 'DaemonSet',
    metadata: { name, namespace: 'default', uid: `uid-${name}`, creationTimestamp: new Date().toISOString() },
    spec: { selector: { matchLabels: { app: name } }, template: { spec: { containers: [{ name: 'c', image: 'x' }] } } },
    status: { desiredNumberScheduled: desired, currentNumberScheduled: desired, numberReady: ready, numberAvailable: ready, updatedNumberScheduled: updated },
  };
}
// 2 fully deployed, 1 partial, 1 with no ready pods, 1 mid-rollout (healthy but not fully updated)
const items = [ds('full-a', 3, 3), ds('full-b', 3, 3), ds('partial', 3, 1), ds('none-ready', 3, 0), ds('rolling', 3, 3, 1)];
export const mockListResources = vi.fn(async () => ({ items, metadata: { total: items.length } }));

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
  }));

let Page: React.ComponentType;
function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  return render(
    <QueryClientProvider client={qc}>
      <TooltipProvider><MemoryRouter initialEntries={['/daemonsets']}><Page /></MemoryRouter></TooltipProvider>
    </QueryClientProvider>
  );
}
const card = (label: RegExp) => screen.findByRole('button', { name: label });
const cardValue = (el: HTMLElement) => el.textContent?.match(/\d+/)?.[0];

beforeEach(async () => { vi.clearAllMocks(); Page = (await import('./DaemonSets')).default; });
afterEach(() => { cleanup(); document.body.innerHTML = ''; });

describe('DaemonSets cards', () => {
  it('Fully + Partially + Not Ready add up to Total', async () => {
    renderPage();
    await screen.findByText('full-a');
    const [total, full, partial, notReady] = await Promise.all([card(/^total/i), card(/fully deployed/i), card(/partially deployed/i), card(/not ready/i)]);
    await vi.waitFor(() => expect(cardValue(total)).toBe('5'));
    expect(Number(cardValue(full)) + Number(cardValue(partial)) + Number(cardValue(notReady))).toBe(5);
    expect([cardValue(full), cardValue(partial), cardValue(notReady)]).toEqual(['3', '1', '1']);
  });

  it('Not Ready card shows exactly the DaemonSet with no ready pods', async () => {
    renderPage();
    await screen.findByText('full-a');
    fireEvent.click(await card(/not ready/i));
    await vi.waitFor(() => {
      expect(screen.getByText('none-ready')).toBeInTheDocument();
      expect(screen.queryByText('full-a')).not.toBeInTheDocument();
      expect(screen.queryByText('partial')).not.toBeInTheDocument();
    });
  });

  it('Updating card is clickable and shows only the rolling DaemonSet', async () => {
    renderPage();
    await screen.findByText('full-a');
    const updating = await card(/^updating/i);
    expect(cardValue(updating)).toBe('1');
    fireEvent.click(updating);
    await vi.waitFor(() => {
      expect(screen.getByText('rolling')).toBeInTheDocument();
      expect(screen.queryByText('full-a')).not.toBeInTheDocument();
    });
  });
});
