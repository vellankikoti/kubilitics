import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { ClusterTable, groupRows, type ClusterRow, type ClusterTableProps } from './ClusterTable';

function row(over: Partial<ClusterRow> & { name: string }): ClusterRow {
  return {
    key: `${over.name}|https://${over.name}.example.com`,
    displayName: over.name,
    fullName: over.name,
    serverUrl: `https://${over.name}.example.com`,
    source: 'kubeconfig',
    isConnected: false,
    isFavorite: false,
    isHidden: false,
    canRemove: false,
    verdict: { state: 'ready', checked_at: '' },
    ...over,
  };
}

const ready = (name: string, extra: Partial<ClusterRow> = {}) =>
  row({ name, verdict: { state: 'ready', server_version: 'v1.34.9', latency_ms: 42, checked_at: '' }, ...extra });
const login = (name: string) =>
  row({ name, verdict: { state: 'login_required', reason: 'Login expired or missing — the cluster rejected the credentials', hint: `oc login https://${name}.example.com`, checked_at: '' } });
const down = (name: string) =>
  row({ name, verdict: { state: 'unreachable', reason: 'Connection refused', hint: 'Check VPN / network access', checked_at: '' } });
const checking = (name: string) => row({ name, verdict: { state: 'checking', checked_at: '' } });

function renderTable(rows: ClusterRow[], over: Partial<ClusterTableProps> = {}) {
  const props: ClusterTableProps = {
    rows,
    pendingKey: null,
    isChecking: false,
    onConnect: vi.fn(),
    onToggleFavorite: vi.fn(),
    onHide: vi.fn(),
    onUnhide: vi.fn(),
    onRemove: vi.fn(),
    onRecheckAll: vi.fn(),
    ...over,
  };
  render(<ClusterTable {...props} />);
  return props;
}

describe('groupRows', () => {
  it('orders groups ready → attention → unreachable → checking and routes hidden rows aside', () => {
    const g = groupRows([down('d'), checking('c'), login('b'), ready('a'), ready('h', { isHidden: true })]);
    expect(g.ready.map((r) => r.fullName)).toEqual(['a']);
    expect(g.attention.map((r) => r.fullName)).toEqual(['b']);
    expect(g.unreachable.map((r) => r.fullName)).toEqual(['d']);
    expect(g.checking.map((r) => r.fullName)).toEqual(['c']);
    expect(g.hidden.map((r) => r.fullName)).toEqual(['h']);
  });

  it('puts the connected cluster first, then favorites, then alphabetical', () => {
    const g = groupRows([ready('zeta'), ready('alpha'), ready('mid', { isFavorite: true }), ready('active', { isConnected: true })]);
    expect(g.ready.map((r) => r.fullName)).toEqual(['active', 'mid', 'alpha', 'zeta']);
  });

  it('treats plugin and config failures as needing attention, and "unchecked" like checking', () => {
    const g = groupRows([
      row({ name: 'p', verdict: { state: 'plugin_missing', checked_at: '' } }),
      row({ name: 'i', verdict: { state: 'invalid_config', checked_at: '' } }),
      row({ name: 'u', verdict: { state: 'unchecked', checked_at: '' } }),
    ]);
    expect(g.attention.map((r) => r.fullName).sort()).toEqual(['i', 'p']);
    expect(g.checking.map((r) => r.fullName)).toEqual(['u']);
  });
});

describe('ClusterTable', () => {
  it('shows the summary line with counts', () => {
    renderTable([ready('a'), ready('b'), login('c'), login('d'), down('e')]);
    expect(screen.getByTestId('cluster-summary')).toHaveTextContent('2 ready · 2 need login · 1 unreachable');
  });

  it('a Ready row shows version, latency and an enabled Connect button that connects', () => {
    const props = renderTable([ready('prod')]);
    expect(screen.getByText('v1.34.9')).toBeInTheDocument();
    expect(screen.getByText(/42 ?ms/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^connect prod/i }));
    expect(props.onConnect).toHaveBeenCalledTimes(1);
    expect(vi.mocked(props.onConnect).mock.calls[0][0].fullName).toBe('prod');
  });

  it('a login-required row shows its reason and a copyable fix, has no Connect, and offers "Try anyway"', () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.assign(navigator, { clipboard: { writeText } });
    const props = renderTable([login('stage')]);
    expect(screen.getByText(/login expired or missing/i)).toBeInTheDocument();
    expect(screen.getByText('oc login https://stage.example.com')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^connect stage/i })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /copy fix command for stage/i }));
    expect(writeText).toHaveBeenCalledWith('oc login https://stage.example.com');
    fireEvent.click(screen.getByRole('button', { name: /try stage anyway/i }));
    expect(props.onConnect).toHaveBeenCalledTimes(1);
  });

  it('clicking a failed row body does NOT start a connection', () => {
    const props = renderTable([login('stage')]);
    fireEvent.click(screen.getByTestId('cluster-picker-card'));
    expect(props.onConnect).not.toHaveBeenCalled();
  });

  it('collapses the unreachable group behind a count, and expands on click', () => {
    renderTable([ready('a'), down('x'), down('y')]);
    expect(screen.queryByText('x')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /unreachable \(2\)/i }));
    expect(screen.getByText('x')).toBeInTheDocument();
    expect(screen.getByText('y')).toBeInTheDocument();
  });

  it('shows "Checking…" (never a red failure) for rows without a verdict yet', () => {
    renderTable([checking('slow')]);
    const r = screen.getByTestId('cluster-picker-card');
    expect(within(r).getByText(/checking/i)).toBeInTheDocument();
    expect(r).toHaveAttribute('data-verdict', 'checking');
  });

  it('hidden clusters live in a collapsed "Hidden" group and can be restored', () => {
    const props = renderTable([ready('a'), ready('old', { isHidden: true })]);
    expect(screen.queryByText('old')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /hidden \(1\)/i }));
    fireEvent.click(screen.getByRole('button', { name: /restore old/i }));
    expect(props.onUnhide).toHaveBeenCalledTimes(1);
  });

  it('every failure row has a visible Hide button; favorites toggle is always visible', () => {
    const props = renderTable([login('stage'), ready('prod')]);
    fireEvent.click(screen.getByRole('button', { name: /hide stage/i }));
    expect(props.onHide).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('button', { name: /pin prod/i }));
    expect(props.onToggleFavorite).toHaveBeenCalledTimes(1);
  });

  it('Recheck all calls the handler and reflects the in-progress state', () => {
    const props = renderTable([ready('a')], { isChecking: true });
    const btn = screen.getByRole('button', { name: /recheck all/i });
    expect(btn).toBeDisabled();
    expect(props.onRecheckAll).not.toHaveBeenCalled();
  });

  it('Recheck all is clickable when idle', () => {
    const props = renderTable([ready('a')]);
    fireEvent.click(screen.getByRole('button', { name: /recheck all/i }));
    expect(props.onRecheckAll).toHaveBeenCalledTimes(1);
  });

  it('keeps the full raw context name as a hover title on the friendly name', () => {
    renderTable([ready('raw-long-context-name', { displayName: 'friendly' })]);
    expect(screen.getByText('friendly')).toHaveAttribute('title', 'raw-long-context-name');
  });
});
