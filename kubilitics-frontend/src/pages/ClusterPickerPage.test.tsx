import { describe, it, expect, beforeEach, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';

// A single stable mock for useNavigate — declared BEFORE the import chain that
// evaluates the page, so react-router-dom is hoisted with this replacement.
const navigateMock = vi.fn();
vi.mock('react-router-dom', async (orig) => {
  const actual = await orig<typeof import('react-router-dom')>();
  return { ...actual, useNavigate: () => navigateMock };
});

const { removeKubeconfigContextMock, isTauriState } = vi.hoisted(() => ({
  removeKubeconfigContextMock: vi.fn(),
  isTauriState: { value: false },
}));
vi.mock('@/services/api/clusters', async (orig) => {
  const actual = await orig<typeof import('@/services/api/clusters')>();
  return {
    ...actual,
    addCluster: vi.fn(),
    addClusterWithUpload: vi.fn(),
    removeKubeconfigContext: removeKubeconfigContextMock,
  };
});
vi.mock('@/lib/tauri', () => ({ isTauri: () => isTauriState.value }));
// The page polls /api/v1/preflight; keep tests off the network. Individual
// tests that care about verdicts set the store directly.
vi.mock('@/services/api/preflight', () => ({
  fetchPreflight: vi.fn().mockResolvedValue({ results: {}, in_flight: 0 }),
  recheckPreflight: vi.fn().mockResolvedValue(undefined),
}));

import { ClusterPickerPage } from './ClusterPickerPage';
import {
  useClusterPresenceStore,
  __resetForTest,
} from '@/stores/clusterPresenceStore';

/** Unreachable clusters live in a collapsed group by design — open it. */
function openUnreachable() {
  fireEvent.click(screen.getByRole('button', { name: /^unreachable \(\d+\)/i }));
}

function renderPicker() {
  return render(
    <MemoryRouter>
      <ClusterPickerPage />
    </MemoryRouter>,
  );
}

describe('ClusterPickerPage', () => {
  beforeEach(() => {
    __resetForTest();
    navigateMock.mockReset();
    removeKubeconfigContextMock.mockReset();
    isTauriState.value = false;
  });

  it('renders one card per available cluster', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'prod', serverUrl: 'https://p.example' }, source: 'kubeconfig' },
        { identity: { name: 'dev', serverUrl: 'https://d.example' }, source: 'kubeconfig' },
      ],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.getByText('prod')).toBeInTheDocument();
    expect(screen.getByText('dev')).toBeInTheDocument();
  });

  it('shows a friendly name for an IBM Cloud/OpenShift PAG-endpoint context name, with the full raw name as a hover tooltip', () => {
    const raw =
      '1457a9b2-d5ff-4df2-8643-b1976d4fe80e-1.us-south.pag.appdomain.cloud--prod-au-syd-ocp--cvcjjoos0en7jeeark50';
    useClusterPresenceStore.setState({
      discovered: [{ identity: { name: raw, serverUrl: 'https://c107-e.us-south.containers.cloud.ibm.com:32337' }, source: 'kubeconfig' }],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    const friendly = screen.getByText('prod-au-syd-ocp · cvcjjoos0en7jeeark50');
    expect(friendly).toBeInTheDocument();
    expect(friendly).toHaveAttribute('title', raw);
    // The raw noisy context name is no longer the visible heading text.
    expect(screen.queryByText(raw)).not.toBeInTheDocument();
  });

  it('clicking a registered+connected cluster sets active identity and navigates to /dashboard', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'prod', serverUrl: 'https://p.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'prod', serverUrl: 'https://p.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: true,
          session_id: 'prod-uuid',
        },
      ],
      connected: [
        {
          identity: { name: 'prod', serverUrl: 'https://p.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: true,
          session_id: 'prod-uuid',
          connected_at: '2026-01-01T00:00:00Z',
        },
      ],
      isReady: true,
    });
    renderPicker();
    fireEvent.click(screen.getByRole('button', { name: /^connect prod/i }));
    expect(useClusterPresenceStore.getState().activeLogicalIdentity?.name).toBe(
      'prod',
    );
    expect(navigateMock).toHaveBeenCalledWith('/dashboard');
  });

  it('search filter narrows visible cards by name', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'prod-us', serverUrl: 'https://p.example' }, source: 'kubeconfig' },
        { identity: { name: 'staging', serverUrl: 'https://s.example' }, source: 'kubeconfig' },
      ],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    fireEvent.change(screen.getByPlaceholderText(/search/i), {
      target: { value: 'prod' },
    });
    expect(screen.getByText('prod-us')).toBeInTheDocument();
    expect(screen.queryByText('staging')).toBeNull();
  });

  it('search filter matches on server URL', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'one', serverUrl: 'https://alpha.example' }, source: 'kubeconfig' },
        { identity: { name: 'two', serverUrl: 'https://beta.example' }, source: 'kubeconfig' },
      ],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    fireEvent.change(screen.getByPlaceholderText(/search/i), {
      target: { value: 'beta' },
    });
    expect(screen.getByText('two')).toBeInTheDocument();
    expect(screen.queryByText('one')).toBeNull();
  });

  it('merges discovered + registered and reflects reachability from registered', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'prod', serverUrl: 'https://p.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'prod', serverUrl: 'https://p.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: true,
          // A real confirmed-reachable cluster always has last_checked_at
          // set (the backend only reports reachable:true after a
          // completed check) — see "shows a checking state... when
          // reachable=true but no check has completed yet" for the
          // genuinely-pending case, which is a distinct state.
          last_checked_at: '2026-01-01T00:00:05Z',
          session_id: 'uuid-prod',
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    // Only one card (deduped by logical identity)
    expect(screen.getAllByText('prod')).toHaveLength(1);
    // Reachability dot's title appears. NOTE: getByTitle, not getByLabelText —
    // the dot has no aria-label, only a `title` attribute, which
    // getByLabelText does not match at all (it was silently failing this
    // assertion's intent some of the time, which is why this test was
    // flaky — see docs/ai/KNOWN-ISSUES.md).
    expect(screen.getByTitle(/^ready/i)).toBeInTheDocument();
  });

  it('shows a checking state, not unreachable, when reachable=false with no check yet', () => {
    // The backend's Reachable flag fails closed (false) both for a genuinely
    // failed health check AND for a cluster that has never been checked yet
    // (fresh registration, or the brief window right after backend startup
    // before reconnects complete). last_checked_at is the signal that tells
    // these apart — empty means "never checked." Collapsing both to a solid
    // red "Unreachable" dot creates a false alarm on every fresh connect.
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'fresh', serverUrl: 'https://fresh.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'fresh', serverUrl: 'https://fresh.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: false,
          session_id: 'uuid-fresh',
          // last_checked_at intentionally omitted — never checked yet.
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.getByTitle(/checking/i)).toBeInTheDocument();
    expect(screen.queryByTitle(/^unreachable/i)).toBeNull();
  });

  // Final review, Important #5: the Picker's own reachability derivation
  // must agree with useClusterReachability's precedence (last_checked_at
  // empty always means "not yet confirmed," checked before reachable) —
  // previously reachable:true with no last_checked_at (the Picker's own
  // handlePick sets this optimistically right after a successful add)
  // showed as confidently "Reachable" here while the Dashboard's hook
  // would call the identical data 'connecting'.
  it('shows a checking state (not reachable) when reachable=true but no check has completed yet', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'optimistic', serverUrl: 'https://optimistic.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'optimistic', serverUrl: 'https://optimistic.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: true,
          session_id: 'uuid-optimistic',
          // last_checked_at intentionally omitted.
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.getByTitle(/checking/i)).toBeInTheDocument();
    expect(screen.queryByTitle(/^reachable/i)).toBeNull();
  });

  it('shows unreachable (not checking) once a real check has actually failed', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'down', serverUrl: 'https://down.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'down', serverUrl: 'https://down.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: false,
          session_id: 'uuid-down',
          last_checked_at: '2026-01-01T00:00:05Z',
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    openUnreachable();
    expect(screen.getByTitle(/^unreachable/i)).toBeInTheDocument();
  });

  it('renders an empty-state message when no clusters are available', () => {
    useClusterPresenceStore.setState({
      discovered: [],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.getByText(/no clusters/i)).toBeInTheDocument();
  });

  it('orders connected clusters before non-connected, then alphabetical', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'zebra', serverUrl: 'https://z.example' }, source: 'kubeconfig' },
        { identity: { name: 'alpha', serverUrl: 'https://a.example' }, source: 'kubeconfig' },
        { identity: { name: 'bravo', serverUrl: 'https://b.example' }, source: 'kubeconfig' },
      ],
      registered: [],
      connected: [
        {
          identity: { name: 'zebra', serverUrl: 'https://z.example' },
          source: 'kubeconfig',
          registered_at: '',
          reachable: true,
          connected_at: '2026-04-24T00:00:00Z',
          session_id: 'uuid-zebra',
        },
      ],
      isReady: true,
    });
    renderPicker();
    const cards = screen.getAllByTestId('cluster-picker-card');
    // Connected cluster 'zebra' first, then alphabetical 'alpha', 'bravo'.
    expect(cards[0]).toHaveTextContent('zebra');
    expect(cards[1]).toHaveTextContent('alpha');
    expect(cards[2]).toHaveTextContent('bravo');
  });

  it('empty state shows the detected-nothing message', () => {
    // Zero-cluster case is owned by the picker (the old WelcomePage was
    // deleted). NOTE: the component's actual copy is "No clusters detected"
    // — this assertion previously said "found," which never matched
    // anything and made this test deterministically fail (not flaky — see
    // docs/ai/KNOWN-ISSUES.md, which had mis-filed it alongside a
    // genuinely flaky test).
    useClusterPresenceStore.setState({
      discovered: [],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.getByText(/no clusters detected/i)).toBeInTheDocument();
  });

  // This test previously also asserted an "Add a cluster" trigger inside the
  // empty state opens a dialog in place (`cluster-picker-add-cluster-empty` +
  // `role="dialog"`). Neither exists in the current two-pane layout — the
  // empty state is just the detected-nothing message above, and adding a
  // cluster happens via the always-visible right-pane upload/paste panel,
  // not a dialog. Whether an empty-state shortcut button should exist is a
  // product decision, not a test-hygiene fix — skipped rather than deleted
  // or guessed at, so the gap stays visible instead of silently vanishing.
  it.skip('empty state exposes an Add-a-cluster trigger that opens a dialog (feature does not currently exist)', () => {
    useClusterPresenceStore.setState({
      discovered: [],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId('cluster-picker-add-cluster-empty'));
    expect(screen.getByRole('dialog')).toBeInTheDocument();
  });

  // cluster-connection-state plan, Task 8: the reachability dot's status
  // was previously only visible on hover (title attribute) — the user's
  // reported confusion included "even if cluster not connected it says
  // healthy", traced partly to status only being discoverable by hovering
  // a tiny dot. It must now also be plain, always-visible text.
  it('shows the reachability status as always-visible text, not just a hover tooltip', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'down', serverUrl: 'https://down.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'down', serverUrl: 'https://down.example' },
          source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z',
          reachable: false,
          session_id: 'uuid-down',
          last_checked_at: '2026-01-01T00:00:05Z',
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    // Visible DOM text content, not just an element's title attribute: the
    // summary line says it without any click, and the row pill says it too.
    expect(screen.getByTestId('cluster-summary')).toHaveTextContent('1 unreachable');
    openUnreachable();
    expect(screen.getByText('Unreachable')).toBeInTheDocument();
  });

  it('ranks reachable above checking above unreachable among non-connected clusters', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'down', serverUrl: 'https://down.example' }, source: 'kubeconfig' },
        { identity: { name: 'fresh', serverUrl: 'https://fresh.example' }, source: 'kubeconfig' },
        { identity: { name: 'up', serverUrl: 'https://up.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'down', serverUrl: 'https://down.example' }, source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z', reachable: false, session_id: 'uuid-down',
          last_checked_at: '2026-01-01T00:00:05Z',
        },
        {
          identity: { name: 'fresh', serverUrl: 'https://fresh.example' }, source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z', reachable: false, session_id: 'uuid-fresh',
          // never checked — 'checking'
        },
        {
          identity: { name: 'up', serverUrl: 'https://up.example' }, source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z', reachable: true, session_id: 'uuid-up',
          last_checked_at: '2026-01-01T00:00:05Z',
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    openUnreachable();
    const cards = screen.getAllByTestId('cluster-picker-card');
    expect(cards[0]).toHaveTextContent('up');
    expect(cards[1]).toHaveTextContent('fresh');
    expect(cards[2]).toHaveTextContent('down');
  });

  it('clicking an unreachable, previously-registered cluster retries the connection', async () => {
    const { addCluster } = await import('@/services/api/clusters');
    vi.mocked(addCluster).mockResolvedValue({
      id: 'uuid-down', name: 'down', context: 'down', status: 'connected',
      created_at: '2026-01-01T00:00:10Z', provider: undefined,
    } as Awaited<ReturnType<typeof addCluster>>);

    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'down', serverUrl: 'https://down.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'down', serverUrl: 'https://down.example' }, source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z', reachable: false, session_id: 'uuid-down',
          last_checked_at: '2026-01-01T00:00:05Z',
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();

    // A failed cluster is never connected by a stray click on its row; the
    // user retries deliberately with the visible "Try anyway" button.
    openUnreachable();
    fireEvent.click(screen.getByTestId('cluster-picker-card'));
    expect(addCluster).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: /try down anyway/i }));

    await vi.waitFor(() => expect(addCluster).toHaveBeenCalled());
  });

  // Final review, Important #6: the user's reported "Picker shows 4,
  // Fleet shows 3" was never a backend bug (fleet_presence_parity_test.go
  // in kubilitics-backend locks registered-cluster membership agreement)
  // — it's the Picker correctly showing a kubeconfig context Fleet
  // legitimately doesn't know about yet, because Fleet only lists
  // registered clusters and the Picker also surfaces discovered-but-
  // never-added ones. This test locks that explanation in so it can't
  // silently become an actual bug later.
  it('the Picker count intentionally includes discovered-but-not-registered entries (not a Fleet-count bug)', () => {
    useClusterPresenceStore.setState({
      discovered: [
        { identity: { name: 'added', serverUrl: 'https://added.example' }, source: 'kubeconfig' },
        { identity: { name: 'never-added', serverUrl: 'https://never-added.example' }, source: 'kubeconfig' },
      ],
      registered: [
        {
          identity: { name: 'added', serverUrl: 'https://added.example' }, source: 'kubeconfig',
          registered_at: '2026-01-01T00:00:00Z', reachable: true,
          last_checked_at: '2026-01-01T00:00:05Z', session_id: 'uuid-added',
        },
      ],
      connected: [],
      isReady: true,
    });
    renderPicker();
    // Both show — "never-added" would NOT appear in Fleet's response,
    // which only lists registered clusters (1, not 2).
    const cards = screen.getAllByTestId('cluster-picker-card');
    expect(cards).toHaveLength(2);
    expect(screen.getByText('added')).toBeInTheDocument();
    expect(screen.getByText('never-added')).toBeInTheDocument();
  });

  it('does not show a "remove from kubeconfig" affordance outside the desktop app', () => {
    isTauriState.value = false;
    useClusterPresenceStore.setState({
      discovered: [{
        identity: { name: 'dead-context', serverUrl: 'https://dead.example' },
        source: 'kubeconfig',
        kubeconfig_path: '/Users/koti/.kube/config',
      }],
      registered: [],
      connected: [],
      isReady: true,
    });
    renderPicker();
    expect(screen.queryByLabelText(/Remove dead-context from kubeconfig/)).not.toBeInTheDocument();
  });

  it('removing a discovered kubeconfig cluster: confirms, calls the API with the right path+context, and refreshes', async () => {
    isTauriState.value = true;
    useClusterPresenceStore.setState({
      discovered: [{
        identity: { name: 'dead-context', serverUrl: 'https://dead.example' },
        source: 'kubeconfig',
        kubeconfig_path: '/Users/koti/.kube/config',
      }],
      registered: [],
      connected: [],
      isReady: true,
    });
    removeKubeconfigContextMock.mockResolvedValue(undefined);
    renderPicker();

    fireEvent.click(screen.getByLabelText('Remove dead-context from kubeconfig'));
    expect(screen.getByText('Remove this cluster from your kubeconfig?')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Remove from kubeconfig' }));

    await vi.waitFor(() => {
      expect(removeKubeconfigContextMock).toHaveBeenCalledWith(
        expect.any(String),
        '/Users/koti/.kube/config',
        'dead-context',
      );
    });
  });

  it('never shows the remove affordance for the currently-connected cluster', () => {
    isTauriState.value = true;
    useClusterPresenceStore.setState({
      discovered: [{
        identity: { name: 'active-one', serverUrl: 'https://active.example' },
        source: 'kubeconfig',
        kubeconfig_path: '/Users/koti/.kube/config',
      }],
      registered: [{
        identity: { name: 'active-one', serverUrl: 'https://active.example' }, source: 'kubeconfig',
        registered_at: '2026-01-01T00:00:00Z', reachable: true,
        last_checked_at: '2026-01-01T00:00:05Z', session_id: 'uuid-active',
      }],
      connected: [{
        identity: { name: 'active-one', serverUrl: 'https://active.example' }, source: 'kubeconfig',
        registered_at: '2026-01-01T00:00:00Z', reachable: true,
        last_checked_at: '2026-01-01T00:00:05Z', session_id: 'uuid-active',
        connected_at: '2026-01-01T00:00:06Z',
      }],
      isReady: true,
    });
    renderPicker();
    expect(screen.queryByLabelText(/Remove active-one from kubeconfig/)).not.toBeInTheDocument();
  });
});
