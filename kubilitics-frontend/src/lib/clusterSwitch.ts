import type { QueryClient } from '@tanstack/react-query';

/** Query-key roots that hold per-cluster data. */
const CLUSTER_SCOPED_ROOTS = ['k8s', 'backend', 'topology', 'topology-diff'] as const;

/**
 * Drops everything cached for the previous cluster (FE-7).
 *
 * cancelQueries comes first: removing a query that has a fetch in flight does
 * not abort it, and when the old cluster's topology (up to 35s) resolved after
 * the switch it could repaint the new cluster's graph with the old data.
 * `topology` and `topology-diff` were previously never cleared at all.
 */
export function clearClusterScopedQueries(queryClient: QueryClient): void {
  for (const root of CLUSTER_SCOPED_ROOTS) {
    void queryClient.cancelQueries({ queryKey: [root] });
    queryClient.removeQueries({ queryKey: [root] });
  }
}
