/**
 * User-reported regression (2026-12-06): a Pods page showed "No Pods
 * found" — indistinguishable from "this cluster genuinely has zero
 * pods" — while the sidebar badge for the same cluster still showed a
 * real cached pod count, because the cluster's connection was still
 * being established (or had dropped) and this shared empty-state never
 * checked that. These tests prove it now defers to the same canonical
 * useClusterReachability signal every other part of the UI (sidebar,
 * health score, dashboard cards) already uses.
 */
import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import '@testing-library/jest-dom/vitest';
import { TableEmptyState } from './TableEmptyState';

const mockIsConnected = vi.fn(() => ({ isConnected: true }));
vi.mock('@/hooks/useConnectionStatus', () => ({
  useConnectionStatus: () => mockIsConnected(),
}));

vi.mock('@/hooks/useActiveClusterId', () => ({
  useActiveClusterId: () => 'test-cluster-id',
}));

const mockReachability = vi.fn(() => ({ status: 'connected' as const }));
vi.mock('@/hooks/useClusterReachability', () => ({
  useClusterReachability: () => mockReachability(),
}));

describe('TableEmptyState — reachability-aware messaging', () => {
  it('shows the real "no resources" message when connected and reachable', () => {
    mockIsConnected.mockReturnValue({ isConnected: true });
    mockReachability.mockReturnValue({ status: 'connected' as const });

    render(<TableEmptyState icon={<span />} title="No Pods found" />);

    expect(screen.getByText('No Pods found')).toBeInTheDocument();
    expect(screen.queryByText(/connecting to cluster/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/cluster unreachable/i)).not.toBeInTheDocument();
  });

  it('shows "No cluster connected" when nothing is connected at all (existing behavior preserved)', () => {
    mockIsConnected.mockReturnValue({ isConnected: false });

    render(<TableEmptyState icon={<span />} title="No Pods found" />);

    expect(screen.getByText('No cluster connected')).toBeInTheDocument();
    expect(screen.queryByText('No Pods found')).not.toBeInTheDocument();
  });

  it('shows a connecting state, not "No Pods found", while the cluster is still connecting', () => {
    mockIsConnected.mockReturnValue({ isConnected: true });
    mockReachability.mockReturnValue({ status: 'connecting' as const });

    render(<TableEmptyState icon={<span />} title="No Pods found" />);

    expect(screen.getByText(/connecting to cluster/i)).toBeInTheDocument();
    expect(screen.queryByText('No Pods found')).not.toBeInTheDocument();
  });

  it('shows an unreachable state, not "No Pods found", while the cluster cannot be reached', () => {
    mockIsConnected.mockReturnValue({ isConnected: true });
    mockReachability.mockReturnValue({
      status: 'unreachable',
      lastCheckedAt: '2026-12-06T00:00:00Z',
      lastSuccessAt: '2026-12-05T00:00:00Z',
      lastError: 'dial tcp: connection refused',
    });

    render(<TableEmptyState icon={<span />} title="No Pods found" />);

    expect(screen.getByText(/cluster unreachable/i)).toBeInTheDocument();
    expect(screen.queryByText('No Pods found')).not.toBeInTheDocument();
  });
});
