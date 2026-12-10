/**
 * cluster-connection-state plan, Task 6: Cluster Capacity must show the
 * same "Cluster unreachable" message as Cluster Health for the same
 * cluster — the exact contradiction reported (Health: "Grade A, 100%"
 * next to Capacity: "No clusters connected", for one unreachable cluster).
 */
import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';
import { TooltipProvider } from '@/components/ui/tooltip';

vi.mock('@/hooks/useActiveClusterId', () => ({
  useActiveClusterId: () => 'c1',
}));

const mockOverview = vi.fn();
vi.mock('@/hooks/useClusterOverview', () => ({
  useClusterOverview: () => mockOverview(),
}));

// The card must NOT use the per-node metrics fan-out (1 request per node every 30s —
// 32 requests on a 32-node cluster). Utilization comes from the single /overview call.
const mockClusterUtilization = vi.fn(() => { throw new Error('ClusterCapacity must not call useClusterUtilization'); });
vi.mock('@/hooks/useClusterUtilization', () => ({
  useClusterUtilization: () => mockClusterUtilization(),
}));

const mockK8sResourceList = vi.fn();
vi.mock('@/hooks/useKubernetes', () => ({
  useK8sResourceList: (...args: unknown[]) => mockK8sResourceList(...args),
}));

const mockReachability = vi.fn();
vi.mock('@/hooks/useClusterReachability', () => ({
  useClusterReachability: () => mockReachability(),
}));

import { ClusterCapacity } from './ClusterCapacity';

function setConnectedDefaults() {
  mockOverview.mockReturnValue({ data: undefined });
  mockK8sResourceList.mockReturnValue({ data: undefined, isLoading: false });
  mockReachability.mockReturnValue({ status: 'connected', lastCheckedAt: 't', lastSuccessAt: 't' });
}

describe('ClusterCapacity — reachability gate (cluster-connection-state)', () => {
  it('shows the same "Cluster unreachable" message as the Health card when reachability says unreachable', () => {
    setConnectedDefaults();
    mockReachability.mockReturnValue({
      status: 'unreachable', lastCheckedAt: '2026-10-12T00:10:00Z',
      lastSuccessAt: '2026-10-12T00:05:00Z', lastError: 'dial tcp: connection refused',
    });

    render(<TooltipProvider><ClusterCapacity /></TooltipProvider>);

    expect(screen.getByText(/cluster unreachable/i)).toBeInTheDocument();
    expect(screen.queryByText(/no clusters connected/i)).not.toBeInTheDocument();
  });

  it('does not show the unreachable message when the cluster status is simply unknown (not unreachable)', () => {
    setConnectedDefaults();
    mockReachability.mockReturnValue({ status: 'unknown' });

    render(<TooltipProvider><ClusterCapacity /></TooltipProvider>);

    expect(screen.queryByText(/cluster unreachable/i)).not.toBeInTheDocument();
  });

  // Final review, Important #4: Health and Capacity must agree on
  // 'connecting'/'unknown' too — previously Capacity could fall straight
  // to "No clusters connected" here while Health showed a transient
  // connecting state, recreating the original two-cards-disagree bug for
  // a different pair of states.
  it('shows a connecting indicator, not the generic empty state, while reachability is still being determined', () => {
    setConnectedDefaults();
    mockReachability.mockReturnValue({ status: 'connecting' });

    render(<TooltipProvider><ClusterCapacity /></TooltipProvider>);

    expect(screen.queryByText(/no clusters connected/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/cluster unreachable/i)).not.toBeInTheDocument();
  });

  // 2026-12-05: the regression this component actually shipped in
  // production despite the tests above — reachability says 'connected'
  // (the one signal every UI is supposed to gate on) and real node/pod
  // data exists, but the component used to fetch that data gated on a
  // SEPARATE, independently-computed signal (useConnectionStatus) instead
  // of `reachability` itself. The two can disagree for a render or two
  // around a reconnect, during which this component fell through to "No
  // clusters connected" while ClusterHealthWidget (which never depended on
  // that separate signal) kept showing a real score — the exact
  // contradiction from a user report with a live PAG-connected OpenShift
  // cluster. This test does NOT mock useConnectionStatus at all — the
  // component must not import it, let alone depend on it.
  it('renders real capacity data when reachability is connected, even though useConnectionStatus is never involved', () => {
    setConnectedDefaults();
    mockReachability.mockReturnValue({ status: 'connected', lastCheckedAt: 't', lastSuccessAt: 't' });
    mockK8sResourceList.mockImplementation((kind: string) => {
      if (kind === 'nodes') {
        return {
          data: { items: [{ status: { allocatable: { cpu: '2', memory: '4Gi', pods: '110' }, capacity: { pods: '110' } } }] },
          isLoading: false,
        };
      }
      if (kind === 'pods') {
        return { data: { items: [{ status: { phase: 'Running' }, spec: { containers: [] } }] }, isLoading: false };
      }
      return { data: undefined, isLoading: false };
    });

    render(<TooltipProvider><ClusterCapacity /></TooltipProvider>);

    expect(screen.queryByText(/no clusters connected/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/cluster unreachable/i)).not.toBeInTheDocument();
    expect(screen.getByText(/1 node/i)).toBeInTheDocument();
  });

  describe('utilization comes from the single /overview response (no per-node fan-out)', () => {
    const nodes = (memory: string) => ({
      data: { items: Array.from({ length: 4 }, () => ({ status: { allocatable: { cpu: '8', memory, pods: '110' }, capacity: { pods: '110' } } })) },
      isLoading: false,
    });
    const pods = { data: { items: [{ status: { phase: 'Running' }, spec: { containers: [] } }] }, isLoading: false };
    const arrange = (memory: string) => {
      setConnectedDefaults();
      mockOverview.mockReturnValue({ data: { utilization: { cpu_percent: 9, memory_percent: 25, cpu_cores: 3, memory_gib: 100 } } });
      mockK8sResourceList.mockImplementation((kind: string) => (kind === 'nodes' ? nodes(memory) : kind === 'pods' ? pods : { data: undefined, isLoading: false }));
    };

    it('shows the server-computed CPU and memory percentages and never calls the per-node hook', () => {
      arrange('100Gi');
      render(<TooltipProvider><ClusterCapacity /></TooltipProvider>);
      expect(mockClusterUtilization).not.toHaveBeenCalled();
      expect(screen.getByText(/25% actual usage/)).toBeInTheDocument();
      expect(screen.getByText(/9% actual usage/)).toBeInTheDocument();
    });

    it('still shows the backend-accurate memory % when the client cannot read node memory', () => {
      arrange('garbage'); // client-side total unknown -> must not blank the (correct) server percentage
      render(<TooltipProvider><ClusterCapacity /></TooltipProvider>);
      expect(screen.getByText(/25% actual usage/)).toBeInTheDocument();
      expect(screen.getByRole('status')).toHaveTextContent(/could not be read/i);
    });
  });
});
