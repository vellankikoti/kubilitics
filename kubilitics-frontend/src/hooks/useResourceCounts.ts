/**
 * Resource counts for the sidebar.
 *
 * Strategy (performance-first):
 * - When backend is configured: use the cluster summary endpoint (single request)
 *   for the key counts shown in the sidebar. This avoids 40+ list requests with limit:5000.
 * - When only direct K8s is connected (no backend): fall back to individual list
 *   queries, but only for the handful of resource types shown in the sidebar nav,
 *   and only with limit:100 (counts don't need full data).
 * - When disconnected: show zero counts.
 *
 * Resilience: the backend-summary path now runs through useResilientQuery so
 * the four-state model (healthy | backend-stale | session-cache-stale | no-data)
 * is shared with every other cluster-scoped hook.
 */
import { useBackendConfigStore, getEffectiveBackendBaseUrl } from '@/stores/backendConfigStore';
import { useParams } from 'react-router-dom';
import { useK8sResourceList, type KubernetesResource, type ResourceList, type ResourceType } from './useKubernetes';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { useActiveClusterId } from '@/hooks/useActiveClusterId';
import { useClusterReachability } from '@/hooks/useClusterReachability';
import { useProjectStore } from '@/stores/projectStore';
import { useResilientQuery } from './useResilientQuery';
import type { BackendClusterSummary } from '@/services/api/types';
import { useMemo, useRef } from 'react';

/**
 * Wraps useResilientQuery for the /summary endpoint so the hook's data
 * type is the familiar BackendClusterSummary and the URL plumbing
 * (baseUrl, path encoding, project scoping) lives in one place.
 */
function useResilientClusterSummary(clusterId: string | undefined) {
  const stored = useBackendConfigStore((s) => s.backendBaseUrl);
  const backendBaseUrl = getEffectiveBackendBaseUrl(stored);
  const isConfigured = useBackendConfigStore((s) => s.isBackendConfigured());

  const { projectId: projectIdFromRoute } = useParams<{ projectId?: string }>();
  const activeProjectId = useProjectStore((s) => s.activeProjectId);
  const projectId = projectIdFromRoute || activeProjectId || '';

  const search = projectId ? `?projectId=${encodeURIComponent(projectId)}` : '';
  // backendBaseUrl === '' is a VALID configuration in browser-dev / in-cluster
  // browser mode — it means "use same-origin, the dev-proxy/nginx forwards
  // /api/* to the backend". Gating on truthy-backendBaseUrl used to silently
  // disable the summary query and bake zeros into the sidebar forever.
  const base = (backendBaseUrl || '').replace(/\/$/, '');
  const url = clusterId
    ? `${base}/api/v1/clusters/${encodeURIComponent(clusterId)}/summary${search}`
    : '';

  return useResilientQuery<BackendClusterSummary>(url, {
    clusterId,
    enabled: Boolean(isConfigured && clusterId),
    refetchInterval: 60_000,
  });
}

// Zero counts returned when disconnected (no fake data)
const zeroCounts: ResourceCounts = {
  pods: 0,
  deployments: 0,
  replicasets: 0,
  statefulsets: 0,
  daemonsets: 0,
  jobs: 0,
  cronjobs: 0,
  podtemplates: 0,
  controllerrevisions: 0,
  resourceslices: 0,
  deviceclasses: 0,
  ipaddresspools: 0,
  bgppeers: 0,
  services: 0,
  ingresses: 0,
  ingressclasses: 0,
  endpoints: 0,
  endpointslices: 0,
  networkpolicies: 0,
  configmaps: 0,
  secrets: 0,
  persistentvolumes: 0,
  persistentvolumeclaims: 0,
  storageclasses: 0,
  volumeattachments: 0,
  volumesnapshots: 0,
  volumesnapshotclasses: 0,
  volumesnapshotcontents: 0,
  nodes: 0,
  namespaces: 0,
  apiservices: 0,
  leases: 0,
  serviceaccounts: 0,
  roles: 0,
  clusterroles: 0,
  rolebindings: 0,
  clusterrolebindings: 0,
  priorityclasses: 0,
  resourcequotas: 0,
  limitranges: 0,
  horizontalpodautoscalers: 0,
  verticalpodautoscalers: 0,
  poddisruptionbudgets: 0,
  customresourcedefinitions: 0,
  mutatingwebhookconfigurations: 0,
  validatingwebhookconfigurations: 0,
};

export interface ResourceCounts {
  pods: number;
  deployments: number;
  replicasets: number;
  statefulsets: number;
  daemonsets: number;
  jobs: number;
  cronjobs: number;
  podtemplates: number;
  controllerrevisions: number;
  resourceslices: number;
  deviceclasses: number;
  ipaddresspools: number;
  bgppeers: number;
  services: number;
  ingresses: number;
  ingressclasses: number;
  endpoints: number;
  endpointslices: number;
  networkpolicies: number;
  configmaps: number;
  secrets: number;
  persistentvolumes: number;
  persistentvolumeclaims: number;
  storageclasses: number;
  volumeattachments: number;
  volumesnapshots: number;
  volumesnapshotclasses: number;
  volumesnapshotcontents: number;
  nodes: number;
  namespaces: number;
  apiservices: number;
  leases: number;
  serviceaccounts: number;
  roles: number;
  clusterroles: number;
  rolebindings: number;
  clusterrolebindings: number;
  priorityclasses: number;
  resourcequotas: number;
  limitranges: number;
  horizontalpodautoscalers: number;
  verticalpodautoscalers: number;
  poddisruptionbudgets: number;
  customresourcedefinitions: number;
  mutatingwebhookconfigurations: number;
  validatingwebhookconfigurations: number;
}

// Small-limit query options for sidebar counts when in direct K8s mode only.
// limit:100 is enough to show a count badge; full data is fetched on the list page.
const DIRECT_K8S_QUERY_OPTIONS = {
  refetchInterval: false as const,
  staleTime: 10 * 60 * 1000, // 10 minutes — sidebar counts don't need to be real-time
  placeholderData: (prev: ResourceList<KubernetesResource> | undefined) => prev,
  limit: 100,
};

/**
 * Main hook to get all resource counts.
 *
 * When backend is configured: uses a single cluster summary request for key
 * counts and returns 0 for the rest (sidebar only shows these key ones anyway).
 * When direct K8s is connected: uses small list queries for common types only.
 * When disconnected: returns mock counts.
 */
export function useResourceCounts(): {
  counts: ResourceCounts;
  isLoading: boolean;
  isInitialLoad: boolean;
  isConnected: boolean;
  /** False when the cluster is unreachable (apiserver down / kubeconfig rotated / network blip). */
  reachable: boolean;
  /** True when `counts` come from the backend's last-known-good cache; live fetch failed. */
  stale: boolean;
  /** Error message surfaced by the backend when reachable=false (for tooltips/badges). */
  errorMessage?: string;
  /** True when the frontend is displaying last-known-good counts cached in-memory because the live summary said unreachable with no backend cache. */
  usingClientCache: boolean;
} {
  const { isConnected } = useConnectionStatus();
  const isBackendConfigured = useBackendConfigStore((s) => s.isBackendConfigured());
  // Source of truth: useActiveClusterId prefers the live restored activeCluster.id
  // and only falls back to the persisted currentClusterId during the very first
  // render. This prevents the sidebar from querying a stale/deleted cluster ID
  // after a kubeconfig swap or external cluster deletion.
  const activeClusterId = useActiveClusterId();

  // Backend path: single summary request (project-scoped when activeProject is set).
  // Runs through useResilientQuery so the four-state resilient model
  // (healthy | backend-stale | session-cache-stale | no-data) is shared.
  const summaryResilient = useResilientClusterSummary(
    isBackendConfigured && activeClusterId ? activeClusterId : undefined
  );
  // Adapter: the legacy useClusterSummary returned `{data: BackendClusterSummary | undefined, isLoading}`
  // where each BackendClusterSummary row carried reachable/stale/error_message flat.
  // useResilientQuery exposes those as top-level flags; re-compose the legacy shape
  // so the downstream logic (unchanged) keeps reading summaryQuery.data.reachable etc.
  const summaryQuery = useMemo(() => {
    const base = summaryResilient.data;
    if (!base) {
      return { data: undefined as BackendClusterSummary | undefined, isLoading: summaryResilient.isLoading };
    }
    return {
      data: {
        ...base,
        reachable: summaryResilient.isReachable,
        stale: summaryResilient.isStale,
        error_message: summaryResilient.errorMessage ?? undefined,
      } as BackendClusterSummary,
      isLoading: summaryResilient.isLoading,
    };
  }, [summaryResilient.data, summaryResilient.isLoading, summaryResilient.isReachable, summaryResilient.isStale, summaryResilient.errorMessage]);

  // Direct K8s path: enabled when K8s is connected.
  // When backend IS configured, the summary endpoint only covers ~10 key resource types
  // (pods, deployments, services, nodes, namespaces, statefulsets, replicasets, daemonsets,
  // jobs, cronjobs). For all OTHER resource types we still need direct K8s queries.
  // We use two option sets: one for types covered by the summary (disabled when backend
  // is configured), and one for types NOT covered (always enabled when connected).
  const backendCovers = isBackendConfigured;
  // When backend is configured, the summary endpoint now covers ALL resource types.
  // Direct K8s queries only fire when backend is NOT configured (direct K8s mode).
  const directK8sEnabled = isConnected && !backendCovers;
  const directK8sOptions = { ...DIRECT_K8S_QUERY_OPTIONS, enabled: directK8sEnabled };

  // Types covered by backend summary — skip direct K8s when backend is configured
  const pods = useK8sResourceList<KubernetesResource>('pods', undefined, directK8sOptions);
  const deployments = useK8sResourceList<KubernetesResource>('deployments', undefined, directK8sOptions);
  const services = useK8sResourceList<KubernetesResource>('services', undefined, directK8sOptions);
  const nodes = useK8sResourceList<KubernetesResource>('nodes', undefined, directK8sOptions);
  const namespaces = useK8sResourceList<KubernetesResource>('namespaces', undefined, directK8sOptions);
  const statefulsets = useK8sResourceList<KubernetesResource>('statefulsets', undefined, directK8sOptions);
  const daemonsets = useK8sResourceList<KubernetesResource>('daemonsets', undefined, directK8sOptions);
  const jobs = useK8sResourceList<KubernetesResource>('jobs', undefined, directK8sOptions);
  const cronjobs = useK8sResourceList<KubernetesResource>('cronjobs', undefined, directK8sOptions);
  const replicasets = useK8sResourceList<KubernetesResource>('replicasets', undefined, directK8sOptions);

  // Types NOT covered by backend summary — always query direct K8s when connected
  const ingresses = useK8sResourceList<KubernetesResource>('ingresses', undefined, directK8sOptions);
  const configmaps = useK8sResourceList<KubernetesResource>('configmaps', undefined, directK8sOptions);
  const secrets = useK8sResourceList<KubernetesResource>('secrets', undefined, directK8sOptions);
  const persistentvolumeclaims = useK8sResourceList<KubernetesResource>('persistentvolumeclaims', undefined, directK8sOptions);
  const podtemplates = useK8sResourceList<KubernetesResource>('podtemplates', undefined, directK8sOptions);
  const controllerrevisions = useK8sResourceList<KubernetesResource>('controllerrevisions', undefined, directK8sOptions);
  const resourceslices = useK8sResourceList<KubernetesResource>('resourceslices', undefined, directK8sOptions);
  const deviceclasses = useK8sResourceList<KubernetesResource>('deviceclasses', undefined, directK8sOptions);
  const ipaddresspools = useK8sResourceList<KubernetesResource>('ipaddresspools', undefined, directK8sOptions);
  const bgppeers = useK8sResourceList<KubernetesResource>('bgppeers', undefined, directK8sOptions);
  const ingressclasses = useK8sResourceList<KubernetesResource>('ingressclasses', undefined, directK8sOptions);
  const endpoints = useK8sResourceList<KubernetesResource>('endpoints', undefined, directK8sOptions);
  const endpointslices = useK8sResourceList<KubernetesResource>('endpointslices', undefined, directK8sOptions);
  const networkpolicies = useK8sResourceList<KubernetesResource>('networkpolicies', undefined, directK8sOptions);
  const persistentvolumes = useK8sResourceList<KubernetesResource>('persistentvolumes', undefined, directK8sOptions);
  const storageclasses = useK8sResourceList<KubernetesResource>('storageclasses', undefined, directK8sOptions);
  const volumeattachments = useK8sResourceList<KubernetesResource>('volumeattachments', undefined, directK8sOptions);
  const volumesnapshots = useK8sResourceList<KubernetesResource>('volumesnapshots', undefined, directK8sOptions);
  const volumesnapshotclasses = useK8sResourceList<KubernetesResource>('volumesnapshotclasses', undefined, directK8sOptions);
  const volumesnapshotcontents = useK8sResourceList<KubernetesResource>('volumesnapshotcontents', undefined, directK8sOptions);
  const apiservices = useK8sResourceList<KubernetesResource>('apiservices', undefined, directK8sOptions);
  const leases = useK8sResourceList<KubernetesResource>('leases', undefined, directK8sOptions);
  const serviceaccounts = useK8sResourceList<KubernetesResource>('serviceaccounts', undefined, directK8sOptions);
  const roles = useK8sResourceList<KubernetesResource>('roles', undefined, directK8sOptions);
  const clusterroles = useK8sResourceList<KubernetesResource>('clusterroles', undefined, directK8sOptions);
  const rolebindings = useK8sResourceList<KubernetesResource>('rolebindings', undefined, directK8sOptions);
  const clusterrolebindings = useK8sResourceList<KubernetesResource>('clusterrolebindings', undefined, directK8sOptions);
  const priorityclasses = useK8sResourceList<KubernetesResource>('priorityclasses', undefined, directK8sOptions);
  const resourcequotas = useK8sResourceList<KubernetesResource>('resourcequotas', undefined, directK8sOptions);
  const limitranges = useK8sResourceList<KubernetesResource>('limitranges', undefined, directK8sOptions);
  const horizontalpodautoscalers = useK8sResourceList<KubernetesResource>('horizontalpodautoscalers', undefined, directK8sOptions);
  const verticalpodautoscalers = useK8sResourceList<KubernetesResource>('verticalpodautoscalers', undefined, directK8sOptions);
  const poddisruptionbudgets = useK8sResourceList<KubernetesResource>('poddisruptionbudgets', undefined, directK8sOptions);
  const customresourcedefinitions = useK8sResourceList<KubernetesResource>('customresourcedefinitions', undefined, directK8sOptions);
  const mutatingwebhookconfigurations = useK8sResourceList<KubernetesResource>('mutatingwebhookconfigurations', undefined, directK8sOptions);
  const validatingwebhookconfigurations = useK8sResourceList<KubernetesResource>('validatingwebhookconfigurations', undefined, directK8sOptions);

  // Keep a ref of the last real (non-mock) counts so when cluster disconnects
  // we show the last-known real values instead of hardcoded mocks.
  const lastRealCountsRef = useRef<ResourceCounts | null>(null);

  // Robustness: a summary response with reachable=false means the backend
  // could not reach the cluster (apiserver down / kubeconfig rotated /
  // network blip). Treat it the same as a disconnected state — prefer the
  // last-known-good counts and never overwrite the sidebar with fake zeros.
  //
  // User-reported regression (2026-12-06): this sidebar derived its own
  // "is it reachable" fact from /summary's own `reachable` field — a
  // SEPARATE computation from useClusterReachability (fed by /presence),
  // the hook ClusterHealthWidget/ClusterCapacity already treat as "THE
  // ONLY HOOK ANY UI MAY GATE ON" for this question. Two independently-
  // computed answers to the same question can disagree, which is exactly
  // how a sidebar badge showed a real cached count while the dashboard
  // correctly said unreachable. canonicalReachability folds the ONE
  // shared source in as an additional veto: even if /summary's own flag
  // says reachable, a non-'connected' canonical status still falls back
  // to last-known-good, the same way !summaryReachable already does.
  const canonicalReachability = useClusterReachability(activeClusterId ?? undefined);
  const summaryReachable = summaryQuery.data?.reachable !== false && canonicalReachability.status === 'connected';
  const summaryStale = summaryQuery.data?.stale === true;

  const counts = useMemo<ResourceCounts>(() => {
    if (!isConnected) {
      // Prefer last-cached real counts; otherwise show zeros (not fake data)
      return lastRealCountsRef.current ?? zeroCounts;
    }

    // Backend reached us but the cluster is unreachable and backend had no
    // cache to fall back on → preserve whatever counts we last saw in this
    // browser session. Zeros-as-a-mask is the single most common regression
    // mode for this sidebar; treat unreachable as a soft-fail.
    if (isBackendConfigured && summaryQuery.data && !summaryReachable && !summaryStale) {
      return lastRealCountsRef.current ?? zeroCounts;
    }

    if (isBackendConfigured && summaryQuery.data) {
      // Use the single summary response for key counts; for the rest, use the fetched counts
      const s = summaryQuery.data;
      // User-reported regression (2026-12-06): on a real ~1788-pod OpenShift
      // cluster, the sidebar showed a real Deployments count next to a Pods
      // count of 0 — the backend's /summary response was `reachable: true`
      // (the cluster IS reachable) while the pods informer cache simply
      // hadn't finished its first sync yet, or its live fallback had timed
      // out. The response's own zero for that kind was indistinguishable
      // from "this cluster genuinely has zero pods." incomplete_kinds names
      // exactly which kinds in THIS response aren't confirmed-current — for
      // those, keep showing the last confirmed-good value for that kind
      // specifically (not the fresh zero, and not every OTHER kind's cached
      // value too) rather than silently overwriting good data with a guess.
      const incompleteKindNames = new Set(s.incomplete_kinds ?? []);
      const getCount = (key: keyof ResourceCounts, data: ResourceList<KubernetesResource> | undefined) => {
        if (incompleteKindNames.has(key)) {
          return lastRealCountsRef.current?.[key] ?? 0;
        }
        // Map summary keys to ResourceCounts keys
        const summaryMap: Partial<Record<keyof ResourceCounts, keyof typeof s>> = {
          pods: 'pod_count',
          deployments: 'deployment_count',
          services: 'service_count',
          nodes: 'node_count',
          namespaces: 'namespace_count',
          statefulsets: 'statefulset_count',
          replicasets: 'replicaset_count',
          daemonsets: 'daemonset_count',
          jobs: 'job_count',
          cronjobs: 'cronjob_count',
          ingresses: 'ingress_count',
          ingressclasses: 'ingressclass_count',
          endpoints: 'endpoint_count',
          endpointslices: 'endpointslice_count',
          networkpolicies: 'networkpolicy_count',
          configmaps: 'configmap_count',
          secrets: 'secret_count',
          persistentvolumes: 'persistentvolume_count',
          persistentvolumeclaims: 'persistentvolumeclaim_count',
          storageclasses: 'storageclass_count',
          serviceaccounts: 'serviceaccount_count',
          roles: 'role_count',
          clusterroles: 'clusterrole_count',
          rolebindings: 'rolebinding_count',
          clusterrolebindings: 'clusterrolebinding_count',
          horizontalpodautoscalers: 'hpa_count',
          limitranges: 'limitrange_count',
          resourcequotas: 'resourcequota_count',
          poddisruptionbudgets: 'poddisruptionbudget_count',
          priorityclasses: 'priorityclass_count',
          customresourcedefinitions: 'customresourcedefinition_count',
          mutatingwebhookconfigurations: 'mutatingwebhookconfiguration_count',
          validatingwebhookconfigurations: 'validatingwebhookconfiguration_count',
        };
        const summaryKey = summaryMap[key];
        if (summaryKey && s[summaryKey] !== undefined) {
          return s[summaryKey] as number;
        }
        const items = data?.items?.length ?? 0;
        const remaining = data?.metadata?.remainingItemCount ?? 0;
        return data?.metadata?.total ?? (items + remaining);
      };

      return {
        pods: getCount('pods', pods.data),
        deployments: getCount('deployments', deployments.data),
        services: getCount('services', services.data),
        nodes: getCount('nodes', nodes.data),
        namespaces: getCount('namespaces', namespaces.data),
        replicasets: getCount('replicasets', replicasets.data),
        statefulsets: getCount('statefulsets', statefulsets.data),
        daemonsets: getCount('daemonsets', daemonsets.data),
        jobs: getCount('jobs', jobs.data),
        cronjobs: getCount('cronjobs', cronjobs.data),
        podtemplates: getCount('podtemplates', podtemplates.data),
        controllerrevisions: getCount('controllerrevisions', controllerrevisions.data),
        resourceslices: getCount('resourceslices', resourceslices.data),
        deviceclasses: getCount('deviceclasses', deviceclasses.data),
        ipaddresspools: getCount('ipaddresspools', ipaddresspools.data),
        bgppeers: getCount('bgppeers', bgppeers.data),
        ingresses: getCount('ingresses', ingresses.data),
        ingressclasses: getCount('ingressclasses', ingressclasses.data),
        endpoints: getCount('endpoints', endpoints.data),
        endpointslices: getCount('endpointslices', endpointslices.data),
        networkpolicies: getCount('networkpolicies', networkpolicies.data),
        configmaps: getCount('configmaps', configmaps.data),
        secrets: getCount('secrets', secrets.data),
        persistentvolumes: getCount('persistentvolumes', persistentvolumes.data),
        persistentvolumeclaims: getCount('persistentvolumeclaims', persistentvolumeclaims.data),
        storageclasses: getCount('storageclasses', storageclasses.data),
        volumeattachments: getCount('volumeattachments', volumeattachments.data),
        volumesnapshots: getCount('volumesnapshots', volumesnapshots.data),
        volumesnapshotclasses: getCount('volumesnapshotclasses', volumesnapshotclasses.data),
        volumesnapshotcontents: getCount('volumesnapshotcontents', volumesnapshotcontents.data),
        apiservices: getCount('apiservices', apiservices.data),
        leases: getCount('leases', leases.data),
        serviceaccounts: getCount('serviceaccounts', serviceaccounts.data),
        roles: getCount('roles', roles.data),
        clusterroles: getCount('clusterroles', clusterroles.data),
        rolebindings: getCount('rolebindings', rolebindings.data),
        clusterrolebindings: getCount('clusterrolebindings', clusterrolebindings.data),
        priorityclasses: getCount('priorityclasses', priorityclasses.data),
        resourcequotas: getCount('resourcequotas', resourcequotas.data),
        limitranges: getCount('limitranges', limitranges.data),
        horizontalpodautoscalers: getCount('horizontalpodautoscalers', horizontalpodautoscalers.data),
        verticalpodautoscalers: getCount('verticalpodautoscalers', verticalpodautoscalers.data),
        poddisruptionbudgets: getCount('poddisruptionbudgets', poddisruptionbudgets.data),
        customresourcedefinitions: getCount('customresourcedefinitions', customresourcedefinitions.data),
        mutatingwebhookconfigurations: getCount('mutatingwebhookconfigurations', mutatingwebhookconfigurations.data),
        validatingwebhookconfigurations: getCount('validatingwebhookconfigurations', validatingwebhookconfigurations.data),
      };
    }

    // Generic extraction for counts from a resource list.
    // K8s returns remainingItemCount when limit is set, so total = items.length + remaining.
    const getDirectCount = (data: ResourceList<KubernetesResource> | undefined) => {
      const items = data?.items?.length ?? 0;
      const remaining = data?.metadata?.remainingItemCount ?? 0;
      const total = data?.metadata?.total;
      return total ?? (items + remaining);
    };

    // Direct K8s fallback
    return {
      pods: getDirectCount(pods.data),
      deployments: getDirectCount(deployments.data),
      services: getDirectCount(services.data),
      nodes: getDirectCount(nodes.data),
      namespaces: getDirectCount(namespaces.data),
      statefulsets: getDirectCount(statefulsets.data),
      daemonsets: getDirectCount(daemonsets.data),
      jobs: getDirectCount(jobs.data),
      cronjobs: getDirectCount(cronjobs.data),
      ingresses: getDirectCount(ingresses.data),
      configmaps: getDirectCount(configmaps.data),
      secrets: getDirectCount(secrets.data),
      persistentvolumeclaims: getDirectCount(persistentvolumeclaims.data),
      replicasets: getDirectCount(replicasets.data),
      podtemplates: getDirectCount(podtemplates.data),
      controllerrevisions: getDirectCount(controllerrevisions.data),
      resourceslices: getDirectCount(resourceslices.data),
      deviceclasses: getDirectCount(deviceclasses.data),
      ipaddresspools: getDirectCount(ipaddresspools.data),
      bgppeers: getDirectCount(bgppeers.data),
      ingressclasses: getDirectCount(ingressclasses.data),
      endpoints: getDirectCount(endpoints.data),
      endpointslices: getDirectCount(endpointslices.data),
      networkpolicies: getDirectCount(networkpolicies.data),
      persistentvolumes: getDirectCount(persistentvolumes.data),
      storageclasses: getDirectCount(storageclasses.data),
      volumeattachments: getDirectCount(volumeattachments.data),
      volumesnapshots: getDirectCount(volumesnapshots.data),
      volumesnapshotclasses: getDirectCount(volumesnapshotclasses.data),
      volumesnapshotcontents: getDirectCount(volumesnapshotcontents.data),
      apiservices: getDirectCount(apiservices.data),
      leases: getDirectCount(leases.data),
      serviceaccounts: getDirectCount(serviceaccounts.data),
      roles: getDirectCount(roles.data),
      clusterroles: getDirectCount(clusterroles.data),
      rolebindings: getDirectCount(rolebindings.data),
      clusterrolebindings: getDirectCount(clusterrolebindings.data),
      priorityclasses: getDirectCount(priorityclasses.data),
      resourcequotas: getDirectCount(resourcequotas.data),
      limitranges: getDirectCount(limitranges.data),
      horizontalpodautoscalers: getDirectCount(horizontalpodautoscalers.data),
      verticalpodautoscalers: getDirectCount(verticalpodautoscalers.data),
      poddisruptionbudgets: getDirectCount(poddisruptionbudgets.data),
      customresourcedefinitions: getDirectCount(customresourcedefinitions.data),
      mutatingwebhookconfigurations: getDirectCount(mutatingwebhookconfigurations.data),
      validatingwebhookconfigurations: getDirectCount(validatingwebhookconfigurations.data),
    };
  }, [
    isConnected,
    summaryQuery.data,
    pods.data, deployments.data, services.data, nodes.data, namespaces.data,
    statefulsets.data, daemonsets.data, jobs.data, cronjobs.data,
    ingresses.data, configmaps.data, secrets.data, persistentvolumeclaims.data,
    replicasets.data, podtemplates.data, controllerrevisions.data, resourceslices.data,
    deviceclasses.data, ipaddresspools.data, bgppeers.data, ingressclasses.data,
    endpoints.data, endpointslices.data, networkpolicies.data, persistentvolumes.data,
    storageclasses.data, volumeattachments.data, volumesnapshots.data,
    volumesnapshotclasses.data, volumesnapshotcontents.data, apiservices.data,
    leases.data, serviceaccounts.data, roles.data, clusterroles.data,
    rolebindings.data, clusterrolebindings.data, priorityclasses.data,
    resourcequotas.data, limitranges.data, horizontalpodautoscalers.data,
    verticalpodautoscalers.data, poddisruptionbudgets.data,
    customresourcedefinitions.data, mutatingwebhookconfigurations.data,
    validatingwebhookconfigurations.data,
    isBackendConfigured,
  ]);

  // Cache real counts so they survive disconnection AND apiserver blips.
  // Only capture when the summary response says reachable (live data), not
  // when it's served from the backend's own stale cache — otherwise a stale
  // snapshot could get re-promoted as "the truth" locally.
  if (isConnected && counts && summaryReachable && !summaryStale) {
    lastRealCountsRef.current = counts;
  }

  const allQueries = [
    pods, deployments, services, nodes, namespaces, statefulsets, daemonsets, jobs, cronjobs,
    ingresses, configmaps, secrets, persistentvolumeclaims, replicasets, podtemplates,
    controllerrevisions, resourceslices, deviceclasses, ipaddresspools, bgppeers,
    ingressclasses, endpoints, endpointslices, networkpolicies, persistentvolumes,
    storageclasses, volumeattachments, volumesnapshots, volumesnapshotclasses,
    volumesnapshotcontents, apiservices, leases, serviceaccounts, roles, clusterroles,
    rolebindings, clusterrolebindings, priorityclasses, resourcequotas, limitranges,
    horizontalpodautoscalers, verticalpodautoscalers, poddisruptionbudgets,
    customresourcedefinitions, mutatingwebhookconfigurations, validatingwebhookconfigurations
  ];

  const isLoading = backendCovers
    ? summaryQuery.isLoading || allQueries.some(q => q.isLoading)
    : allQueries.some(q => q.isLoading);

  const isInitialLoad = isLoading && !summaryQuery.data && !pods.data;

  const usingClientCache = isConnected && isBackendConfigured && !!summaryQuery.data && !summaryReachable && !summaryStale && !!lastRealCountsRef.current;

  return {
    counts,
    isLoading,
    isInitialLoad,
    isConnected,
    reachable: summaryReachable,
    stale: summaryStale,
    errorMessage: summaryQuery.data?.error_message,
    usingClientCache,
  };
}

// Kept for compatibility — returns a single resource count using the same small-limit approach.
function useResourceCount(resourceType: keyof ResourceCounts) {
  const { isConnected } = useConnectionStatus();
  const { data, isLoading, isPlaceholderData } = useK8sResourceList<KubernetesResource>(
    resourceType as ResourceType,
    undefined,
    {
      enabled: isConnected,
      refetchInterval: false,
      staleTime: 5 * 60 * 1000,
      placeholderData: (previousData) => previousData,
      limit: 100,
    }
  );

  return {
    count: isConnected ? (data?.items?.length ?? 0) : 0,
    isLoading: isConnected && isLoading && isPlaceholderData === false,
    isInitialLoad: isConnected && isLoading && isPlaceholderData === false && !data,
    isConnected,
  };
}

export { useResourceCount };
