import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useActiveCluster } from '@/stores/clusterPresenceStore';
import { useBackendConfigStore, getEffectiveBackendBaseUrl } from '@/stores/backendConfigStore';
import { useK8sResourceList } from './useKubernetes';
import { useClusterSummary } from './useClusterSummary';
import { useClusterOverview } from './useClusterOverview';
import { getEvents } from '@/services/backendApiClient';

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
import { useClusterReachability } from '@/hooks/useClusterReachability';
export interface HealthScore {
  score: number;
  grade: 'A' | 'B' | 'C' | 'D' | 'F';
  status: 'excellent' | 'healthy' | 'good' | 'fair' | 'degraded' | 'poor' | 'unhealthy' | 'critical';
  breakdown: {
    podHealth: number;
    nodeHealth: number;
    workloadHealth: number;
    stability: number;
    eventHealth: number;
  };
  details: string[];
  insight: string;
  /**
   * UX-1 (docs/PRODUCTION-HARDENING-ROADMAP.md, Phase 7): this hook
   * previously had no loading/error signal at all — it always returns a
   * concrete score (even a default "0, grade F, critical" before any
   * cluster is connected), so a consumer like ClusterHealthWidget couldn't
   * tell "genuinely unhealthy" apart from "no data has arrived yet," and
   * rendered the same alarming score either way. True only while every
   * viable data source (backend overview, or the direct-K8s pods/nodes
   * fallback) has no data yet.
   */
  isLoading: boolean;
  /** True only when every viable data source has failed outright — a
   * partial failure still yields a valid degraded-but-real score via the
   * existing overview→direct-K8s fallback chain, so that case is NOT an error. */
  isError: boolean;
  /**
   * True when the backend overview is still warming up (placeholder, not
   * ready) and this score was instead computed directly from the live pod and
   * node lists. A real number now beats an endless "Loading…" spinner; the UI
   * labels it as an estimate until the full health engine is ready.
   */
  isEstimate?: boolean;
}

function isNodeReady(node: { status?: { conditions?: Array<{ type: string; status: string }> } }): boolean {
  const conditions = node?.status?.conditions ?? [];
  const ready = conditions.find((c) => c.type === 'Ready');
  return ready?.status === 'True';
}

function getRestartCount(pod: { status?: { containerStatuses?: Array<{ restartCount?: number }> } }): number {
  const statuses = pod?.status?.containerStatuses ?? [];
  return statuses.reduce((sum, s) => sum + (s.restartCount ?? 0), 0);
}

export function useHealthScore(): HealthScore {
  const activeCluster = useActiveCluster();
  const storedUrl = useBackendConfigStore((s) => s.backendBaseUrl);
  const backendBaseUrl = getEffectiveBackendBaseUrl(storedUrl);
  const isBackendConfigured = useBackendConfigStore((s) => s.isBackendConfigured());
  const currentClusterId = useActiveClusterId();
  const clusterId = currentClusterId ?? undefined;
  // The ONE canonical "is this cluster reachable right now" signal — see
  // useClusterReachability.ts's own header comment. Gating on it here
  // (in addition to this hook's own overview/pods/nodes-derived signals)
  // is what stops the health score from disagreeing with
  // ClusterHealthWidget/ClusterCapacity, which already gate on it
  // directly: all three now trace back to the same underlying fact
  // instead of each deriving their own from a different endpoint.
  const canonicalReachability = useClusterReachability(clusterId);

  // Backend path: reuse cached summary + overview queries (no extra requests)
  const summaryQuery = useClusterSummary(clusterId);
  const overviewQuery = useClusterOverview(clusterId);

  // Events query: backend only
  const eventsQuery = useQuery({
    queryKey: ['backend', 'events', currentClusterId, 'health'],
    queryFn: () => getEvents(backendBaseUrl, currentClusterId!, { namespace: 'default', limit: 100 }),
    enabled: !!currentClusterId && isBackendConfigured,
    staleTime: 60_000,
  });

  // Pod + Node list: needed in ALL modes for restart counts, node readiness
  const podsEnabled = !!activeCluster || (isBackendConfigured && !!clusterId);
  const podsList = useK8sResourceList('pods', undefined, {
    enabled: podsEnabled,
    limit: 5000,
    staleTime: 30_000,
  });
  const nodesList = useK8sResourceList('nodes', undefined, {
    enabled: podsEnabled,
    limit: 5000, // one shared cached request with the capacity card and tiles
    staleTime: 60_000,
  });

  // `core` below falls back to direct pods/nodes/events computation whenever
  // the backend overview path isn't actually usable (not configured, or
  // configured but failed) — so isError must reflect whichever path is
  // actually in effect, not require every source to fail simultaneously.
  // The previous `&&`-of-three-sources formula, additionally gated behind
  // `isBackendConfigured`, meant isError could never be true in direct-K8s
  // mode no matter how badly podsList/nodesList failed — silently
  // rendering a perfect "Grade A" health score on a fully-failed fetch.
  const usingBackendHealthPath = isBackendConfigured && !!overviewQuery.data?.health;

  // User-reported regression (2026-12-06): a Dashboard showed "100, Grade A,
  // Good State" directly beside "0 nodes, 0 active pods" for the same
  // cluster. Root cause: the backend's overview response during its
  // informers' initial sync is a fixed placeholder (100/Grade A/healthy,
  // all-zero counts), not a computed result — `ready === false` marks it.
  // Checking `=== false` (not `!ready`) is deliberate: an older cached
  // response or a non-overview-backed path has `ready` as `undefined`,
  // which must NOT be treated the same as a confirmed "still warming up."
  const overviewNotReady = usingBackendHealthPath && overviewQuery.data?.ready === false;
  // While the overview warms up we already hold live pod + node lists (the
  // Capacity card renders from the same data). Use them rather than blocking
  // the headline card on a spinner for minutes on a large cluster.
  const directDataReady = !!podsList.data && !!nodesList.data;
  const estimateWhileWarming = overviewNotReady && directDataReady;
  // 'connecting'/'unknown' are legitimately "still figuring this out," not
  // an error — treat the same as loading. 'unreachable'/'error' are
  // handled by ClusterHealthWidget's own separate reachability gate
  // (unaffected by this hook's isLoading/isError); this hook only needs
  // to avoid presenting a confident score while reachability is still
  // being established.
  const canonicalNotYetConnected =
    canonicalReachability.status === 'connecting' || canonicalReachability.status === 'unknown';

  const isLoading = !!activeCluster
    && ((isBackendConfigured && overviewQuery.isLoading && !overviewQuery.data)
      && (podsList.isLoading && !podsList.data)
      && (nodesList.isLoading && !nodesList.data)
      || (overviewNotReady && !directDataReady)
      || canonicalNotYetConnected);
  const isError = !!activeCluster
    && (!usingBackendHealthPath || estimateWhileWarming)
    && (podsList.isError || nodesList.isError);

  const core = useMemo(() => {
    if (!activeCluster) {
      return {
        score: 0,
        grade: 'F',
        status: 'critical',
        breakdown: { podHealth: 0, nodeHealth: 0, workloadHealth: 0, stability: 0, eventHealth: 0 },
        details: ['No cluster connected'],
        insight: 'No cluster connected. Connect a cluster to begin monitoring.',
      };
    }

    if (isBackendConfigured && overviewQuery.data?.health && !estimateWhileWarming) {
      // Use backend's enterprise health scoring — already cached by Dashboard.
      // Gated on `overviewQuery.data?.health` (not just `.data`): a backend
      // overview response can be a real 200 that omits `health` (e.g. a
      // partial/degraded snapshot — the response body isn't schema-validated
      // on the way in), and `ClusterOverview.health` being typed required
      // doesn't make that true at runtime. Falling through to the direct-K8s
      // path below is the same honest-fallback behavior this hook already
      // uses when the backend path isn't usable at all.
      const ov = overviewQuery.data;
      const health = ov.health as unknown as {
        score: number;
        grade: HealthScore['grade'];
        status: HealthScore['status'];
        breakdown?: Record<string, number>;
        findings?: Array<{ message: string }>;
        insight?: string;
      };
      const bd = health.breakdown ?? {};
      return {
        score: health.score,
        grade: health.grade,
        status: health.status,
        breakdown: {
          podHealth: bd.pods ?? 100,
          nodeHealth: bd.nodes ?? 100,
          workloadHealth: bd.workloads ?? 100,
          stability: bd.stability ?? 100,
          eventHealth: bd.events ?? 100,
        },
        details: (health.findings ?? []).map((f) => f.message),
        insight: health.insight ?? 'No data available.',
      };
    }

    // Direct K8s fallback
    const items = podsList.data?.items ?? [];
    let podsRunning = 0;
    let podsPending = 0;
    let podsSucceeded = 0;
    let podsFailed = 0;
    let restartCount = 0;
    for (const pod of items) {
      const p = pod as { status?: { phase?: string; containerStatuses?: Array<{ restartCount?: number }> } };
      const phase = (p?.status?.phase ?? '').trim();
      if (phase === 'Running') podsRunning++;
      else if (phase === 'Pending') podsPending++;
      else if (phase === 'Succeeded') podsSucceeded++;
      else if (phase === 'Failed' || phase === 'Unknown') podsFailed++;
      restartCount += getRestartCount(p);
    }
    const totalPods = summaryQuery.data?.pod_count ?? items.length;

    const nodeItems = nodesList.data?.items ?? [];
    const totalNodes = summaryQuery.data?.node_count ?? nodeItems.length;
    const readyNodes = nodeItems.length === 0 ? (totalNodes > 0 ? totalNodes : 0) : nodeItems.filter((n) => isNodeReady(n as Parameters<typeof isNodeReady>[0])).length;
    const nodeHealthPct = totalNodes > 0 ? Math.round((readyNodes / totalNodes) * 100) : 100;

    const events = eventsQuery.data ?? [];
    let warningEvents = 0;
    let errorEvents = 0;
    for (const e of events) {
      const type = (e as { type?: string }).type ?? 'Normal';
      if (type === 'Warning') warningEvents++;
      else if (type !== 'Normal') errorEvents++;
    }

    const details: string[] = [];
    const podsHealthy = podsRunning + podsSucceeded;
    const podHealthRatio = totalPods > 0 ? (podsHealthy / totalPods) * 100 : 100;
    const pendingPenalty = totalPods > 0 && podsPending > 0 ? (podsPending / totalPods) * 20 : 0;
    const failedPenalty = totalPods > 0 && podsFailed > 0 ? (podsFailed / totalPods) * 50 : 0;
    const podHealth = Math.max(0, Math.min(100, podHealthRatio - pendingPenalty - failedPenalty));

    if (podsFailed > 0) details.push(`${podsFailed} pod(s) in failed state`);
    if (podsPending > 2) details.push(`${podsPending} pod(s) pending - possible resource constraints`);

    const nodeHealth = nodeHealthPct;
    if (totalNodes > 0 && nodeHealth < 100) details.push(`${100 - nodeHealth}% of nodes reporting issues`);

    let stability = 100;
    if (restartCount > 0) stability = Math.max(0, 100 - restartCount * 10);
    if (restartCount > 5) details.push(`High restart count: ${restartCount} restarts across pods`);

    let eventHealth = 100;
    eventHealth -= warningEvents * 2;
    eventHealth -= errorEvents * 10;
    eventHealth = Math.max(0, eventHealth);
    if (errorEvents > 0) details.push(`${errorEvents} error event(s) detected`);
    if (warningEvents > 3) details.push(`${warningEvents} warning events in cluster`);

    const score = Math.round(podHealth * 0.4 + nodeHealth * 0.3 + stability * 0.2 + eventHealth * 0.1);

    let grade: HealthScore['grade'];
    let status: HealthScore['status'];
    // Grade boundaries aligned with backend scorer (healthscore/scorer.go gradeFromScore)
    if (score >= 90) { grade = 'A'; status = 'excellent'; if (details.length === 0) details.push('All systems operating normally'); }
    else if (score >= 75) { grade = 'B'; status = 'good'; }
    else if (score >= 60) { grade = 'C'; status = 'fair'; }
    else if (score >= 40) { grade = 'D'; status = 'poor'; }
    else { grade = 'F'; status = 'critical'; }

    const insight = score >= 90
      ? (details.length > 0 ? details[0] : 'All systems operating normally. No issues detected.')
      : score >= 80
        ? (details.length > 0 ? details.join('. ') + '.' : 'Cluster is healthy with minor items to monitor.')
        : score >= 70
          ? (details.length > 0 ? details.slice(0, 2).join('. ') + '. Investigate before these escalate.' : 'Some components need attention.')
          : (details.length > 0 ? details.slice(0, 2).join('. ') + '. Immediate action recommended.' : 'Cluster health is degraded. Investigate immediately.');

    return {
      score,
      grade,
      status,
      breakdown: {
        podHealth: Math.round(podHealth),
        nodeHealth: Math.round(nodeHealth),
        workloadHealth: 100, // Direct K8s mode lacks deployment availability data; always 100 as acceptable fallback
        stability: Math.round(stability),
        eventHealth: Math.round(eventHealth),
      },
      details,
      insight,
    };
  }, [
    activeCluster,
    isBackendConfigured,
    overviewQuery.data,
    summaryQuery.data,
    podsList.data?.items,
    nodesList.data?.items,
    eventsQuery.data,
    estimateWhileWarming,
  ]);

  return { ...core, isLoading, isError, isEstimate: estimateWhileWarming };
}
