import { describe, it, expect } from 'vitest';
import { QueryClient } from '@tanstack/react-query';
import { clearClusterScopedQueries } from './clusterSwitch';

describe('clearClusterScopedQueries', () => {
  it('removes cluster-scoped roots including topology, keeps unrelated queries', () => {
    const qc = new QueryClient();
    qc.setQueryData(['k8s', 'a'], 1);
    qc.setQueryData(['backend', 'resources', 'c1'], 1);
    qc.setQueryData(['topology', 'c1', '', 0], 1);
    qc.setQueryData(['topology-diff', 'c1'], 1);
    qc.setQueryData(['ui-prefs'], 1);
    clearClusterScopedQueries(qc);
    expect(qc.getQueryData(['k8s', 'a'])).toBeUndefined();
    expect(qc.getQueryData(['backend', 'resources', 'c1'])).toBeUndefined();
    expect(qc.getQueryData(['topology', 'c1', '', 0])).toBeUndefined();
    expect(qc.getQueryData(['topology-diff', 'c1'])).toBeUndefined();
    expect(qc.getQueryData(['ui-prefs'])).toBe(1);
  });
});
