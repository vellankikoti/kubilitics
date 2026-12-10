import { useState, useMemo, useEffect } from 'react';
import { PageLayout } from '@/components/layout/PageLayout';
import { useDebouncedValue } from '@/hooks/useDebouncedValue';
import {
 Search, RefreshCw, MoreHorizontal, CheckCircle2, XCircle, Clock, Loader2, WifiOff, Plus,
 ChevronDown, ChevronRight, CheckSquare, Trash2, RotateCcw, History, Server, FileText, List, Layers, Box, SlidersHorizontal, Gauge,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Badge } from '@/components/ui/badge';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { ResizableTableProvider, ResizableTableHead, ResizableTableCell, type ResizableColumnConfig } from '@/components/ui/resizable-table';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, DropdownMenuSeparator } from '@/components/ui/dropdown-menu';
import { Checkbox } from '@/components/ui/checkbox';
import { cn } from '@/lib/utils';
import { Link, useNavigate } from 'react-router-dom';
import { useK8sResourceList, useServerPaginatedResourceList, useDeleteK8sResource, usePatchK8sResource, useCreateK8sResource, calculateAge, type KubernetesResource } from '@/hooks/useKubernetes';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { DeleteConfirmDialog, RolloutActionsDialog, MetricBar, parseCpu, parseMemory, calculatePodResourceMax } from '@/components/resources';
import { ResourceExportDropdown, ListViewSegmentedControl, ListPagination, PAGE_SIZE_OPTIONS, ResourceCommandBar, resourceTableRowClassName, ROW_MOTION, StatusPill, ListPageStatCard, ListPageHeader, TableColumnHeaderWithFilterAndSort, TableFilterCell, AgeCell, TableEmptyState, TableErrorState, ListPageLoadingShell, NamespaceBadge, ResourceListTableToolbar, BulkActionToolbar, NamespaceFilter } from '@/components/list';
import type { StatusPillVariant } from '@/components/list';
import { useTableFiltersAndSort, mapClientSortToServerSort, type ColumnConfig, type ServerSortField } from '@/hooks/useTableFiltersAndSort';
import { useNamespaceFilter } from '@/hooks/useNamespaceFilter';
import { useListSearchState } from '@/hooks/useListSearchState';
import { FULL_LIST_LIMIT } from '@/lib/listLimits';
import { useServerFacetState, serverFacetCard } from '@/hooks/useServerFacets';
import { useColumnVisibility } from '@/hooks/useColumnVisibility';
import { useWorkloadMetricsMap } from '@/hooks/useWorkloadMetricsMap';
import { getRowAnimationClass } from '@/hooks/useResourceLiveUpdates';
import { ResourceCreator, DEFAULT_YAMLS } from '@/components/editor';
import { toast } from '@/components/ui/sonner';
import { Progress } from '@/components/ui/progress';
import { DaemonSetIcon } from '@/components/icons/KubernetesIcons';
import { BulkActionBar, executeBulkOperation } from '@/components/resources';
import { useMultiSelect } from '@/hooks/useMultiSelect';

interface DaemonSetResource extends KubernetesResource {
 spec: {
 updateStrategy?: { type: string };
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
 status: { desiredNumberScheduled?: number; currentNumberScheduled?: number; numberReady?: number; numberAvailable?: number; updatedNumberScheduled?: number; numberMisscheduled?: number };
}

interface DaemonSet {
 uid?: string;
 name: string;
 namespace: string;
 status: 'Healthy' | 'Progressing' | 'Degraded';
 isUpdating: 'Yes' | 'No';
 desired: number;
 current: number;
 ready: number;
 available: number;
 updated: number;
 nodeCoveragePct: number;
 updateStrategy: string;
 nodeSelector: string;
 age: string;
 creationTimestamp?: string;
 cpu: string;
 memory: string;
}

const statusConfig = {
 Healthy: { icon: CheckCircle2, color: 'text-emerald-600', bg: 'bg-emerald-500/10' },
 Progressing: { icon: Clock, color: 'text-amber-600', bg: 'bg-amber-500/10' },
 Degraded: { icon: XCircle, color: 'text-rose-600', bg: 'bg-rose-500/10' },
};

const DAEMONSETS_TABLE_COLUMNS: ResizableColumnConfig[] = [
 { id: 'name', defaultWidth: 280, minWidth: 150 },
 { id: 'namespace', defaultWidth: 180, minWidth: 120 },
 { id: 'status', defaultWidth: 150, minWidth: 100 },
 { id: 'desired', defaultWidth: 100, minWidth: 70 },
 { id: 'current', defaultWidth: 100, minWidth: 70 },
 { id: 'ready', defaultWidth: 100, minWidth: 70 },
 { id: 'upToDate', defaultWidth: 100, minWidth: 70 },
 { id: 'available', defaultWidth: 100, minWidth: 70 },
 { id: 'nodeCoverage', defaultWidth: 160, minWidth: 100 },
 { id: 'updateStrategy', defaultWidth: 160, minWidth: 100 },
 { id: 'cpu', defaultWidth: 130, minWidth: 90 },
 { id: 'memory', defaultWidth: 130, minWidth: 90 },
 { id: 'age', defaultWidth: 110, minWidth: 80 },
];

const DAEMONSETS_COLUMNS_FOR_VISIBILITY = [
 { id: 'namespace', label: 'Namespace' },
 { id: 'status', label: 'Status' },
 { id: 'desired', label: 'Desired' },
 { id: 'current', label: 'Current' },
 { id: 'ready', label: 'Ready' },
 { id: 'upToDate', label: 'Up-to-date' },
 { id: 'available', label: 'Available' },
 { id: 'nodeCoverage', label: 'Node Coverage' },
 { id: 'updateStrategy', label: 'Update Strategy' },
 { id: 'cpu', label: 'CPU' },
 { id: 'memory', label: 'Memory' },
 { id: 'age', label: 'Age' },
];

const daemonSetStatusToVariant: Record<DaemonSet['status'], StatusPillVariant> = {
 Healthy: 'success',
 Progressing: 'warning',
 Degraded: 'error',
};

function transformResource(resource: DaemonSetResource): DaemonSet {
 const status = resource.status || {};
 const desired = status.desiredNumberScheduled || 0;
 const ready = status.numberReady || 0;
 const available = status.numberAvailable || 0;
 const updated = status.updatedNumberScheduled ?? status.currentNumberScheduled ?? 0;
 const nodeCoveragePct = desired > 0 ? Math.round((ready / desired) * 100) : 100;
 let dsStatus: DaemonSet['status'] = 'Healthy';
 if (ready === 0 && desired > 0) dsStatus = 'Degraded';
 else if (ready < desired) dsStatus = 'Progressing';
 return {
 uid: resource.metadata?.uid,
 name: resource.metadata?.name,
 namespace: resource.metadata?.namespace || 'default',
 status: dsStatus,
 isUpdating: desired > 0 && updated < desired ? 'Yes' : 'No',
 desired,
 current: status.currentNumberScheduled || 0,
 ready,
 available,
 updated,
 nodeCoveragePct,
 updateStrategy: resource.spec?.updateStrategy?.type ?? 'RollingUpdate',
 nodeSelector: 'all nodes',
 age: calculateAge(resource.metadata?.creationTimestamp),
 creationTimestamp: resource.metadata?.creationTimestamp,
 cpu: '-',
 memory: '-',
 };
}

type ListView = 'flat' | 'byNamespace';

export default function DaemonSets() {
 const navigate = useNavigate();
 const [searchQuery, setSearchQuery] = useListSearchState();
 // Standard list-page namespace-filter pattern (src/hooks/useNamespaceFilter.ts) —
 // multi-select, URL-persisted so it survives navigating away and back.
 const [selectedNamespaces, setSelectedNamespaces] = useNamespaceFilter();
 const [deleteDialog, setDeleteDialog] = useState<{ open: boolean; item: DaemonSet | null; bulk?: boolean }>({ open: false, item: null });
 const [rolloutDialog, setRolloutDialog] = useState<{ open: boolean; item: DaemonSet | null }>({ open: false, item: null });
 const [showCreateWizard, setShowCreateWizard] = useState(false);
 const [listView, setListView] = useState<ListView>('flat');
 const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(new Set());
 const multiSelect = useMultiSelect();
 const selectedItems = multiSelect.selectedIds;
 const [showTableFilters, setShowTableFilters] = useState(false);
 const [pageSize, setPageSize] = useState(10);
 const [pageIndex, setPageIndex] = useState(0);

 // Sort that gets pushed to the server. Defaults to "newest first".
 const [serverSort, setServerSort] = useState<{ sortBy: ServerSortField; sortOrder: 'asc' | 'desc' }>({
   sortBy: 'creationTimestamp',
   sortOrder: 'desc',
 });
 const debouncedSearch = useDebouncedValue(searchQuery, 250);
 const singleSelectedNamespaceForFetch = selectedNamespaces.size === 1 ? Array.from(selectedNamespaces)[0] : undefined;

 const { isConnected } = useConnectionStatus();

 // Full-set mode: once the whole list (up to FULL_LIST_LIMIT) has loaded, filter, sort,
 // count and page client-side so counters, column filters, sorting and search are all
 // correct across the CLUSTER — not just the 10 rows on screen. Server pagination remains
 // the first-paint path and the fallback for lists too large to load whole.
 const { data: fallbackData, isLoading: fallbackIsLoading, isError: fallbackIsError, isFetching: fallbackIsFetching, dataUpdatedAt: fallbackDataUpdatedAt, refetch: fallbackRefetch } = useK8sResourceList<DaemonSetResource>('daemonsets', undefined, {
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
 } = useServerPaginatedResourceList<DaemonSetResource>('daemonsets', singleSelectedNamespaceForFetch, {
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
 const rawItems: DaemonSetResource[] = useMemo(() => {
   if (serverMode) return isConnected ? serverItems : [];
   return isConnected && fallbackData ? (fallbackData.items ?? []) : [];
 }, [serverMode, serverItems, fallbackData, isConnected]);
 const deleteResource = useDeleteK8sResource('daemonsets');
 const patchDaemonSet = usePatchK8sResource('daemonsets');
 const createResource = useCreateK8sResource('daemonsets');

 const items: DaemonSet[] = useMemo(() => rawItems.map(transformResource), [rawItems]);


 const namespaces = useMemo(() => Array.from(new Set(items.map(i => i.namespace))).sort(), [items]);

 const itemsAfterSearchAndNs = useMemo(() => {
 if (serverMode) {
 // Server already handled search + single-namespace filter.
 return items;
 }
 return items.filter((item) => {
 const matchesSearch = item.name.toLowerCase().includes(searchQuery.toLowerCase()) || item.namespace.toLowerCase().includes(searchQuery.toLowerCase());
 const matchesNamespace = selectedNamespaces.size === 0 || selectedNamespaces.has(item.namespace);
 return matchesSearch && matchesNamespace;
 });
 }, [serverMode, items, searchQuery, selectedNamespaces]);

 const stats = useMemo(() => {
 // Every card counts exactly what its click filters (status / isUpdating),
 // so Fully + Partially + Not Ready always add up to Total.
 const fullyDeployed = itemsAfterSearchAndNs.filter(i => i.status === 'Healthy').length;
 const partiallyDeployed = itemsAfterSearchAndNs.filter(i => i.status === 'Progressing').length;
 const notReady = itemsAfterSearchAndNs.filter(i => i.status === 'Degraded').length;
 const updating = itemsAfterSearchAndNs.filter(i => i.isUpdating === 'Yes').length;
 const nodeCoverageAvg = itemsAfterSearchAndNs.length > 0 ? Math.round(itemsAfterSearchAndNs.reduce((s, i) => s + i.nodeCoveragePct, 0) / itemsAfterSearchAndNs.length) : 0;
 return {
 total: serverMode ? serverTotal : itemsAfterSearchAndNs.length,
 healthy: itemsAfterSearchAndNs.filter(i => i.status === 'Healthy').length,
 progressing: itemsAfterSearchAndNs.filter(i => i.status === 'Progressing').length,
 degraded: itemsAfterSearchAndNs.filter(i => i.status === 'Degraded').length,
 fullyDeployed,
 partiallyDeployed,
 notReady,
 updating,
 nodeCoverageAvg,
 };
 }, [itemsAfterSearchAndNs, serverMode, serverTotal]);

 const daemonSetsTableConfig: ColumnConfig<DaemonSet>[] = useMemo(() => [
 { columnId: 'name', getValue: (i) => i.name, sortable: true, filterable: true },
 { columnId: 'namespace', getValue: (i) => i.namespace, sortable: true, filterable: true },
 { columnId: 'status', getValue: (i) => i.status, sortable: true, filterable: true },
 { columnId: 'isUpdating', getValue: (i) => i.isUpdating, sortable: false, filterable: true },
 { columnId: 'desired', getValue: (i) => i.desired, sortable: true, filterable: false },
 { columnId: 'current', getValue: (i) => i.current, sortable: true, filterable: false },
 { columnId: 'ready', getValue: (i) => i.ready, sortable: true, filterable: false },
 { columnId: 'upToDate', getValue: (i) => i.updated, sortable: true, filterable: false },
 { columnId: 'available', getValue: (i) => i.available, sortable: true, filterable: false },
 { columnId: 'nodeCoverage', getValue: (i) => i.nodeCoveragePct, sortable: true, filterable: false },
 { columnId: 'updateStrategy', getValue: (i) => i.updateStrategy, sortable: true, filterable: true },
 { columnId: 'cpu', getValue: (i) => i.cpu, sortable: true, filterable: false },
 { columnId: 'memory', getValue: (i) => i.memory, sortable: true, filterable: false },
 {
   columnId: 'age',
   getValue: (i) => i.age,
   sortValue: (i) => -(i.creationTimestamp ? Date.parse(i.creationTimestamp) : 0),
   sortable: true,
   filterable: false,
 },
 ], []);

 const { filteredAndSortedItems: filteredItems, distinctValuesByColumn, valueCountsByColumn, columnFilters, setColumnFilter, sortKey, sortOrder, setSort, clearAllFilters, hasActiveFilters } = useTableFiltersAndSort(itemsAfterSearchAndNs, { columns: daemonSetsTableConfig, defaultSortKey: 'name', defaultSortOrder: 'asc' });

 // Push the user's column-header sort down to the server so pagination stays correct across pages.
 useEffect(() => {
   setServerSort(mapClientSortToServerSort(sortKey, sortOrder));
   setPageIndex(0);
 }, [sortKey, sortOrder]);

 const columnVisibility = useColumnVisibility({
 tableId: 'daemonsets',
 columns: DAEMONSETS_COLUMNS_FOR_VISIBILITY,
 alwaysVisible: ['name'],
 });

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
 const { metricsMap } = useWorkloadMetricsMap('daemonset', metricsEntries);

 // Calculate resource max values from daemonset pod template container limits/requests
 const daemonsetResourceMaxMap = useMemo(() => {
 const m: Record<string, { cpuMax?: number; memoryMax?: number }> = {};
 rawItems.forEach((dsResource) => {
 const key = `${dsResource.metadata?.namespace}/${dsResource.metadata?.name}`;
 const containers = dsResource.spec?.template?.spec?.containers || [];
 const cpuMax = calculatePodResourceMax(containers, 'cpu');
 const memoryMax = calculatePodResourceMax(containers, 'memory');
 if (cpuMax !== undefined || memoryMax !== undefined) {
 m[key] = { cpuMax, memoryMax };
 }
 });
 return m;
 }, [rawItems]);

 const groupedOnPage = useMemo(() => {
 if (listView !== 'byNamespace' || itemsOnPage.length === 0) return [];
 const map = new Map<string, DaemonSet[]>();
 for (const item of itemsOnPage) {
 const list = map.get(item.namespace) ?? [];
 list.push(item);
 map.set(item.namespace, list);
 }
 return Array.from(map.entries())
 .map(([label, list]) => ({ groupKey: `ns:${label}`, label, list }))
 .sort((a, b) => a.label.localeCompare(b.label));
 }, [listView, itemsOnPage]);

 useEffect(() => {
 if (!serverMode && safePageIndex !== pageIndex) setPageIndex(safePageIndex);
 }, [serverMode, safePageIndex, pageIndex]);

 const handlePageSizeChange = (size: number) => {
 setPageSize(size);
 setPageIndex(0);
 };

 const pagination = serverMode
 ? {
 ...serverPagination,
 rangeLabel: serverPagination.rangeLabel ?? (serverTotal === 0 ? 'No daemonsets' : undefined),
 }
 : {
 rangeLabel: totalFiltered > 0
 ? `Showing ${start + 1}–${Math.min(start + pageSize, totalFiltered)} of ${totalFiltered}`
 : 'No daemonsets',
 hasPrev: safePageIndex > 0,
 hasNext: start + pageSize < totalFiltered,
 onPrev: () => setPageIndex((i) => Math.max(0, i - 1)),
 onNext: () => setPageIndex((i) => Math.min(totalPages - 1, i + 1)),
 currentPage: safePageIndex + 1,
 totalPages: Math.max(1, totalPages),
 onPageChange: (p: number) => setPageIndex(Math.max(0, Math.min(p - 1, totalPages - 1))),
 };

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
 toast.error('Connect cluster to delete daemonsets');
 setDeleteDialog({ open: false, item: null });
 return;
 }
 if (deleteDialog.bulk && selectedItems.size > 0) {
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 if (n && ns) await deleteResource.mutateAsync({ name: n, namespace: ns });
 }
 toast.success(`Deleted ${selectedItems.size} daemonset(s)`);
 multiSelect.clearSelection();
 } else if (deleteDialog.item) {
 await deleteResource.mutateAsync({ name: deleteDialog.item.name, namespace: deleteDialog.item.namespace });
 toast.success(`DaemonSet ${deleteDialog.item.name} deleted`);
 }
 setDeleteDialog({ open: false, item: null });
 };

 const daemonSetExportConfig = {
 filenamePrefix: 'daemonsets',
 resourceLabel: 'daemonsets',
 getExportData: (d: DaemonSet) => ({ name: d.name, namespace: d.namespace, status: d.status, desired: d.desired, current: d.current, ready: d.ready, available: d.available, nodeSelector: d.nodeSelector, age: d.age }),
 csvColumns: [
 { label: 'Name', getValue: (d: DaemonSet) => d.name },
 { label: 'Namespace', getValue: (d: DaemonSet) => d.namespace },
 { label: 'Status', getValue: (d: DaemonSet) => d.status },
 { label: 'Desired', getValue: (d: DaemonSet) => d.desired },
 { label: 'Current', getValue: (d: DaemonSet) => d.current },
 { label: 'Ready', getValue: (d: DaemonSet) => d.ready },
 { label: 'Available', getValue: (d: DaemonSet) => d.available },
 { label: 'Age', getValue: (d: DaemonSet) => d.age },
 ],
 toK8sYaml: (d: DaemonSet) => `---
apiVersion: apps/v1
kind: DaemonSet
metadata:
 name: ${d.name}
 namespace: ${d.namespace}
spec:
 selector:
 matchLabels: {}
 template:
 metadata:
 labels: {}
 spec:
 containers: []
`,
 };

 const allItemKeys = useMemo(() => filteredItems.map(i => `${i.namespace}/${i.name}`), [filteredItems]);

 const toggleSelection = (item: DaemonSet, event?: React.MouseEvent) => {
 const key = `${item.namespace}/${item.name}`;
 if (event?.shiftKey) { multiSelect.toggleRange(key, allItemKeys); } else { multiSelect.toggle(key); }
 };
 const toggleAll = () => {
 if (multiSelect.isAllSelected(allItemKeys)) { multiSelect.clearSelection(); } else { multiSelect.selectAll(allItemKeys); }
 };

 const handleBulkDelete = async () => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await deleteResource.mutateAsync({ name, namespace: ns });
 });
 };

 const handleBulkRestart = async () => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchDaemonSet.mutateAsync({
 name, namespace: ns,
 patch: { spec: { template: { metadata: { annotations: { 'kubectl.kubernetes.io/restartedAt': new Date().toISOString() } } } } },
 });
 });
 };

 const handleBulkLabel = async (label: string) => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchDaemonSet.mutateAsync({ name, namespace: ns, patch: { metadata: { labels: { [label.split("=")[0]]: label.split("=")[1] } } } });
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

 return (
 <PageLayout label="DaemonSets">
 <div className="space-y-6">
 <ListPageHeader
 icon={<DaemonSetIcon className="h-6 w-6 text-primary" />}
 title="DaemonSets"
 resourceCount={filteredItems.length}
 subtitle={namespaces.length > 1 ? `across ${namespaces.length - 1} namespaces` : undefined}
 demoMode={!isConnected}
 dataUpdatedAt={dataUpdatedAt}
 isLoading={isLoading}
 onRefresh={() => refetch()}
 createLabel="Create DaemonSet"
 onCreate={() => setShowCreateWizard(true)}
 actions={
 <>
 <ResourceExportDropdown
 items={filteredItems}
 selectedKeys={selectedItems}
 getKey={(i) => `${i.namespace}/${i.name}`}
 config={daemonSetExportConfig}
 selectionLabel={selectedItems.size > 0 ? 'Selected daemonsets' : 'All visible daemonsets'}
 onToast={(msg, type) => (type === 'info' ? toast.info(msg) : toast.success(msg))}
 />
 {selectedItems.size > 0 && (
 <Button variant="destructive" size="sm" className="gap-2" onClick={() => setDeleteDialog({ open: true, item: null, bulk: true })}><Trash2 className="h-4 w-4" />Delete</Button>
 )}
 </>
 }
 leftExtra={selectedItems.size > 0 ? (
 <div className="flex items-center gap-2 ml-2 pl-2 border-l border-border">
 <span className="text-sm text-muted-foreground">{selectedItems.size} selected</span>
 <Button variant="ghost" size="sm" className="press-effect h-8" onClick={() => multiSelect.clearSelection()}>Clear</Button>
 </div>
 ) : undefined}
 />

 <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-4">
 <ListPageStatCard label="Total" value={stats.total} icon={DaemonSetIcon as unknown as React.ComponentType} iconColor="text-primary" selected={!columnFilters.status?.size && !columnFilters.isUpdating?.size} onClick={() => { setColumnFilter('status', null); setColumnFilter('isUpdating', null); }} className={cn(!columnFilters.status?.size && !columnFilters.isUpdating?.size && !isLoading && 'ring-2 ring-primary')} isLoading={isLoading || statsPending} {...fc('all')} />
 <ListPageStatCard label="Fully Deployed" value={stats.fullyDeployed} icon={CheckCircle2} iconColor="text-emerald-600" valueClassName="text-emerald-600" selected={columnFilters.status?.size === 1 && columnFilters.status.has('Healthy')} onClick={() => { setColumnFilter('isUpdating', null); setColumnFilter('status', new Set(['Healthy'])); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Healthy') && 'ring-2 ring-emerald-500')} isLoading={isLoading || statsPending} {...fc('healthy')} />
 <ListPageStatCard label="Partially Deployed" value={stats.partiallyDeployed} icon={Clock} iconColor="text-amber-600" valueClassName="text-amber-600" selected={columnFilters.status?.size === 1 && columnFilters.status.has('Progressing')} onClick={() => { setColumnFilter('isUpdating', null); setColumnFilter('status', new Set(['Progressing'])); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Progressing') && 'ring-2 ring-amber-500')} isLoading={isLoading || statsPending} {...fc('progressing')} />
 <ListPageStatCard label="Not Ready" value={stats.notReady} icon={XCircle} iconColor="text-rose-600" valueClassName="text-rose-600" selected={columnFilters.status?.size === 1 && columnFilters.status.has('Degraded')} onClick={() => { setColumnFilter('isUpdating', null); setColumnFilter('status', new Set(['Degraded'])); }} className={cn(columnFilters.status?.size === 1 && columnFilters.status.has('Degraded') && 'ring-2 ring-rose-500')} isLoading={isLoading || statsPending} {...fc('degraded')} />
 <ListPageStatCard label="Updating" value={stats.updating} icon={History} iconColor="text-purple-500" valueClassName="text-purple-600" selected={columnFilters.isUpdating?.size === 1 && columnFilters.isUpdating.has('Yes')} onClick={() => { setColumnFilter('status', null); setColumnFilter('isUpdating', new Set(['Yes'])); }} className={cn(columnFilters.isUpdating?.size === 1 && columnFilters.isUpdating.has('Yes') && 'ring-2 ring-purple-500')} isLoading={isLoading || statsPending} {...fc('updating')} />
 <ListPageStatCard label="Node Coverage" value={stats.nodeCoverageAvg + '%'} icon={Gauge} iconColor="text-cyan-500" valueClassName="text-cyan-600" isLoading={isLoading || statsPending} />
 </div>

 <BulkActionBar
 selectedCount={selectedItems.size}
 resourceName="daemonset"
 resourceType="daemonsets"
 onClearSelection={() => multiSelect.clearSelection()}
 onBulkDelete={handleBulkDelete}
 onBulkRestart={handleBulkRestart}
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
 <div className="relative w-full min-w-0">
 <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" />
 <Input
 placeholder="Search daemonsets..."
 value={searchQuery}
 onChange={(e) => setSearchQuery(e.target.value)}
 className="w-full h-10 pl-9 rounded-lg border border-border bg-background text-sm font-medium shadow-sm placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-primary/20 focus-visible:border-primary/50 transition-all"
 aria-label="Search daemonsets"
 />
 </div>
 }
 structure={
 <ListViewSegmentedControl
 value={listView}
 onChange={(v) => setListView(v as ListView)}
 options={[{ id: 'flat', label: 'Flat', icon: List }, { id: 'byNamespace', label: 'By Namespace', icon: Layers }]}
 label=""
 ariaLabel="List structure"
 />
 }
 className="mb-0"
 />
 }
 hasActiveFilters={hasActiveFilters}
 onClearAllFilters={clearAllFilters}
 showTableFilters={showTableFilters}
 onToggleTableFilters={() => setShowTableFilters((v) => !v)}
 columns={DAEMONSETS_COLUMNS_FOR_VISIBILITY}
 visibleColumns={columnVisibility.visibleColumns}
 onColumnToggle={columnVisibility.setColumnVisible}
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
 <DropdownMenuItem key={size} onClick={() => handlePageSizeChange(size)} className={cn(pageSize === size && 'bg-accent')}>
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
 <ResizableTableProvider tableId="daemonsets" columnConfig={DAEMONSETS_TABLE_COLUMNS}>
 <Table className="table-fixed" style={{ minWidth: 1740 }}>
 <TableHeader><TableRow className="bg-muted/50 hover:bg-muted/50 border-b-2 border-border">
 <TableHead className="w-10"><Checkbox checked={isAllSelected} onCheckedChange={toggleAll} aria-label="Select all daemonsets" className={cn(isSomeSelected && 'data-[state=checked]:bg-primary/50')} /></TableHead>
 <ResizableTableHead columnId="name">
 <TableColumnHeaderWithFilterAndSort columnId="name" label="Name" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="namespace">
 <TableColumnHeaderWithFilterAndSort columnId="namespace" label="Namespace" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="status">
 <TableColumnHeaderWithFilterAndSort columnId="status" label="Status" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="desired">
 <TableColumnHeaderWithFilterAndSort columnId="desired" label="Desired" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="current">
 <TableColumnHeaderWithFilterAndSort columnId="current" label="Current" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="ready">
 <TableColumnHeaderWithFilterAndSort columnId="ready" label="Ready" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="upToDate">
 <TableColumnHeaderWithFilterAndSort columnId="upToDate" label="Up-to-date" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="available">
 <TableColumnHeaderWithFilterAndSort columnId="available" label="Available" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="nodeCoverage">
 <TableColumnHeaderWithFilterAndSort columnId="nodeCoverage" label="Node Coverage" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="updateStrategy">
 <TableColumnHeaderWithFilterAndSort columnId="updateStrategy" label="Update Strategy" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="cpu" title="CPU">
 <TableColumnHeaderWithFilterAndSort columnId="cpu" label="CPU" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="memory" title="Memory">
 <TableColumnHeaderWithFilterAndSort columnId="memory" label="Memory" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <ResizableTableHead columnId="age">
 <TableColumnHeaderWithFilterAndSort columnId="age" label="Age" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 <TableHead className="w-12 text-center"><span className="sr-only">Actions</span><MoreHorizontal className="h-4 w-4 inline-block text-muted-foreground" aria-hidden /></TableHead>
 </TableRow>
 {showTableFilters && (
 <TableRow className="bg-muted/30 hover:bg-muted/30 border-b-2 border-border">
 <TableCell className="w-10 p-1.5" />
 <ResizableTableCell columnId="name" className="p-1.5">
 <TableFilterCell columnId="name" label="Name" distinctValues={distinctValuesByColumn.name ?? []} selectedFilterValues={columnFilters.name ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.name} />
 </ResizableTableCell>
 <ResizableTableCell columnId="namespace" className="p-1.5">
 <TableFilterCell columnId="namespace" label="Namespace" distinctValues={distinctValuesByColumn.namespace ?? []} selectedFilterValues={columnFilters.namespace ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.namespace} />
 </ResizableTableCell>
 <ResizableTableCell columnId="status" className="p-1.5">
 <TableFilterCell columnId="status" label="Status" distinctValues={distinctValuesByColumn.status ?? []} selectedFilterValues={columnFilters.status ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.status} />
 </ResizableTableCell>
 <ResizableTableCell columnId="desired" className="p-1.5" />
 <ResizableTableCell columnId="current" className="p-1.5" />
 <ResizableTableCell columnId="ready" className="p-1.5" />
 <ResizableTableCell columnId="upToDate" className="p-1.5" />
 <ResizableTableCell columnId="available" className="p-1.5" />
 <ResizableTableCell columnId="nodeCoverage" className="p-1.5" />
 <ResizableTableCell columnId="updateStrategy" className="p-1.5">
 <TableFilterCell columnId="updateStrategy" label="Update Strategy" distinctValues={distinctValuesByColumn.updateStrategy ?? []} selectedFilterValues={columnFilters.updateStrategy ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.updateStrategy} />
 </ResizableTableCell>
 <ResizableTableCell columnId="cpu" className="p-1.5" />
 <ResizableTableCell columnId="memory" className="p-1.5" />
 <ResizableTableCell columnId="age" className="p-1.5" />
 <TableCell className="w-12 p-1.5" />
 </TableRow>
 )}
 </TableHeader>
 <TableBody>
 {isLoading && isConnected && !isError ? (
 <ListPageLoadingShell columnCount={15} resourceName="daemon sets" isLoading={isLoading} onRetry={() => refetch()} />
 ) : isError ? (
 <TableRow>
 <TableCell colSpan={15} className="h-40 text-center">
 <TableErrorState onRetry={() => refetch()} />
 </TableCell>
 </TableRow>
 ) : itemsOnPage.length === 0 ? (
 <TableRow>
 <TableCell colSpan={15} className="h-40 text-center">
 <TableEmptyState
 icon={<Server className="h-8 w-8" />}
 title="No DaemonSets found"
 subtitle={searchQuery || hasActiveFilters ? 'Clear filters to see resources.' : 'Get started by creating a DaemonSet to run a pod on every node.'}
 hasActiveFilters={!!(searchQuery || hasActiveFilters)}
 onClearFilters={() => { setSearchQuery(''); clearAllFilters(); }}
 createLabel="Create DaemonSet"
 onCreate={() => setShowCreateWizard(true)}
 />
 </TableCell>
 </TableRow>
 ) : listView === 'flat' ? itemsOnPage.map((item, idx) => {
 const StatusIcon = statusConfig[item.status]?.icon || Clock;
 const key = `${item.namespace}/${item.name}`;
 const isSelected = selectedItems.has(key);
 const nodeCoverageVal = item.desired > 0 ? Math.round((item.ready / item.desired) * 100) : 0;
 const cpuVal = metricsMap[key]?.cpu ?? '-';
 const memVal = metricsMap[key]?.memory ?? '-';
 const cpuNum = parseCpu(cpuVal);
 const memNum = parseMemory(memVal);
 const cpuDataPoints = cpuNum != null ? Array(12).fill(cpuNum) : undefined;
 const memDataPoints = memNum != null ? Array(12).fill(memNum) : undefined;
 return (
 <tr key={key} className={cn(resourceTableRowClassName, getRowAnimationClass(item.uid), idx % 2 === 1 && 'bg-muted/5', isSelected && 'bg-primary/5')}>
 <TableCell><Checkbox checked={isSelected} onCheckedChange={() => toggleSelection(item)} /></TableCell>
 <ResizableTableCell columnId="name"><Link to={`/daemonsets/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate"><DaemonSetIcon className="h-4 w-4 text-muted-foreground flex-shrink-0" /><span className="truncate">{item.name}</span></Link></ResizableTableCell>
 <ResizableTableCell columnId="namespace"><NamespaceBadge namespace={item.namespace} className="font-normal truncate block w-fit max-w-full" /></ResizableTableCell>
 <ResizableTableCell columnId="status"><StatusPill label={item.status} variant={daemonSetStatusToVariant[item.status]} icon={StatusIcon} /></ResizableTableCell>
 <ResizableTableCell columnId="desired" className="font-mono text-sm">{item.desired}</ResizableTableCell>
 <ResizableTableCell columnId="current" className="font-mono text-sm">{item.current}</ResizableTableCell>
 <ResizableTableCell columnId="ready" className="font-mono text-sm">{item.ready}</ResizableTableCell>
 <ResizableTableCell columnId="upToDate" className="font-mono text-sm">{item.updated}</ResizableTableCell>
 <ResizableTableCell columnId="available" className="font-mono text-sm">{item.available}</ResizableTableCell>
 <ResizableTableCell columnId="nodeCoverage" className="min-w-0">
 <div className="flex items-center gap-2 min-w-0">
 <Progress value={nodeCoverageVal} className="h-1.5 w-10 flex-shrink-0" />
 <span className="tabular-nums text-sm">{item.ready}/{item.desired} nodes</span>
 </div>
 </ResizableTableCell>
 <ResizableTableCell columnId="updateStrategy"><Badge variant="secondary" className="font-mono text-xs truncate block w-fit max-w-full">{item.updateStrategy}</Badge></ResizableTableCell>
 <ResizableTableCell columnId="cpu">
 <MetricBar value={cpuVal} kind="cpu" max={daemonsetResourceMaxMap[key]?.cpuMax} />
 </ResizableTableCell>
 <ResizableTableCell columnId="memory">
 <MetricBar value={memVal} kind="memory" max={daemonsetResourceMaxMap[key]?.memoryMax} />
 </ResizableTableCell>
 <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap"><AgeCell age={item.age} timestamp={item.creationTimestamp} /></ResizableTableCell>
 <TableCell>
 <DropdownMenu><DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="press-effect h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="DaemonSet actions"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-48">
 <DropdownMenuItem onClick={() => navigate(`/daemonsets/${item.namespace}/${item.name}`)} className="press-effect gap-2">View Details</DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/pods?namespace=${item.namespace}`)} className="press-effect gap-2">View Pods</DropdownMenuItem>
 <DropdownMenuItem onClick={() => setRolloutDialog({ open: true, item })} className="gap-2" disabled={!isConnected}><RotateCcw className="h-4 w-4" />Restart</DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/daemonsets/${item.namespace}/${item.name}?tab=yaml`)} className="press-effect gap-2"><FileText className="h-4 w-4" />Download YAML</DropdownMenuItem>
 <DropdownMenuSeparator /><DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}><Trash2 className="h-4 w-4" />Delete</DropdownMenuItem>
 </DropdownMenuContent>
 </DropdownMenu>
 </TableCell>
 </tr>
 );
 }) : groupedOnPage.flatMap((group) => {
 const isCollapsed = collapsedGroups.has(group.groupKey);
 return [
 <TableRow key={group.groupKey} className="bg-muted/30 hover:bg-muted/40 cursor-pointer border-b border-border" onClick={() => toggleGroup(group.groupKey)}>
 <TableCell colSpan={15} className="py-2 font-medium">
 <div className="flex items-center gap-2">
 {isCollapsed ? <ChevronRight className="h-4 w-4 text-muted-foreground shrink-0" /> : <ChevronDown className="h-4 w-4 text-muted-foreground shrink-0" />}
 Namespace: {group.label}
 <span className="text-muted-foreground font-normal">({group.list.length})</span>
 </div>
 </TableCell>
 </TableRow>,
 ...(isCollapsed ? [] : group.list.map((item, idx) => {
 const StatusIcon = statusConfig[item.status]?.icon || Clock;
 const key = `${item.namespace}/${item.name}`;
 const isSelected = selectedItems.has(key);
 const nodeCoverageVal = item.desired > 0 ? Math.round((item.ready / item.desired) * 100) : 0;
 const cpuVal = metricsMap[key]?.cpu ?? '-';
 const memVal = metricsMap[key]?.memory ?? '-';
 const cpuNum = parseCpu(cpuVal);
 const memNum = parseMemory(memVal);
 const cpuDataPoints = cpuNum != null ? Array(12).fill(cpuNum) : undefined;
 const memDataPoints = memNum != null ? Array(12).fill(memNum) : undefined;
 return (
 <tr key={key} className={cn(resourceTableRowClassName, getRowAnimationClass(item.uid), idx % 2 === 1 && 'bg-muted/5', isSelected && 'bg-primary/5')}>
 <TableCell><Checkbox checked={isSelected} onCheckedChange={() => toggleSelection(item)} /></TableCell>
 <ResizableTableCell columnId="name"><Link to={`/daemonsets/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate"><DaemonSetIcon className="h-4 w-4 text-muted-foreground flex-shrink-0" /><span className="truncate">{item.name}</span></Link></ResizableTableCell>
 <ResizableTableCell columnId="namespace"><NamespaceBadge namespace={item.namespace} className="font-normal truncate block w-fit max-w-full" /></ResizableTableCell>
 <ResizableTableCell columnId="status"><StatusPill label={item.status} variant={daemonSetStatusToVariant[item.status]} icon={StatusIcon} /></ResizableTableCell>
 <ResizableTableCell columnId="desired" className="font-mono text-sm">{item.desired}</ResizableTableCell>
 <ResizableTableCell columnId="current" className="font-mono text-sm">{item.current}</ResizableTableCell>
 <ResizableTableCell columnId="ready" className="font-mono text-sm">{item.ready}</ResizableTableCell>
 <ResizableTableCell columnId="upToDate" className="font-mono text-sm">{item.updated}</ResizableTableCell>
 <ResizableTableCell columnId="available" className="font-mono text-sm">{item.available}</ResizableTableCell>
 <ResizableTableCell columnId="nodeCoverage" className="min-w-0">
 <div className="flex items-center gap-2 min-w-0">
 <Progress value={nodeCoverageVal} className="h-1.5 w-10 flex-shrink-0" />
 <span className="tabular-nums text-sm">{item.ready}/{item.desired} nodes</span>
 </div>
 </ResizableTableCell>
 <ResizableTableCell columnId="updateStrategy"><Badge variant="secondary" className="font-mono text-xs truncate block w-fit max-w-full">{item.updateStrategy}</Badge></ResizableTableCell>
 <ResizableTableCell columnId="cpu">
 <MetricBar value={cpuVal} kind="cpu" max={daemonsetResourceMaxMap[key]?.cpuMax} />
 </ResizableTableCell>
 <ResizableTableCell columnId="memory">
 <MetricBar value={memVal} kind="memory" max={daemonsetResourceMaxMap[key]?.memoryMax} />
 </ResizableTableCell>
 <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap"><AgeCell age={item.age} timestamp={item.creationTimestamp} /></ResizableTableCell>
 <TableCell>
 <DropdownMenu><DropdownMenuTrigger asChild><Button variant="ghost" size="icon" className="press-effect h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="DaemonSet actions"><MoreHorizontal className="h-4 w-4" /></Button></DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-48">
 <DropdownMenuItem onClick={() => navigate(`/daemonsets/${item.namespace}/${item.name}`)} className="press-effect gap-2">View Details</DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/pods?namespace=${item.namespace}`)} className="press-effect gap-2">View Pods</DropdownMenuItem>
 <DropdownMenuItem onClick={() => setRolloutDialog({ open: true, item })} className="gap-2" disabled={!isConnected}><RotateCcw className="h-4 w-4" />Restart</DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/daemonsets/${item.namespace}/${item.name}?tab=yaml`)} className="press-effect gap-2"><FileText className="h-4 w-4" />Download YAML</DropdownMenuItem>
 <DropdownMenuSeparator /><DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}><Trash2 className="h-4 w-4" />Delete</DropdownMenuItem>
 </DropdownMenuContent>
 </DropdownMenu>
 </TableCell>
 </tr>
 );
 })),
 ];
 })}
 </TableBody>
 </Table>
 </ResizableTableProvider>
 </ResourceListTableToolbar>

 {showCreateWizard && (
 <ResourceCreator
 resourceKind="DaemonSet"
 defaultYaml={DEFAULT_YAMLS.DaemonSet}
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
 <DeleteConfirmDialog open={deleteDialog.open} onOpenChange={(open) => setDeleteDialog({ open, item: open ? deleteDialog.item : null })} resourceType="DaemonSet" resourceName={deleteDialog.bulk ? `${selectedItems.size} daemonsets` : (deleteDialog.item?.name || '')} namespace={deleteDialog.bulk ? undefined : deleteDialog.item?.namespace} onConfirm={handleDelete} requireNameConfirmation={!deleteDialog.bulk} />
 {rolloutDialog.item && (
 <RolloutActionsDialog
 open={rolloutDialog.open}
 onOpenChange={(open) => setRolloutDialog({ open, item: open ? rolloutDialog.item : null })}
 resourceType="DaemonSet"
 resourceName={rolloutDialog.item.name}
 namespace={rolloutDialog.item.namespace}
 revisions={[]}
 onRestart={async () => {
 if (!isConnected) { toast.error('Connect cluster to restart'); return; }
 try {
 await patchDaemonSet.mutateAsync({
 name: rolloutDialog.item!.name,
 namespace: rolloutDialog.item!.namespace,
 patch: { spec: { template: { metadata: { annotations: { 'kubectl.kubernetes.io/restartedAt': new Date().toISOString() } } } } },
 });
 toast.success(`Restarted ${rolloutDialog.item?.name}`);
 setRolloutDialog({ open: false, item: null });
 refetch();
 } catch (e) {
 toast.error(e instanceof Error ? e.message : 'Failed to restart');
 }
 }}
 onRollback={() => { toast.info('DaemonSet does not support rollback to revision.'); setRolloutDialog({ open: false, item: null }); }}
 />
 )}
 </div>
 </PageLayout>
 );
}
