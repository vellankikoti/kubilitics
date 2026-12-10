import { useState, useMemo, useEffect } from 'react';
import { PageLayout } from '@/components/layout/PageLayout';
import {
 Search, Filter, RefreshCw, MoreHorizontal, CheckCircle2, XCircle, Clock, Loader2, WifiOff, Plus,
 ChevronDown, ChevronLeft, ChevronRight, Trash2, RotateCcw, Scale, History, Rocket, FileText, FileCode,
 List, Layers, Activity, PauseCircle,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Badge } from '@/components/ui/badge';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { resourceTableRowClassName, ROW_MOTION, StatusPill, ListPagination, PAGE_SIZE_OPTIONS, ListPageStatCard, ListPageHeader, TableColumnHeaderWithFilterAndSort, TableFilterCell, AgeCell, TableEmptyState, TableErrorState, ListPageLoadingShell, CopyNameDropdownItem, NamespaceBadge, ResourceListTableToolbar, BulkActionToolbar, ListSearchInput, type StatusPillVariant } from '@/components/list';
import { useDebouncedValue } from '@/hooks/useDebouncedValue';
import { useTableFiltersAndSort, mapClientSortToServerSort, type ColumnConfig, type ServerSortField } from '@/hooks/useTableFiltersAndSort';
import { getRowAnimationClass } from '@/hooks/useResourceLiveUpdates';
import { useTableKeyboardNav } from '@/hooks/useTableKeyboardNav';
import { useColumnVisibility } from '@/hooks/useColumnVisibility';
import { useWorkloadMetricsMap } from '@/hooks/useWorkloadMetricsMap';
import { ResizableTableProvider, ResizableTableHead, ResizableTableCell, type ResizableColumnConfig } from '@/components/ui/resizable-table';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, DropdownMenuSeparator } from '@/components/ui/dropdown-menu';
import { Checkbox } from '@/components/ui/checkbox';
import { cn } from '@/lib/utils';
import { Link, useNavigate } from 'react-router-dom';
import { useK8sResourceList, useServerPaginatedResourceList, useDeleteK8sResource, useCreateK8sResource, usePatchK8sResource, calculateAge, type KubernetesResource } from '@/hooks/useKubernetes';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { useBackendConfigStore, getEffectiveBackendBaseUrl } from '@/stores/backendConfigStore';
import { getActiveCluster, useActiveCluster } from '@/stores/clusterPresenceStore';
import { useChatStore } from '@/stores/chatStore';
import { useAIContextStore } from '@/stores/aiContextStore';
import { Sparkles } from 'lucide-react';
import { applyManifest, CONFIRM_DESTRUCTIVE_HEADER, getDeploymentRolloutHistory, getEvents, postDeploymentRollback } from '@/services/backendApiClient';
import { DeleteConfirmDialog, ScaleDialog, RolloutActionsDialog, MetricBar, parseCpu, parseMemory, calculatePodResourceMax, BulkActionBar, executeBulkOperation } from '@/components/resources';
import { ResourceCommandBar, ResourceExportDropdown, ListViewSegmentedControl, NamespaceFilter } from '@/components/list';
import { useNamespaceFilter } from '@/hooks/useNamespaceFilter';
import { useListSearchState } from '@/hooks/useListSearchState';
import { FULL_LIST_LIMIT } from '@/lib/listLimits';
import { useServerFacetState, serverFacetCard } from '@/hooks/useServerFacets';
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from '@/components/ui/dialog';
import { ResourceCreator, DEFAULT_YAMLS } from '@/components/editor';
import { useQuery } from '@tanstack/react-query';
import { toast } from '@/components/ui/sonner';
import { Card, CardContent } from '@/components/ui/card';
import { Progress } from '@/components/ui/progress';
import { DeploymentIcon } from '@/components/icons/KubernetesIcons';
import { useMultiSelect } from '@/hooks/useMultiSelect';

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
interface DeploymentResource extends KubernetesResource {
 spec: {
 replicas: number;
 paused?: boolean;
 strategy?: { type: string; rollingUpdate?: { maxSurge?: string; maxUnavailable?: string } };
 template?: {
 spec?: {
 containers?: Array<{
 name: string;
 image: string;
 resources?: {
 requests?: { cpu?: string; memory?: string };
 limits?: { cpu?: string; memory?: string };
 };
 }>
 }
 };
 };
 status: { replicas?: number; readyReplicas?: number; updatedReplicas?: number; availableReplicas?: number; conditions?: Array<{ type: string; status: string; reason?: string; message?: string }> };
 metadata: KubernetesResource['metadata'] & { annotations?: Record<string, string> };
}

interface Deployment {
 uid?: string;
 name: string;
 namespace: string;
 status: 'Healthy' | 'Progressing' | 'Degraded' | 'Paused';
 /** Human-readable reason for the current status (derived from K8s conditions) */
 statusReason: string;
 ready: string;
 upToDate: number;
 available: number;
 strategy: string;
 age: string;
 creationTimestamp?: string;
 replicas: number;
 revision: string;
 images: string[];
 maxSurge: string;
 maxUnavailable: string;
 cpu: string;
 memory: string;
 paused: boolean;
}

const DEPLOYMENTS_TABLE_COLUMNS: ResizableColumnConfig[] = [
 { id: 'name', defaultWidth: 280, minWidth: 150 },
 { id: 'namespace', defaultWidth: 180, minWidth: 120 },
 { id: 'status', defaultWidth: 150, minWidth: 100 },
 { id: 'ready', defaultWidth: 100, minWidth: 70 },
 { id: 'upToDate', defaultWidth: 100, minWidth: 70 },
 { id: 'available', defaultWidth: 100, minWidth: 70 },
 { id: 'strategy', defaultWidth: 160, minWidth: 100 },
 { id: 'maxSurge', defaultWidth: 100, minWidth: 70 },
 { id: 'maxUnavailable', defaultWidth: 160, minWidth: 100 },
 { id: 'revision', defaultWidth: 100, minWidth: 70 },
 { id: 'images', defaultWidth: 220, minWidth: 120 },
 { id: 'cpu', defaultWidth: 130, minWidth: 90 },
 { id: 'memory', defaultWidth: 130, minWidth: 90 },
 { id: 'age', defaultWidth: 110, minWidth: 80 },
];

const DEPLOYMENTS_COLUMNS_FOR_VISIBILITY = [
 { id: 'namespace', label: 'Namespace' },
 { id: 'status', label: 'Status' },
 { id: 'ready', label: 'Ready' },
 { id: 'upToDate', label: 'Up-to-date' },
 { id: 'available', label: 'Available' },
 { id: 'strategy', label: 'Strategy' },
 { id: 'maxSurge', label: 'Max Surge' },
 { id: 'maxUnavailable', label: 'Max Unavailable' },
 { id: 'revision', label: 'Revision' },
 { id: 'images', label: 'Images' },
 { id: 'cpu', label: 'CPU' },
 { id: 'memory', label: 'Memory' },
 { id: 'age', label: 'Age' },
];

const statusConfig = {
 Healthy: { icon: CheckCircle2, color: 'text-emerald-600', bg: 'bg-emerald-500/10' },
 Progressing: { icon: Clock, color: 'text-amber-600', bg: 'bg-amber-500/10' },
 Degraded: { icon: XCircle, color: 'text-rose-600', bg: 'bg-rose-500/10' },
 Paused: { icon: PauseCircle, color: 'text-blue-500', bg: 'bg-blue-500/10' },
};

const deploymentStatusToVariant: Record<Deployment['status'], StatusPillVariant> = {
 Healthy: 'success',
 Progressing: 'warning',
 Degraded: 'error',
 Paused: 'neutral',
};

function parseReadyFraction(ready: string): number {
 const m = ready.match(/^(\d+)\/(\d+)$/);
 if (!m) return 100;
 const num = parseInt(m[1], 10);
 const den = parseInt(m[2], 10);
 return den > 0 ? Math.round((num / den) * 100) : 0;
}

function transformResource(resource: DeploymentResource): Deployment {
 const desired = resource.spec?.replicas ?? 0;
 const ready = resource.status?.readyReplicas ?? 0;
 const available = resource.status?.availableReplicas ?? 0;
 const isPaused = resource.spec?.paused === true;
 const conditions = resource.status?.conditions ?? [];

 let status: Deployment['status'] = 'Healthy';
 if (isPaused) status = 'Paused';
 else if (ready === 0 && desired > 0) status = 'Degraded';
 else if (ready < desired) status = 'Progressing';

 // Derive human-readable reason from K8s conditions
 let statusReason = '';
 if (status === 'Progressing') {
 const progressCond = conditions.find((c) => c.type === 'Progressing');
 const availCond = conditions.find((c) => c.type === 'Available');
 if (progressCond?.reason === 'ProgressDeadlineExceeded') {
 status = 'Degraded'; // timed out = degraded, not just progressing
 statusReason = progressCond.message || 'Deployment progress deadline exceeded';
 } else if (progressCond?.message) {
 statusReason = progressCond.message;
 } else if (availCond?.status === 'False' && availCond?.message) {
 statusReason = availCond.message;
 } else {
 statusReason = `Waiting for ${desired - ready} pod${desired - ready > 1 ? 's' : ''} to become ready`;
 }
 } else if (status === 'Degraded') {
 const progressCond = conditions.find((c) => c.type === 'Progressing');
 const availCond = conditions.find((c) => c.type === 'Available');
 if (progressCond?.reason === 'ProgressDeadlineExceeded') {
 statusReason = progressCond.message || 'Deployment progress deadline exceeded';
 } else if (availCond?.status === 'False' && availCond?.message) {
 statusReason = availCond.message;
 } else {
 statusReason = 'No replicas are ready';
 }
 }

 const annotations = resource.metadata?.annotations ?? {};
 const revision = annotations['deployment.kubernetes.io/revision'] ?? '-';
 const containers = resource.spec?.template?.spec?.containers ?? [];
 const images = containers.map((c) => c.image);
 const rolling = resource.spec?.strategy?.rollingUpdate;
 const maxSurge = rolling?.maxSurge ?? '-';
 const maxUnavailable = rolling?.maxUnavailable ?? '-';

 return {
 uid: resource.metadata?.uid,
 name: resource.metadata?.name,
 namespace: resource.metadata?.namespace || 'default',
 status,
 statusReason,
 ready: `${ready}/${desired}`,
 upToDate: resource.status?.updatedReplicas ?? 0,
 available,
 strategy: resource.spec?.strategy?.type || 'RollingUpdate',
 age: calculateAge(resource.metadata?.creationTimestamp),
 creationTimestamp: resource.metadata?.creationTimestamp,
 replicas: desired,
 revision,
 images,
 maxSurge,
 maxUnavailable,
 cpu: '-',
 memory: '-',
 paused: isPaused,
 };
}

type ListView = 'flat' | 'byNamespace' | 'byStrategy';

export default function Deployments() {
 const navigate = useNavigate();
 const [searchQuery, setSearchQuery] = useListSearchState();
 const debouncedSearch = useDebouncedValue(searchQuery, 250);
 // Standard list-page namespace-filter pattern (src/hooks/useNamespaceFilter.ts) —
 // multi-select, URL-persisted so it survives navigating away and back.
 const [selectedNamespaces, setSelectedNamespaces] = useNamespaceFilter();
 const [deleteDialog, setDeleteDialog] = useState<{ open: boolean; item: Deployment | null; bulk?: boolean }>({ open: false, item: null });
 const [scaleDialog, setScaleDialog] = useState<{ open: boolean; item: Deployment | null }>({ open: false, item: null });
 const [rolloutDialog, setRolloutDialog] = useState<{ open: boolean; item: Deployment | null }>({ open: false, item: null });
 const [showCreateWizard, setShowCreateWizard] = useState(false);
 const [listView, setListView] = useState<ListView>('flat');
 const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(new Set());
 const multiSelect = useMultiSelect();
 const selectedItems = multiSelect.selectedIds;
 const setSelectedItems = (s: Set<string>) => { if (s.size === 0) multiSelect.clearSelection(); else multiSelect.selectAll(Array.from(s)); };
 const [showTableFilters, setShowTableFilters] = useState(false);

 const [pageSize, setPageSize] = useState(10);
 const [pageIndex, setPageIndex] = useState(0);

 // Sort that gets pushed to the server. Defaults to "newest first" so the page
 // opens with freshly-created deployments at the top.
 const [serverSort, setServerSort] = useState<{ sortBy: ServerSortField; sortOrder: 'asc' | 'desc' }>({
   sortBy: 'creationTimestamp',
   sortOrder: 'desc',
 });

 const { isConnected } = useConnectionStatus();
 const singleSelectedNamespaceForFetch = selectedNamespaces.size === 1 ? Array.from(selectedNamespaces)[0] : undefined;

 // Full-set mode: once the whole list (up to FULL_LIST_LIMIT) has loaded, filter, sort,
 // count and page client-side so counters, column filters, sorting and search are all
 // correct across the CLUSTER — not just the 10 rows on screen. Server pagination remains
 // the first-paint path and the fallback for lists too large to load whole.
 const { data: fallbackData, isLoading: fallbackIsLoading, isError: fallbackIsError, isFetching: fallbackIsFetching, dataUpdatedAt: fallbackDataUpdatedAt, refetch: fallbackRefetch } = useK8sResourceList<DeploymentResource>('deployments', undefined, {
   limit: FULL_LIST_LIMIT,
   staleTime: 30_000,
 });
 const fullSetLoaded = !!fallbackData && Array.isArray(fallbackData.items) && fallbackData.items.length < FULL_LIST_LIMIT;
 const listTruncated = !!fallbackData && Array.isArray(fallbackData.items) && fallbackData.items.length >= FULL_LIST_LIMIT;
 const sf = useServerFacetState(listTruncated);
 // Server-side pagination path (backend + informer cache) — avoids ever
 // fetching the full unbounded resource list for this kind.
 const {
   data: serverItems,
   isLoading: serverIsLoading,
   isError: serverIsError,
   isFetching: serverIsFetching,
   dataUpdatedAt: serverDataUpdatedAt,
   refetch: serverRefetch,
   pagination: serverPagination,
   total: serverTotal,
   facetCounts: serverFacetCounts,
   isBackendAvailable,
 } = useServerPaginatedResourceList<DeploymentResource>('deployments', singleSelectedNamespaceForFetch, {
   enabled: !fullSetLoaded,
   facet: sf.facet,
   facets: listTruncated,
   namespaces: selectedNamespaces.size > 1 ? Array.from(selectedNamespaces) : undefined,
   pageSize,
   search: debouncedSearch || undefined,
   sortBy: serverSort.sortBy,
   sortOrder: serverSort.sortOrder,
 });
 const serverMode = isBackendAvailable && !fullSetLoaded;
 const fc = serverFacetCard(sf, listTruncated, serverFacetCounts);
 // Counters are shimmering (not wrong) until the full set is in.
 const statsPending = isBackendAvailable && !fallbackData && !fallbackIsError;


 const isLoading = serverMode ? serverIsLoading : fallbackIsLoading;
 const isError = serverMode ? serverIsError : fallbackIsError;
 const isFetching = serverMode ? serverIsFetching : fallbackIsFetching;
 const dataUpdatedAt = serverMode ? serverDataUpdatedAt : fallbackDataUpdatedAt;
 const refetch = serverMode ? serverRefetch : fallbackRefetch;
 const rawItems: DeploymentResource[] = useMemo(() => {
   if (serverMode) return isConnected ? serverItems : [];
   return isConnected && fallbackData ? (fallbackData.items ?? []) : [];
 }, [serverMode, serverItems, fallbackData, isConnected]);
 const deleteResource = useDeleteK8sResource('deployments');
 const createResource = useCreateK8sResource('deployments');
 const patchDeployment = usePatchK8sResource('deployments');
 const backendBaseUrl = getEffectiveBackendBaseUrl(useBackendConfigStore((s) => s.backendBaseUrl));
 const isBackendConfigured = useBackendConfigStore((s) => s.isBackendConfigured());
 const activeCluster = useActiveCluster();
 const currentClusterId = useActiveClusterId();
 const clusterId = currentClusterId ?? null;

 const items: Deployment[] = useMemo(() => rawItems.map(transformResource), [rawItems]);

 const rolloutDialogItem = rolloutDialog.item;
 const rolloutHistoryQuery = useQuery({
 queryKey: ['backend', 'deployment-rollout-history', clusterId, rolloutDialogItem?.namespace, rolloutDialogItem?.name],
 queryFn: () => getDeploymentRolloutHistory(backendBaseUrl!, clusterId!, rolloutDialogItem!.namespace, rolloutDialogItem!.name),
 enabled: !!(rolloutDialog.open && rolloutDialogItem && isBackendConfigured && clusterId),
 staleTime: 10_000,
 });
 const rolloutRevisionsForDialog = useMemo(() => {
 const revs = rolloutHistoryQuery.data?.revisions ?? [];
 const currentRev = rolloutDialogItem?.revision;
 return revs.map((r) => ({
 revision: r.revision,
 createdAt: r.creationTimestamp ? new Date(r.creationTimestamp).toLocaleString() : '—',
 current: currentRev != null && String(r.revision) === currentRev,
 changeReason: r.changeCause || undefined,
 }));
 }, [rolloutHistoryQuery.data?.revisions, rolloutDialogItem?.revision]);

 // Scoped only when exactly one namespace is selected — with 0 (all) or 2+
 // selected there's no single namespace to scope this side-query to, same as
 // the previous 'all' behavior.
 const singleSelectedNamespace = selectedNamespaces.size === 1 ? Array.from(selectedNamespaces)[0] : undefined;
 // Debounced so rapid checkbox-clicking across namespaces doesn't fire one
 // events fetch per namespace touched — only the namespace the user settles on.
 const debouncedSingleSelectedNamespace = useDebouncedValue(singleSelectedNamespace, 300);
 const eventsForScaleCount = useQuery({
 queryKey: ['backend', 'events', clusterId, debouncedSingleSelectedNamespace],
 queryFn: () => getEvents(backendBaseUrl!, clusterId!, { namespace: debouncedSingleSelectedNamespace, limit: 300 }),
 enabled: !!(isBackendConfigured && clusterId && debouncedSingleSelectedNamespace),
 staleTime: 60_000,
 });
 const scaleEvents24h = useMemo(() => {
 const events = eventsForScaleCount.data ?? [];
 const cutoff = Date.now() - 24 * 60 * 60 * 1000;
 return events.filter((e) => {
 const reason = (e.reason ?? '').toLowerCase();
 const ts = e.last_timestamp || e.first_timestamp;
 const t = ts ? new Date(ts).getTime() : 0;
 return (reason.includes('scaling') || reason === 'scalingreplicaset') && t >= cutoff;
 }).length;
 }, [eventsForScaleCount.data]);



 const namespaces = useMemo(() => Array.from(new Set(items.map(i => i.namespace))).sort(), [items]);

 const itemsAfterSearchAndNs = useMemo(() => {
 if (serverMode) {
 // Server already handled search + single-namespace filter.
 return items;
 }
 return items.filter((item) => {
 const q = debouncedSearch.toLowerCase();
 const matchesSearch = !q || item.name.toLowerCase().includes(q) || item.namespace.toLowerCase().includes(q);
 const matchesNamespace = selectedNamespaces.size === 0 || selectedNamespaces.has(item.namespace);
 return matchesSearch && matchesNamespace;
 });
 }, [serverMode, items, debouncedSearch, selectedNamespaces]);

 const stats = useMemo(() => ({
 total: serverMode ? serverTotal : itemsAfterSearchAndNs.length,
 available: itemsAfterSearchAndNs.filter((i) => i.status === 'Healthy').length,
 progressing: itemsAfterSearchAndNs.filter((i) => i.status === 'Progressing').length,
 degraded: itemsAfterSearchAndNs.filter((i) => i.status === 'Degraded').length,
 paused: itemsAfterSearchAndNs.filter((i) => i.status === 'Paused').length,
 rollingUpdates: itemsAfterSearchAndNs.filter((i) => i.status === 'Progressing').length,
 scaleEvents24h: singleSelectedNamespace ? scaleEvents24h : 0,
 }), [itemsAfterSearchAndNs.length, itemsAfterSearchAndNs, serverMode, serverTotal, singleSelectedNamespace, scaleEvents24h]);

 const deploymentsTableConfig: ColumnConfig<Deployment>[] = useMemo(() => {
 const parseReady = (ready: string): number => {
 const m = ready.match(/^(\d+)\/(\d+)$/);
 if (!m) return -1;
 const den = parseInt(m[2], 10);
 return den > 0 ? parseInt(m[1], 10) / den : -1;
 };
 return [
 { columnId: 'name', getValue: (i) => i.name, sortable: true, filterable: true },
 { columnId: 'namespace', getValue: (i) => i.namespace, sortable: true, filterable: true },
 { columnId: 'status', getValue: (i) => i.status, sortable: true, filterable: true },
 { columnId: 'ready', getValue: (i) => i.ready, sortable: true, filterable: false, compare: (a, b) => parseReady(a.ready) - parseReady(b.ready) },
 { columnId: 'upToDate', getValue: (i) => i.upToDate, sortable: true, filterable: false },
 { columnId: 'available', getValue: (i) => i.available, sortable: true, filterable: false },
 { columnId: 'strategy', getValue: (i) => i.strategy, sortable: true, filterable: true },
 { columnId: 'maxSurge', getValue: (i) => i.maxSurge, sortable: true, filterable: false },
 { columnId: 'maxUnavailable', getValue: (i) => i.maxUnavailable, sortable: true, filterable: false },
 { columnId: 'revision', getValue: (i) => i.revision, sortable: true, filterable: false },
 { columnId: 'images', getValue: (i) => (i.images?.length ? i.images.join(', ') : '-'), sortable: true, filterable: true },
 { columnId: 'cpu', getValue: (i) => i.cpu, sortable: true, filterable: false },
 { columnId: 'memory', getValue: (i) => i.memory, sortable: true, filterable: false },
 { columnId: 'hadScaleEvent24h', getValue: () => 'No', sortable: false, filterable: true },
 {
   columnId: 'age',
   getValue: (i) => i.age,
   sortValue: (i) => -(i.creationTimestamp ? Date.parse(i.creationTimestamp) : 0),
   sortable: true,
   filterable: false,
 },
 ];
 }, []);

 const { filteredAndSortedItems: filteredItems, distinctValuesByColumn, valueCountsByColumn, columnFilters, setColumnFilter, sortKey, sortOrder, setSort, clearAllFilters, hasActiveFilters } = useTableFiltersAndSort(itemsAfterSearchAndNs, { columns: deploymentsTableConfig, defaultSortKey: 'name', defaultSortOrder: 'asc' });

 // Push the user's column-header sort down to the server so pagination stays
 // correct across pages.
 useEffect(() => {
   setServerSort(mapClientSortToServerSort(sortKey, sortOrder));
   setPageIndex(0);
 }, [sortKey, sortOrder]);

 const totalFiltered = serverMode ? serverTotal : filteredItems.length;
 const totalPages = Math.max(1, Math.ceil(totalFiltered / pageSize));
 const safePageIndex = Math.min(pageIndex, totalPages - 1);
 const start = safePageIndex * pageSize;
 // In backend mode, server returns the correct page; filteredItems IS the current page.
 const itemsOnPage = serverMode ? filteredItems : filteredItems.slice(start, start + pageSize);

 const metricsEntries = useMemo(
 () => itemsOnPage.map((i) => ({ namespace: i.namespace, name: i.name })),
 [itemsOnPage]
 );
 const { metricsMap } = useWorkloadMetricsMap('deployment', metricsEntries);

 // Calculate resource max values from deployment pod template container limits/requests
 const deploymentResourceMaxMap = useMemo(() => {
 const m: Record<string, { cpuMax?: number; memoryMax?: number }> = {};
 rawItems.forEach((deploymentResource) => {
 const key = `${deploymentResource.metadata?.namespace}/${deploymentResource.metadata?.name}`;
 const containers = deploymentResource.spec?.template?.spec?.containers || [];
 const cpuMax = calculatePodResourceMax(containers, 'cpu');
 const memoryMax = calculatePodResourceMax(containers, 'memory');
 if (cpuMax !== undefined || memoryMax !== undefined) {
 m[key] = { cpuMax, memoryMax };
 }
 });
 return m;
 }, [rawItems]);

 useEffect(() => {
 if (!serverMode && safePageIndex !== pageIndex) setPageIndex(safePageIndex);
 }, [serverMode, safePageIndex, pageIndex]);

 // Reset to first page when namespace/search filter changes (fallback mode only —
 // backend mode already resets on sort-push above and on explicit filter handlers).
 useEffect(() => {
 if (!serverMode) setPageIndex(0);
 }, [serverMode, selectedNamespaces, debouncedSearch]);

 const handlePageSizeChange = (size: number) => {
 setPageSize(size);
 setPageIndex(0);
 };

 const pagination = serverMode
 ? {
 ...serverPagination,
 rangeLabel: serverPagination.rangeLabel ?? (serverTotal === 0 ? 'No deployments' : undefined),
 }
 : {
 rangeLabel: totalFiltered > 0
 ? `Showing ${start + 1}–${Math.min(start + pageSize, totalFiltered)} of ${totalFiltered}`
 : 'No deployments',
 hasPrev: safePageIndex > 0,
 hasNext: start + pageSize < totalFiltered,
 onPrev: () => setPageIndex((i) => Math.max(0, i - 1)),
 onNext: () => setPageIndex((i) => Math.min(totalPages - 1, i + 1)),
 currentPage: safePageIndex + 1,
 totalPages: Math.max(1, totalPages),
 onPageChange: (p: number) => setPageIndex(Math.max(0, Math.min(p - 1, totalPages - 1))),
 };

 const groupedOnPage = useMemo(() => {
 if ((listView !== 'byNamespace' && listView !== 'byStrategy') || itemsOnPage.length === 0) return [];
 const groupByKey = listView === 'byStrategy' ? (item: Deployment) => item.strategy : (item: Deployment) => item.namespace;
 const labelPrefix = listView === 'byStrategy' ? 'Strategy: ' : 'Namespace: ';
 const map = new Map<string, Deployment[]>();
 for (const item of itemsOnPage) {
 const k = groupByKey(item);
 const list = map.get(k) ?? [];
 list.push(item);
 map.set(k, list);
 }
 return Array.from(map.entries())
 .map(([label, deployments]) => ({ groupKey: `${listView}:${label}`, label: `${labelPrefix}${label}`, deployments }))
 .sort((a, b) => a.label.localeCompare(b.label));
 }, [listView, itemsOnPage]);

 const toggleGroup = (groupKey: string) => {
 setCollapsedGroups((prev) => {
 const next = new Set(prev);
 if (next.has(groupKey)) next.delete(groupKey);
 else next.add(groupKey);
 return next;
 });
 };

 const handleDelete = async () => {
 if (!isConnected) {
 toast.error('Connect cluster to delete deployments');
 return;
 }
 if (deleteDialog.bulk && selectedItems.size > 0) {
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 await deleteResource.mutateAsync({ name: n, namespace: ns });
 }
 setSelectedItems(new Set());
 } else if (deleteDialog.item) {
 await deleteResource.mutateAsync({ name: deleteDialog.item.name, namespace: deleteDialog.item.namespace });
 }
 setDeleteDialog({ open: false, item: null });
 };

 const allItemKeys = useMemo(() => itemsOnPage.map(i => `${i.namespace}/${i.name}`), [itemsOnPage]);

 const toggleSelection = (item: Deployment, event?: React.MouseEvent) => {
 const key = `${item.namespace}/${item.name}`;
 if (event?.shiftKey) {
 multiSelect.toggleRange(key, allItemKeys);
 } else {
 multiSelect.toggle(key);
 }
 };

 const toggleAll = () => {
 if (multiSelect.isAllSelected(allItemKeys)) multiSelect.clearSelection();
 else multiSelect.selectAll(allItemKeys);
 };

 const handleBulkDelete = async () => {
 if (!isConnected) { toast.error('Connect cluster to delete deployments'); return []; }
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await deleteResource.mutateAsync({ name, namespace: ns });
 });
 };

 const handleBulkRestart = async () => {
 if (!isConnected) { toast.error('Connect cluster to restart deployments'); return []; }
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchDeployment.mutateAsync({
 name,
 namespace: ns,
 patch: { spec: { template: { metadata: { annotations: { 'kubectl.kubernetes.io/restartedAt': new Date().toISOString() } } } } },
 });
 });
 };

 const handleBulkScale = async (replicas: number) => {
 if (!isConnected) { toast.error('Connect cluster to scale deployments'); return []; }
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchDeployment.mutateAsync({ name, namespace: ns, patch: { spec: { replicas } } });
 });
 };

 const handleBulkLabel = async (label: string) => {
 if (!isConnected) { toast.error('Connect cluster to label deployments'); return []; }
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchDeployment.mutateAsync({ name, namespace: ns, patch: { metadata: { labels: { [label.split("=")[0]]: label.split("=")[1] } } } });
 });
 };

 const selectedResourceLabels = useMemo(() => {
 const map = new Map<string, Record<string, string>>();
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 const raw = rawItems.find((r) => r.metadata?.namespace === ns && r.metadata?.name === n);
 if (raw) map.set(key, raw.metadata?.labels ?? {});
 }
 return map;
 }, [selectedItems, rawItems]);

 const isAllSelected = multiSelect.isAllSelected(allItemKeys);
 const isSomeSelected = multiSelect.isSomeSelected(allItemKeys);

 const keyboardNav = useTableKeyboardNav({
 rowCount: itemsOnPage.length,
 onOpenRow: (index) => {
 const item = itemsOnPage[index];
 if (item) navigate(`/deployments/${item.namespace}/${item.name}`);
 },
 getRowKeyAt: (index) => {
 const item = itemsOnPage[index];
 return item ? `${item.namespace}/${item.name}` : '';
 },
 selectedKeys: selectedItems,
 onToggleSelect: (key) => {
 const item = itemsOnPage.find((i) => `${i.namespace}/${i.name}` === key);
 if (item) toggleSelection(item);
 },
 enabled: listView === 'flat' && itemsOnPage.length > 0,
 });

 const columnVisibility = useColumnVisibility({
 tableId: 'deployments',
 columns: DEPLOYMENTS_COLUMNS_FOR_VISIBILITY,
 alwaysVisible: ['name'],
 });
 const visibleColumnCount = useMemo(() => {
 const dataCols = DEPLOYMENTS_TABLE_COLUMNS.filter((c) => columnVisibility.isColumnVisible(c.id)).length;
 return 1 + dataCols + 1; // checkbox + data columns + actions
 // eslint-disable-next-line react-hooks/exhaustive-deps
 }, [columnVisibility.visibleColumns]);

 const deploymentExportConfig = useMemo(() => {
 const allExportColumns = [
 { id: 'name', label: 'Name', getValue: (d: Deployment) => d.name },
 { id: 'namespace', label: 'Namespace', getValue: (d: Deployment) => d.namespace },
 { id: 'status', label: 'Status', getValue: (d: Deployment) => d.status },
 { id: 'ready', label: 'Ready', getValue: (d: Deployment) => d.ready },
 { id: 'upToDate', label: 'Up to date', getValue: (d: Deployment) => d.upToDate },
 { id: 'available', label: 'Available', getValue: (d: Deployment) => d.available },
 { id: 'strategy', label: 'Strategy', getValue: (d: Deployment) => d.strategy },
 { id: 'maxSurge', label: 'Max Surge', getValue: (d: Deployment) => d.maxSurge },
 { id: 'maxUnavailable', label: 'Max Unavailable', getValue: (d: Deployment) => d.maxUnavailable },
 { id: 'revision', label: 'Revision', getValue: (d: Deployment) => d.revision },
 { id: 'images', label: 'Images', getValue: (d: Deployment) => (d.images?.length ? d.images.join(', ') : '-') },
 { id: 'cpu', label: 'CPU', getValue: (d: Deployment) => d.cpu },
 { id: 'memory', label: 'Memory', getValue: (d: Deployment) => d.memory },
 { id: 'age', label: 'Age', getValue: (d: Deployment) => d.age },
 { id: 'replicas', label: 'Replicas', getValue: (d: Deployment) => d.replicas },
 ];
 const visible = (id: string) => id === 'name' || id === 'replicas' || columnVisibility.isColumnVisible(id);
 const csvColumns = allExportColumns
 .filter((col) => visible(col.id))
 .map(({ label, getValue }) => ({ label, getValue }));
 return {
 filenamePrefix: 'deployments',
 resourceLabel: 'deployments',
 getExportData: (d: Deployment) => {
 const entries = allExportColumns
 .filter((col) => visible(col.id))
 .map((col) => [col.label, col.getValue(d)] as const);
 return Object.fromEntries(entries);
 },
 csvColumns,
 toK8sYaml: (d: Deployment) => `---
apiVersion: apps/v1
kind: Deployment
metadata:
 name: ${d.name}
 namespace: ${d.namespace}
spec:
 replicas: ${d.replicas}
 strategy:
 type: ${d.strategy}
 selector:
 matchLabels: {}
 template:
 metadata:
 labels: {}
 spec:
 containers: []
`,
 };
 // eslint-disable-next-line react-hooks/exhaustive-deps
 }, [columnVisibility.visibleColumns]);

 return (
 <PageLayout label="Deployments">
 <div className={cn('space-y-6', selectedItems.size > 0 && 'pb-24')}>
 <ListPageHeader
 icon={<DeploymentIcon className="h-6 w-6 text-primary" />}
 title="Deployments"
 resourceCount={filteredItems.length}
 subtitle={namespaces.length > 1 ? `across ${namespaces.length - 1} namespaces` : undefined}
 demoMode={!isConnected}
 dataUpdatedAt={dataUpdatedAt}
 isLoading={isLoading}
 onRefresh={() => refetch()}
 createLabel="Create Deployment"
 onCreate={() => setShowCreateWizard(true)}
 actions={
 <>
 <ResourceExportDropdown
 items={filteredItems}
 selectedKeys={selectedItems}
 getKey={(i) => `${i.namespace}/${i.name}`}
 config={deploymentExportConfig}
 selectionLabel={selectedItems.size > 0 ? 'Selected deployments' : 'All visible deployments'}
 onToast={(msg, type) => (type === 'info' ? toast.info(msg) : toast.success(msg))}
 />
 {selectedItems.size > 0 && (
 <Button variant="destructive" size="sm" className="gap-2" onClick={() => setDeleteDialog({ open: true, item: null, bulk: true })}><Trash2 className="h-4 w-4" />Delete</Button>
 )}
 </>
 }
 />

 <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-4">
 <ListPageStatCard label="Total" value={stats.total} icon={DeploymentIcon as unknown as React.ComponentType} iconColor="text-primary" isLoading={isLoading || statsPending} selected={!hasActiveFilters} onClick={clearAllFilters} className={cn(!hasActiveFilters && !isLoading && 'ring-2 ring-primary')} {...fc('all')} />
 <ListPageStatCard label="Available" value={stats.available} icon={CheckCircle2} iconColor="text-emerald-600" valueClassName="text-emerald-600" isLoading={isLoading || statsPending} selected={columnFilters.status?.size === 1 && columnFilters.status.has('Healthy')} onClick={() => { const isOn = columnFilters.status?.size === 1 && columnFilters.status.has('Healthy'); setColumnFilter('status', isOn ? null : new Set(['Healthy'])); setPageIndex(0); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Healthy') && 'ring-2 ring-emerald-500')} {...fc('healthy')} />
 <ListPageStatCard label="Progressing" value={stats.progressing} icon={Clock} iconColor="text-amber-600" valueClassName="text-amber-600" isLoading={isLoading || statsPending} selected={columnFilters.status?.size === 1 && columnFilters.status.has('Progressing')} onClick={() => { const isOn = columnFilters.status?.size === 1 && columnFilters.status.has('Progressing'); setColumnFilter('status', isOn ? null : new Set(['Progressing'])); setPageIndex(0); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Progressing') && 'ring-2 ring-amber-500')} {...fc('progressing')} />
 <ListPageStatCard label="Degraded" value={stats.degraded} icon={XCircle} iconColor="text-rose-600" valueClassName="text-rose-600" isLoading={isLoading || statsPending} selected={columnFilters.status?.size === 1 && columnFilters.status.has('Degraded')} onClick={() => { const isOn = columnFilters.status?.size === 1 && columnFilters.status.has('Degraded'); setColumnFilter('status', isOn ? null : new Set(['Degraded'])); setPageIndex(0); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Degraded') && 'ring-2 ring-rose-500')} {...fc('degraded')} />
 <ListPageStatCard label="Paused" value={stats.paused} icon={PauseCircle} iconColor="text-blue-500" valueClassName="text-blue-500" isLoading={isLoading || statsPending} selected={columnFilters.status?.size === 1 && columnFilters.status.has('Paused')} onClick={() => { const isOn = columnFilters.status?.size === 1 && columnFilters.status.has('Paused'); setColumnFilter('status', isOn ? null : new Set(['Paused'])); setPageIndex(0); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Paused') && 'ring-2 ring-blue-500')} {...fc('paused')} />
 <ListPageStatCard label="Scale Events (24h)" value={stats.scaleEvents24h} icon={Activity} iconColor="text-cyan-500" valueClassName="text-cyan-600" isLoading={isLoading || statsPending} selected={columnFilters.hadScaleEvent24h?.size === 1 && columnFilters.hadScaleEvent24h?.has('Yes')} onClick={() => { if (columnFilters.hadScaleEvent24h?.size === 1 && columnFilters.hadScaleEvent24h?.has('Yes')) setColumnFilter('hadScaleEvent24h', null); else setColumnFilter('hadScaleEvent24h', new Set(['Yes'])); }} className={cn(columnFilters.hadScaleEvent24h?.size === 1 && columnFilters.hadScaleEvent24h?.has('Yes') && 'ring-2 ring-cyan-500')} {...(listTruncated ? { onClick: undefined, selected: false, className: undefined } : {})} />
 </div>

 <BulkActionBar
 selectedCount={selectedItems.size}
 resourceName="deployment"
 resourceType="deployments"
 onClearSelection={() => multiSelect.clearSelection()}
 onBulkDelete={handleBulkDelete}
 onBulkRestart={handleBulkRestart}
 onBulkScale={handleBulkScale}
 onBulkLabel={handleBulkLabel}
 />

 <ResourceListTableToolbar
 globalFilterBar={
 <ResourceCommandBar
 scope={
 <NamespaceFilter
 namespaces={namespaces}
 selected={selectedNamespaces}
 onSelectionChange={setSelectedNamespaces}
 triggerVariant="bar"
 />
 }
 search={
 <ListSearchInput
 value={searchQuery}
 onChange={setSearchQuery}
 placeholder="Search deployments..."
 ariaLabel="Search deployments"
 />
 }
 structure={
 <ListViewSegmentedControl
 value={listView}
 onChange={(v) => setListView(v as ListView)}
 options={[
 { id: 'flat', label: 'Flat', icon: List },
 { id: 'byNamespace', label: 'By Namespace', icon: Layers },
 { id: 'byStrategy', label: 'By Strategy', icon: Activity },
 ]}
 label=""
 ariaLabel="List structure"
 />
 }
 className="mb-0"
 />
 }
 hasActiveFilters={hasActiveFilters}
 onClearAllFilters={() => { clearAllFilters(); setSearchQuery(''); setSelectedNamespaces(new Set()); setPageIndex(0); }}
 showTableFilters={showTableFilters}
 onToggleTableFilters={() => setShowTableFilters((v) => !v)}
 columns={DEPLOYMENTS_COLUMNS_FOR_VISIBILITY}
 visibleColumns={columnVisibility.visibleColumns}
 onColumnToggle={columnVisibility.setColumnVisible}
 tableContainerProps={keyboardNav.tableContainerProps}
 isLoading={isLoading && isConnected}
 footer={
 <div className="flex items-center justify-between flex-wrap gap-2">
 <div className="flex items-center gap-3">
 <span className="text-sm text-muted-foreground">{pagination.rangeLabel}</span>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="outline" size="sm" className="press-effect gap-2">
 {pageSize} per page
 <ChevronDown className="h-4 w-4 opacity-50" />
 </Button>
 </DropdownMenuTrigger>
 <DropdownMenuContent align="start">
 {PAGE_SIZE_OPTIONS.map((size) => (
 <DropdownMenuItem
 key={size}
 onClick={() => handlePageSizeChange(size)}
 className={cn(pageSize === size && 'bg-accent')}
 >
 {size} per page
 </DropdownMenuItem>
 ))}
 </DropdownMenuContent>
 </DropdownMenu>
 </div>
 <ListPagination
 hasPrev={pagination.hasPrev}
 hasNext={pagination.hasNext}
 onPrev={pagination.onPrev}
 onNext={pagination.onNext}
 rangeLabel={undefined}
 currentPage={pagination.currentPage}
 totalPages={pagination.totalPages}
 onPageChange={pagination.onPageChange}
 dataUpdatedAt={dataUpdatedAt}
 isFetching={isFetching}
 />
 </div>
 }
 >
 <ResizableTableProvider tableId="deployments" columnConfig={DEPLOYMENTS_TABLE_COLUMNS}>
 <Table className="table-fixed" style={{ minWidth: 1650 }}>
 <TableHeader>
 <TableRow className="bg-muted/50 hover:bg-muted/50 border-b-2 border-border">
 <TableHead className="w-10"><Checkbox checked={isAllSelected} onCheckedChange={toggleAll} aria-label="Select all deployments" className={cn(isSomeSelected && 'data-[state=checked]:bg-primary/50')} /></TableHead>
 {columnVisibility.isColumnVisible('name') && (
 <ResizableTableHead columnId="name">
 <TableColumnHeaderWithFilterAndSort columnId="name" label="Name" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('namespace') && (
 <ResizableTableHead columnId="namespace">
 <TableColumnHeaderWithFilterAndSort columnId="namespace" label="Namespace" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('status') && (
 <ResizableTableHead columnId="status">
 <TableColumnHeaderWithFilterAndSort columnId="status" label="Status" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('ready') && (
 <ResizableTableHead columnId="ready">
 <TableColumnHeaderWithFilterAndSort columnId="ready" label="Ready" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('upToDate') && (
 <ResizableTableHead columnId="upToDate">
 <TableColumnHeaderWithFilterAndSort columnId="upToDate" label="Up-to-date" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('available') && (
 <ResizableTableHead columnId="available">
 <TableColumnHeaderWithFilterAndSort columnId="available" label="Available" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('strategy') && (
 <ResizableTableHead columnId="strategy">
 <TableColumnHeaderWithFilterAndSort columnId="strategy" label="Strategy" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('maxSurge') && (
 <ResizableTableHead columnId="maxSurge">
 <TableColumnHeaderWithFilterAndSort columnId="maxSurge" label="Max Surge" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('maxUnavailable') && (
 <ResizableTableHead columnId="maxUnavailable">
 <TableColumnHeaderWithFilterAndSort columnId="maxUnavailable" label="Max Unavailable" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('revision') && (
 <ResizableTableHead columnId="revision">
 <TableColumnHeaderWithFilterAndSort columnId="revision" label="Revision" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('images') && (
 <ResizableTableHead columnId="images">
 <TableColumnHeaderWithFilterAndSort columnId="images" label="Images" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('cpu') && (
 <ResizableTableHead columnId="cpu" title="CPU">
 <TableColumnHeaderWithFilterAndSort columnId="cpu" label="CPU" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('memory') && (
 <ResizableTableHead columnId="memory" title="Memory">
 <TableColumnHeaderWithFilterAndSort columnId="memory" label="Memory" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('age') && (
 <ResizableTableHead columnId="age">
 <TableColumnHeaderWithFilterAndSort columnId="age" label="Age" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 <TableHead className="w-12 text-center"><span className="sr-only">Actions</span><MoreHorizontal className="h-4 w-4 inline-block text-muted-foreground" aria-hidden /></TableHead>
 </TableRow>
 {/* Filter row - appears under headers when Show filters is on */}
 {showTableFilters && (
 <TableRow className="bg-muted/30 hover:bg-muted/30 border-b-2 border-border">
 <TableCell className="w-10 p-1.5" />
 {columnVisibility.isColumnVisible('name') && (
 <ResizableTableCell columnId="name" className="p-1.5">
 <TableFilterCell
 columnId="name"
 label="Name"
 distinctValues={distinctValuesByColumn.name ?? []}
 selectedFilterValues={columnFilters.name ?? new Set()}
 onFilterChange={setColumnFilter}
 valueCounts={valueCountsByColumn.name}
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('namespace') && (
 <ResizableTableCell columnId="namespace" className="p-1.5">
 <TableFilterCell
 columnId="namespace"
 label="Namespace"
 distinctValues={distinctValuesByColumn.namespace ?? []}
 selectedFilterValues={columnFilters.namespace ?? new Set()}
 onFilterChange={setColumnFilter}
 valueCounts={valueCountsByColumn.namespace}
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('status') && (
 <ResizableTableCell columnId="status" className="p-1.5">
 <TableFilterCell
 columnId="status"
 label="Status"
 distinctValues={distinctValuesByColumn.status ?? []}
 selectedFilterValues={columnFilters.status ?? new Set()}
 onFilterChange={setColumnFilter}
 valueCounts={valueCountsByColumn.status}
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('ready') && <ResizableTableCell columnId="ready" className="p-1.5" />}
 {columnVisibility.isColumnVisible('upToDate') && <ResizableTableCell columnId="upToDate" className="p-1.5" />}
 {columnVisibility.isColumnVisible('available') && <ResizableTableCell columnId="available" className="p-1.5" />}
 {columnVisibility.isColumnVisible('strategy') && (
 <ResizableTableCell columnId="strategy" className="p-1.5">
 <TableFilterCell
 columnId="strategy"
 label="Strategy"
 distinctValues={distinctValuesByColumn.strategy ?? []}
 selectedFilterValues={columnFilters.strategy ?? new Set()}
 onFilterChange={setColumnFilter}
 valueCounts={valueCountsByColumn.strategy}
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('maxSurge') && <ResizableTableCell columnId="maxSurge" className="p-1.5" />}
 {columnVisibility.isColumnVisible('maxUnavailable') && <ResizableTableCell columnId="maxUnavailable" className="p-1.5" />}
 {columnVisibility.isColumnVisible('revision') && <ResizableTableCell columnId="revision" className="p-1.5" />}
 {columnVisibility.isColumnVisible('images') && (
 <ResizableTableCell columnId="images" className="p-1.5">
 <TableFilterCell
 columnId="images"
 label="Images"
 distinctValues={distinctValuesByColumn.images ?? []}
 selectedFilterValues={columnFilters.images ?? new Set()}
 onFilterChange={setColumnFilter}
 valueCounts={valueCountsByColumn.images}
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('cpu') && <ResizableTableCell columnId="cpu" className="p-1.5" />}
 {columnVisibility.isColumnVisible('memory') && <ResizableTableCell columnId="memory" className="p-1.5" />}
 {columnVisibility.isColumnVisible('age') && <ResizableTableCell columnId="age" className="p-1.5" />}
 <TableCell className="w-12 p-1.5" />
 </TableRow>
 )}
 </TableHeader>
 <TableBody>
 {isLoading && isConnected && !isError ? (
 <ListPageLoadingShell columnCount={visibleColumnCount} resourceName="deployments" isLoading={isLoading} onRetry={() => refetch()} />
 ) : isError ? (
 <TableRow>
 <TableCell colSpan={visibleColumnCount} className="h-40 text-center">
 <TableErrorState onRetry={() => refetch()} />
 </TableCell>
 </TableRow>
 ) : filteredItems.length === 0 ? (
 <TableRow>
 <TableCell colSpan={visibleColumnCount} className="h-40 text-center">
 <TableEmptyState
 icon={<DeploymentIcon className="h-8 w-8" />}
 title="No Deployments found"
 subtitle={searchQuery || hasActiveFilters ? 'Clear filters to see resources.' : 'Get started by creating a Deployment.'}
 hasActiveFilters={!!(searchQuery || hasActiveFilters)}
 onClearFilters={() => { setSearchQuery(''); clearAllFilters(); }}
 createLabel="Create Deployment"
 onCreate={() => setShowCreateWizard(true)}
 />
 </TableCell>
 </TableRow>
 ) : listView === 'flat' ? (
 itemsOnPage.map((item, idx) => {
 const StatusIcon = statusConfig[item.status]?.icon || Clock;
 const style = statusConfig[item.status];
 const key = `${item.namespace}/${item.name}`;
 const isSelected = selectedItems.has(key);
 const cpuVal = metricsMap[key]?.cpu ?? '-';
 const memVal = metricsMap[key]?.memory ?? '-';
 const cpuNum = parseCpu(cpuVal);
 const memNum = parseMemory(memVal);
 const cpuDataPoints = cpuNum != null ? Array(12).fill(cpuNum) : undefined;
 const memDataPoints = memNum != null ? Array(12).fill(memNum) : undefined;
 return (
 <tr
 key={key}
 {...keyboardNav.getRowProps(idx)}
 className={cn(resourceTableRowClassName, idx % 2 === 1 && 'bg-muted/5', isSelected && 'bg-primary/5', keyboardNav.getRowProps(idx).className)}
 >
 <TableCell onClick={(e) => { e.stopPropagation(); toggleSelection(item, e); }}><Checkbox checked={isSelected} tabIndex={-1} /></TableCell>
 {columnVisibility.isColumnVisible('name') && <ResizableTableCell columnId="name"><Link to={`/deployments/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate"><DeploymentIcon className="h-4 w-4 text-muted-foreground flex-shrink-0" /><span className="truncate">{item.name}</span></Link></ResizableTableCell>}
 {columnVisibility.isColumnVisible('namespace') && <ResizableTableCell columnId="namespace"><NamespaceBadge namespace={item.namespace} className="font-normal truncate block w-fit max-w-full" /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('status') && (
 <ResizableTableCell columnId="status">
 <div className="flex flex-col gap-0.5">
 <StatusPill label={item.status} variant={deploymentStatusToVariant[item.status]} icon={StatusIcon} />
 {item.statusReason && (
 <span className="text-xs text-muted-foreground truncate max-w-[300px] leading-tight" title={item.statusReason}>
 {item.statusReason}
 </span>
 )}
 </div>
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('ready') && (
 <ResizableTableCell columnId="ready" className="font-mono text-sm">
 <div className="flex items-center gap-2 min-w-0">
 <Progress value={parseReadyFraction(item.ready)} className="h-1.5 w-10 flex-shrink-0" />
 <span className="tabular-nums">{item.ready}</span>
 </div>
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('upToDate') && <ResizableTableCell columnId="upToDate" className="font-mono text-sm">{item.upToDate}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('available') && <ResizableTableCell columnId="available" className="font-mono text-sm">{item.available}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('strategy') && <ResizableTableCell columnId="strategy"><Badge variant="secondary" className="font-mono text-xs truncate block w-fit max-w-full">{item.strategy}</Badge></ResizableTableCell>}
 {columnVisibility.isColumnVisible('maxSurge') && <ResizableTableCell columnId="maxSurge" className="font-mono text-xs">{item.maxSurge}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('maxUnavailable') && <ResizableTableCell columnId="maxUnavailable" className="font-mono text-xs">{item.maxUnavailable}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('revision') && <ResizableTableCell columnId="revision" className="font-mono text-xs">{item.revision}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('images') && <ResizableTableCell columnId="images" className="text-xs truncate max-w-[300px]" title={item.images.join(', ')}>{item.images.length ? item.images.join(', ') : '-'}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('cpu') && (
 <ResizableTableCell columnId="cpu">
 <MetricBar value={cpuVal} kind="cpu" max={deploymentResourceMaxMap[key]?.cpuMax} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('memory') && (
 <ResizableTableCell columnId="memory">
 <MetricBar value={memVal} kind="memory" max={deploymentResourceMaxMap[key]?.memoryMax} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('age') && <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap"><AgeCell age={item.age} timestamp={item.creationTimestamp} /></ResizableTableCell>}
 <TableCell>
 <DropdownMenu>
 <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="press-effect h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="Deployment actions"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-52">
 <CopyNameDropdownItem name={item.name} namespace={item.namespace} />
 <DropdownMenuItem onClick={() => navigate(`/deployments/${item.namespace}/${item.name}`)} className="press-effect gap-2">View Details</DropdownMenuItem>
 <DropdownMenuItem
 onClick={() => {
 const cluster = getActiveCluster()?.id ?? '';
 useChatStore.getState().togglePanel(true);
 useAIContextStore.getState().setExplicit({ type: 'deployment', cluster, namespace: item.namespace, name: item.name });
 useChatStore.getState().setPrefilled(`Why is this deployment unhealthy?`);
 }}
 className="press-effect gap-2"
 >
 <Sparkles className="h-4 w-4" />Ask AI
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/pods?namespace=${item.namespace}&deployment=${item.name}`)} className="press-effect gap-2">View Pods</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => setScaleDialog({ open: true, item })} className="gap-2" disabled={!isConnected}><Scale className="h-4 w-4" />Scale</DropdownMenuItem>
 <DropdownMenuItem onClick={() => setRolloutDialog({ open: true, item })} className="gap-2" disabled={!isConnected}><History className="h-4 w-4" />Rollout Actions</DropdownMenuItem>
 {!item.paused && (
 <DropdownMenuItem
 className="gap-2"
 disabled={!isConnected}
 onClick={async () => {
 if (!isConnected) return;
 if (isBackendConfigured && clusterId) {
 await patchDeployment.mutateAsync({ name: item.name, namespace: item.namespace, patch: { spec: { paused: true } } });
 toast.success(`Deployment paused: ${item.name}`);
 refetch();
 } else {
 toast.error('Backend connection required to pause deployments.');
 }
 }}
 >
 <PauseCircle className="h-4 w-4" />Pause Rollout
 </DropdownMenuItem>
 )}
 {item.paused && (
 <DropdownMenuItem
 className="gap-2"
 disabled={!isConnected}
 onClick={async () => {
 if (!isConnected) return;
 if (isBackendConfigured && clusterId) {
 await patchDeployment.mutateAsync({ name: item.name, namespace: item.namespace, patch: { spec: { paused: false } } });
 toast.success(`Deployment resumed: ${item.name}`);
 refetch();
 } else {
 toast.error('Backend connection required to resume deployments.');
 }
 }}
 >
 <Activity className="h-4 w-4" />Resume Rollout
 </DropdownMenuItem>
 )}
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => navigate(`/deployments/${item.namespace}/${item.name}?tab=yaml`)} className="press-effect gap-2"><FileCode className="h-4 w-4" />Edit YAML / Download</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}><Trash2 className="h-4 w-4" />Delete</DropdownMenuItem>
 </DropdownMenuContent>
 </DropdownMenu>
 </TableCell>
 </tr>
 );
 })
 ) : (
 groupedOnPage.flatMap((group) => {
 const isCollapsed = collapsedGroups.has(group.groupKey);
 return [
 <TableRow key={group.groupKey} className="bg-muted/30 hover:bg-muted/40 cursor-pointer border-b border-border/60 transition-all duration-200" onClick={() => toggleGroup(group.groupKey)}>
 <TableCell colSpan={visibleColumnCount} className="py-2">
 <div className="flex items-center gap-2 font-medium">
 {isCollapsed ? <ChevronRight className="h-4 w-4 text-muted-foreground shrink-0" /> : <ChevronDown className="h-4 w-4 text-muted-foreground shrink-0" />}
 {group.label}
 <span className="text-muted-foreground font-normal">({group.deployments.length})</span>
 </div>
 </TableCell>
 </TableRow>,
 ...(isCollapsed ? [] : group.deployments.map((item, idx) => {
 const StatusIcon = statusConfig[item.status]?.icon || Clock;
 const style = statusConfig[item.status];
 const key = `${item.namespace}/${item.name}`;
 const isSelected = selectedItems.has(key);
 const cpuVal = metricsMap[key]?.cpu ?? '-';
 const memVal = metricsMap[key]?.memory ?? '-';
 const cpuNum = parseCpu(cpuVal);
 const memNum = parseMemory(memVal);
 const cpuDataPoints = cpuNum != null ? Array(12).fill(cpuNum) : undefined;
 const memDataPoints = memNum != null ? Array(12).fill(memNum) : undefined;
 return (
 <tr key={key} className={cn(resourceTableRowClassName, getRowAnimationClass(item.uid), idx % 2 === 1 && 'bg-muted/5', isSelected && 'bg-primary/5')}>
 <TableCell onClick={(e) => { e.stopPropagation(); toggleSelection(item, e); }}><Checkbox checked={isSelected} tabIndex={-1} /></TableCell>
 {columnVisibility.isColumnVisible('name') && <ResizableTableCell columnId="name"><Link to={`/deployments/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate"><DeploymentIcon className="h-4 w-4 text-muted-foreground flex-shrink-0" /><span className="truncate">{item.name}</span></Link></ResizableTableCell>}
 {columnVisibility.isColumnVisible('namespace') && <ResizableTableCell columnId="namespace"><NamespaceBadge namespace={item.namespace} className="font-normal truncate block w-fit max-w-full" /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('status') && (
 <ResizableTableCell columnId="status">
 <div className="flex flex-col gap-0.5">
 <div className={cn('inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium truncate w-fit max-w-full', style.bg, style.color)}><StatusIcon className="h-3.5 w-3.5 flex-shrink-0" /><span className="truncate">{item.status}</span></div>
 {item.statusReason && (
 <span className="text-xs text-muted-foreground truncate max-w-[300px] leading-tight" title={item.statusReason}>
 {item.statusReason}
 </span>
 )}
 </div>
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('ready') && <ResizableTableCell columnId="ready" className="font-mono text-sm">{item.ready}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('upToDate') && <ResizableTableCell columnId="upToDate" className="font-mono text-sm">{item.upToDate}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('available') && <ResizableTableCell columnId="available" className="font-mono text-sm">{item.available}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('strategy') && <ResizableTableCell columnId="strategy"><Badge variant="secondary" className="font-mono text-xs truncate block w-fit max-w-full">{item.strategy}</Badge></ResizableTableCell>}
 {columnVisibility.isColumnVisible('maxSurge') && <ResizableTableCell columnId="maxSurge" className="font-mono text-xs">{item.maxSurge}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('maxUnavailable') && <ResizableTableCell columnId="maxUnavailable" className="font-mono text-xs">{item.maxUnavailable}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('revision') && <ResizableTableCell columnId="revision" className="font-mono text-xs">{item.revision}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('images') && <ResizableTableCell columnId="images" className="text-xs truncate max-w-[300px]" title={item.images.join(', ')}>{item.images.length ? item.images.join(', ') : '-'}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('cpu') && (
 <ResizableTableCell columnId="cpu">
 <MetricBar value={cpuVal} kind="cpu" />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('memory') && (
 <ResizableTableCell columnId="memory">
 <MetricBar value={memVal} kind="memory" />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('age') && <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap"><AgeCell age={item.age} timestamp={item.creationTimestamp} /></ResizableTableCell>}
 <TableCell>
 <DropdownMenu>
 <DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="press-effect h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="Deployment actions"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-52">
 <CopyNameDropdownItem name={item.name} namespace={item.namespace} />
 <DropdownMenuItem onClick={() => navigate(`/deployments/${item.namespace}/${item.name}`)} className="press-effect gap-2">View Details</DropdownMenuItem>
 <DropdownMenuItem
 onClick={() => {
 const cluster = getActiveCluster()?.id ?? '';
 useChatStore.getState().togglePanel(true);
 useAIContextStore.getState().setExplicit({ type: 'deployment', cluster, namespace: item.namespace, name: item.name });
 useChatStore.getState().setPrefilled(`Why is this deployment unhealthy?`);
 }}
 className="press-effect gap-2"
 >
 <Sparkles className="h-4 w-4" />Ask AI
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/pods?namespace=${item.namespace}&deployment=${item.name}`)} className="press-effect gap-2">View Pods</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => setScaleDialog({ open: true, item })} className="gap-2" disabled={!isConnected}><Scale className="h-4 w-4" />Scale</DropdownMenuItem>
 <DropdownMenuItem onClick={() => setRolloutDialog({ open: true, item })} className="gap-2" disabled={!isConnected}><History className="h-4 w-4" />Rollout Actions</DropdownMenuItem>
 {!item.paused && (
 <DropdownMenuItem
 className="gap-2"
 disabled={!isConnected}
 onClick={async () => {
 if (!isConnected) return;
 if (isBackendConfigured && clusterId) {
 await patchDeployment.mutateAsync({ name: item.name, namespace: item.namespace, patch: { spec: { paused: true } } });
 toast.success(`Deployment paused: ${item.name}`);
 refetch();
 } else {
 toast.error('Backend connection required to pause deployments.');
 }
 }}
 >
 <PauseCircle className="h-4 w-4" />Pause Rollout
 </DropdownMenuItem>
 )}
 {item.paused && (
 <DropdownMenuItem
 className="gap-2"
 disabled={!isConnected}
 onClick={async () => {
 if (!isConnected) return;
 if (isBackendConfigured && clusterId) {
 await patchDeployment.mutateAsync({ name: item.name, namespace: item.namespace, patch: { spec: { paused: false } } });
 toast.success(`Deployment resumed: ${item.name}`);
 refetch();
 } else {
 toast.error('Backend connection required to resume deployments.');
 }
 }}
 >
 <Activity className="h-4 w-4" />Resume Rollout
 </DropdownMenuItem>
 )}
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => navigate(`/deployments/${item.namespace}/${item.name}?tab=yaml`)} className="press-effect gap-2"><FileCode className="h-4 w-4" />Edit YAML / Download</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}><Trash2 className="h-4 w-4" />Delete</DropdownMenuItem>
 </DropdownMenuContent>
 </DropdownMenu>
 </TableCell>
 </tr>
 );
 })),
 ];
 })
 )}
 </TableBody>
 </Table>
 </ResizableTableProvider>
 </ResourceListTableToolbar>

 {showCreateWizard && (
 <ResourceCreator
 resourceKind="Deployment"
 defaultYaml={DEFAULT_YAMLS.Deployment}
 onClose={() => setShowCreateWizard(false)}
 onApply={async (yaml) => {
 try {
 await createResource.mutateAsync({ yaml });
 setShowCreateWizard(false);
 refetch();
 } catch (e) {
 // Error toast is handled by useCreateK8sResource
 }
 }}
 />
 )}
 <DeleteConfirmDialog open={deleteDialog.open} onOpenChange={(open) => setDeleteDialog({ open, item: open ? deleteDialog.item : null })} resourceType="Deployment" resourceName={deleteDialog.bulk ? `${selectedItems.size} deployments` : (deleteDialog.item?.name || '')} namespace={deleteDialog.bulk ? undefined : deleteDialog.item?.namespace} onConfirm={handleDelete} requireNameConfirmation={!deleteDialog.bulk} />
 {scaleDialog.item && (
 <ScaleDialog
 open={scaleDialog.open}
 onOpenChange={(open) => setScaleDialog({ open, item: open ? scaleDialog.item : null })}
 resourceType="Deployment"
 resourceName={scaleDialog.item.name}
 namespace={scaleDialog.item.namespace}
 currentReplicas={scaleDialog.item.replicas}
 onScale={async (r) => {
 if (!isConnected) {
 toast.error('Connect cluster to scale');
 return;
 }
 if (isBackendConfigured && clusterId) {
 await patchDeployment.mutateAsync({
 name: scaleDialog.item!.name,
 namespace: scaleDialog.item!.namespace,
 patch: { spec: { replicas: r } },
 });
 toast.success(`Scaled ${scaleDialog.item?.name} to ${r} replicas`);
 } else {
 if (!isBackendConfigured) {
 toast.error('Connect to Kubilitics backend in Settings to scale.');
 } else {
 toast.error('Select a cluster from the cluster list to perform this action.');
 }
 }
 setScaleDialog({ open: false, item: null });
 refetch();
 }}
 />
 )}
 {rolloutDialog.item && (
 <RolloutActionsDialog
 open={rolloutDialog.open}
 onOpenChange={(open) => setRolloutDialog({ open, item: open ? rolloutDialog.item : null })}
 resourceType="Deployment"
 resourceName={rolloutDialog.item.name}
 namespace={rolloutDialog.item.namespace}
 revisions={rolloutRevisionsForDialog}
 onRestart={async () => {
 if (!isConnected) {
 toast.error('Connect cluster to restart');
 return;
 }
 if (isBackendConfigured && clusterId) {
 const restartedAt = new Date().toISOString();
 await patchDeployment.mutateAsync({
 name: rolloutDialog.item!.name,
 namespace: rolloutDialog.item!.namespace,
 patch: {
 spec: {
 template: {
 metadata: {
 annotations: { 'kubectl.kubernetes.io/restartedAt': restartedAt },
 },
 },
 },
 },
 });
 toast.success(`Restarted ${rolloutDialog.item?.name}`);
 } else {
 if (!isBackendConfigured) {
 toast.error('Connect to Kubilitics backend in Settings to restart.');
 } else {
 toast.error('Select a cluster from the cluster list to perform this action.');
 }
 }
 setRolloutDialog({ open: false, item: null });
 refetch();
 }}
 onRollback={async (rev) => {
 if (!isConnected) {
 toast.error('Connect cluster to rollback');
 return;
 }
 if (!isBackendConfigured || !clusterId) {
 toast.error('Connect to Kubilitics backend and select a cluster to rollback.');
 return;
 }
 try {
 await postDeploymentRollback(backendBaseUrl, clusterId, rolloutDialog.item!.namespace, rolloutDialog.item!.name, { revision: rev });
 toast.success(`Rolled back ${rolloutDialog.item?.name} to revision ${rev}`);
 setRolloutDialog({ open: false, item: null });
 refetch();
 } catch (e: unknown) {
 const msg = e instanceof Error ? e.message : String(e);
 toast.error(msg ?? 'Rollback failed');
 throw e;
 }
 }}
 />
 )}
 </div>
 </PageLayout>
 );
}
