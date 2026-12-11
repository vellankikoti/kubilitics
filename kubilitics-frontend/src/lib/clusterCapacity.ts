/**
 * Cluster capacity aggregation with explicit "incomplete" tracking.
 *
 * Before this, ClusterCapacity and useClusterUtilization each summed node
 * allocatable with `parse(x) ?? 0`, so a node whose quantity could not be read
 * contributed 0 and the total silently shrank. On a real 32-node cluster that
 * produced "114.4 GiB reserved / 111.2 GiB total — 100%" where the true figure
 * was ~25%. Aggregations here report how many nodes could NOT be read so the UI
 * can show "unknown" instead of a confidently wrong percentage.
 */
import { parseK8sCpuToMillicores, parseK8sQuantityToBytes } from '@/lib/k8sQuantity';

export interface NodeLike {
  status?: { capacity?: Record<string, string>; allocatable?: Record<string, string> };
}

export interface NodeCapacityTotals {
  nodeCount: number;
  cpuMillis: number;
  /** Sum of node ALLOCATABLE memory (what pods can actually use). */
  memBytes: number;
  /**
   * Sum of node CAPACITY memory (total installed, before kubelet/system
   * reservations). Other tools (Headlamp, `kubectl describe node` Capacity)
   * report this figure, so surfacing both explains why totals differ.
   */
  memCapacityBytes: number;
  /** Nodes whose allocatable (and capacity fallback) CPU could not be parsed. */
  nodesMissingCpu: number;
  /** Nodes whose allocatable (and capacity fallback) memory could not be parsed. */
  nodesMissingMem: number;
  /** Up to 5 raw offending memory strings, for diagnostics. */
  badMemSamples: string[];
}

export function sumNodeCapacity(nodes: readonly NodeLike[]): NodeCapacityTotals {
  const t: NodeCapacityTotals = {
    nodeCount: nodes.length,
    cpuMillis: 0,
    memBytes: 0,
    memCapacityBytes: 0,
    nodesMissingCpu: 0,
    nodesMissingMem: 0,
    badMemSamples: [],
  };
  for (const n of nodes) {
    const alloc = n.status?.allocatable ?? {};
    const cap = n.status?.capacity ?? {};
    const cpu = parseK8sCpuToMillicores(alloc.cpu ?? cap.cpu ?? null);
    const mem = parseK8sQuantityToBytes(alloc.memory ?? cap.memory ?? null);
    if (cpu == null) t.nodesMissingCpu++;
    else t.cpuMillis += cpu;
    if (mem == null) {
      t.nodesMissingMem++;
      if (t.badMemSamples.length < 5) t.badMemSamples.push(String(alloc.memory ?? cap.memory));
    } else t.memBytes += mem;
    const capMem = parseK8sQuantityToBytes(cap.memory ?? null);
    // Capacity is never below allocatable; fall back to allocatable if unreadable.
    t.memCapacityBytes += capMem ?? mem ?? 0;
  }
  return t;
}

export interface PodLike {
  status?: { phase?: string };
  spec?: {
    containers?: Array<{ resources?: { requests?: Record<string, string> } }>;
  };
}

export interface PodRequestTotals {
  activePods: number;
  cpuMillis: number;
  memBytes: number;
  /** Container requests that were present but could not be parsed. */
  unparseableRequests: number;
}

/** Sums container requests of non-terminal pods (what the scheduler reserves). */
export function sumActivePodRequests(pods: readonly PodLike[]): PodRequestTotals {
  const t: PodRequestTotals = { activePods: 0, cpuMillis: 0, memBytes: 0, unparseableRequests: 0 };
  for (const p of pods) {
    const ph = (p.status?.phase ?? '').toLowerCase();
    if (ph === 'succeeded' || ph === 'failed') continue;
    t.activePods++;
    for (const c of p.spec?.containers ?? []) {
      const req = c.resources?.requests;
      if (!req) continue;
      if (req.cpu != null) {
        const v = parseK8sCpuToMillicores(req.cpu);
        if (v == null) t.unparseableRequests++;
        else t.cpuMillis += v;
      }
      if (req.memory != null) {
        const v = parseK8sQuantityToBytes(req.memory);
        if (v == null) t.unparseableRequests++;
        else t.memBytes += v;
      }
    }
  }
  return t;
}
