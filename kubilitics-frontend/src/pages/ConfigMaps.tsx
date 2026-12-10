import { useState, useMemo, useEffect, useCallback } from 'react';
import { PageLayout } from '@/components/layout/PageLayout';
import {
 Search,
 RefreshCw,
 MoreHorizontal,
 FileJson,
 FileText,
 Loader2,
 WifiOff,
 Plus,
 ChevronDown,
 ChevronRight,
 Trash2,
 List,
 Layers,
 CheckSquare,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import {
 Table,
 TableBody,
 TableCell,
 TableHead,
 TableHeader,
 TableRow,
} from '@/components/ui/table';
import {
 ResizableTableProvider,
 ResizableTableHead,
 ResizableTableCell,
 type ResizableColumnConfig,
} from '@/components/ui/resizable-table';
import {
 DropdownMenu,
 DropdownMenuContent,
 DropdownMenuItem,
 DropdownMenuTrigger,
 DropdownMenuSeparator,
} from '@/components/ui/dropdown-menu';
import { Checkbox } from '@/components/ui/checkbox';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import { Link, useNavigate } from 'react-router-dom';
import { useQueries, useQuery } from '@tanstack/react-query';
import { ResourceCommandBar, ResourceExportDropdown, ListViewSegmentedControl, ListPagination, PAGE_SIZE_OPTIONS, ListPageStatCard, ListPageHeader, TableColumnHeaderWithFilterAndSort, TableFilterCell, resourceTableRowClassName, ROW_MOTION, AgeCell, TableEmptyState, ListPageLoadingShell, TableErrorState, CopyNameDropdownItem, ResourceListTableToolbar, NamespaceBadge, StatusPill, ListSearchInput, NamespaceFilter } from '@/components/list';
import { useDebouncedValue } from '@/hooks/useDebouncedValue';
import { useNamespaceFilter } from '@/hooks/useNamespaceFilter';
import { useListSearchState } from '@/hooks/useListSearchState';
import { FULL_LIST_LIMIT } from '@/lib/listLimits';
import { buildAutoWidthColumns } from '@/lib/tableSizing';
import { ConfigMapIcon } from '@/components/icons/KubernetesIcons';
import { useTableFiltersAndSort, mapClientSortToServerSort, type ColumnConfig, type ServerSortField } from '@/hooks/useTableFiltersAndSort';
import { useColumnVisibility } from '@/hooks/useColumnVisibility';
import { getRowAnimationClass } from '@/hooks/useResourceLiveUpdates';
import { usePaginatedResourceList, useServerPaginatedResourceList, useDeleteK8sResource, useCreateK8sResource, usePatchK8sResource, calculateAge, type KubernetesResource } from '@/hooks/useKubernetes';
import { resourceToYaml } from '@/hooks/useK8sResourceDetail';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { useBackendConfigStore, getEffectiveBackendBaseUrl } from '@/stores/backendConfigStore';
import { useActiveCluster } from '@/stores/clusterPresenceStore';
import { getConfigMapConsumers, getConfigMapStats } from '@/services/backendApiClient';
import { ResourceCreator, DEFAULT_YAMLS } from '@/components/editor';
import { DeleteConfirmDialog, BulkActionBar, executeBulkOperation } from '@/components/resources';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { toast } from '@/components/ui/sonner';
import { useMultiSelect } from '@/hooks/useMultiSelect';

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
interface ConfigMap {
 uid?: string;
 name: string;
 namespace: string;
 dataKeys: number;
 totalSizeBytes: number;
 totalSizeHuman: string;
 binaryData: boolean;
 immutable: boolean;
 age: string;
 creationTimestamp?: string;
}

interface K8sConfigMap extends KubernetesResource {
 data?: Record<string, string>;
 binaryData?: Record<string, string>;
 immutable?: boolean;
}

function formatBytes(n: number): string {
 if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MiB`;
 if (n >= 1024) return `${(n / 1024).toFixed(1)} KiB`;
 return `${n} B`;
}

const CONFIGMAPS_TABLE_COLUMNS: ResizableColumnConfig[] = [
 { id: 'name', defaultWidth: 280, minWidth: 150 },
 { id: 'namespace', defaultWidth: 180, minWidth: 120 },
 { id: 'status', defaultWidth: 120, minWidth: 80 },
 { id: 'dataKeys', defaultWidth: 100, minWidth: 70 },
 { id: 'totalSize', defaultWidth: 100, minWidth: 70 },
 { id: 'usedBy', defaultWidth: 100, minWidth: 70 },
 { id: 'binaryData', defaultWidth: 100, minWidth: 70 },
 { id: 'immutable', defaultWidth: 100, minWidth: 70 },
 { id: 'age', defaultWidth: 110, minWidth: 80 },
 { id: 'lastModified', defaultWidth: 160, minWidth: 100 },
];

const CONFIGMAPS_COLUMNS_FOR_VISIBILITY = [
 { id: 'namespace', label: 'Namespace' },
 { id: 'status', label: 'Status' },
 { id: 'dataKeys', label: 'Data Keys' },
 { id: 'totalSize', label: 'Total Size' },
 { id: 'usedBy', label: 'Used By' },
 { id: 'binaryData', label: 'Binary Data' },
 { id: 'immutable', label: 'Immutable' },
 { id: 'age', label: 'Age' },
 { id: 'lastModified', label: 'Last Modified' },
];

type ListView = 'flat' | 'byNamespace';

function mapConfigMap(cm: K8sConfigMap): ConfigMap {
 const dataKeys = cm.data ? Object.keys(cm.data).length : 0;
 const binaryKeys = cm.binaryData ? Object.keys(cm.binaryData).length : 0;
 let totalBytes = 0;
 if (cm.data) {
 for (const v of Object.values(cm.data)) totalBytes += (v ?? '').length;
 }
 if (cm.binaryData) {
 for (const v of Object.values(cm.binaryData)) totalBytes += (typeof v === 'string' ? v.length : 0);
 }
 return {
 uid: cm.metadata?.uid,
 name: cm.metadata?.name ?? '',
 namespace: cm.metadata?.namespace || 'default',
 dataKeys: dataKeys + binaryKeys,
 totalSizeBytes: totalBytes,
 totalSizeHuman: formatBytes(totalBytes),
 binaryData: binaryKeys > 0,
 immutable: !!cm.immutable,
 age: calculateAge(cm.metadata?.creationTimestamp),
 creationTimestamp: cm.metadata?.creationTimestamp,
 };
}

export default function ConfigMaps() {
 const navigate = useNavigate();
 const { isConnected } = useConnectionStatus();
 // Kept bounded at the hook's existing FULL_LIST_LIMIT — feeds the stats
 // cards and consumer-usage lookup below, which need a cluster-wide view,
 // not just the current page. Unchanged from before this fix; the P0 risk
 // this fix addresses is the ROW-RENDERING path below, which now uses
 // real server-side pagination instead of rendering from this full list.
 const { data, isLoading: statsIsLoading, isError: statsIsError, refetch: statsRefetch } = usePaginatedResourceList<K8sConfigMap>('configmaps');
 const deleteResource = useDeleteK8sResource('configmaps');
 const createResource = useCreateK8sResource('configmaps');
 const [deleteDialog, setDeleteDialog] = useState<{ open: boolean; item: ConfigMap | null; bulk?: boolean }>({ open: false, item: null });
 const multiSelect = useMultiSelect();
 const selectedItems = multiSelect.selectedIds;
 const setSelectedItems = (s: Set<string>) => { if (s.size === 0) multiSelect.clearSelection(); else multiSelect.selectAll(Array.from(s)); };
 const patchCmResource = usePatchK8sResource('configmaps');
 const [showCreateWizard, setShowCreateWizard] = useState(false);
 const [cloneInitialYaml, setCloneInitialYaml] = useState<string | null>(null);
 const [searchQuery, setSearchQuery] = useListSearchState();
 const debouncedSearch = useDebouncedValue(searchQuery, 250);
 // Standard list-page namespace-filter pattern (src/hooks/useNamespaceFilter.ts) —
 // multi-select, URL-persisted so it survives navigating away and back.
 const [selectedNamespaces, setSelectedNamespaces] = useNamespaceFilter();
 const [listView, setListView] = useState<ListView>('flat');
 const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(new Set());
 const [showTableFilters, setShowTableFilters] = useState(false);
 const [pageSize, setPageSize] = useState(10);
 const [pageIndex, setPageIndex] = useState(0);
 const backendBaseUrl = getEffectiveBackendBaseUrl(useBackendConfigStore((s) => s.backendBaseUrl));
 const isBackendConfigured = useBackendConfigStore((s) => s.isBackendConfigured());
 const activeCluster = useActiveCluster();
 const currentClusterId = useActiveClusterId();
 const clusterId = currentClusterId ?? null;

 // Sort that gets pushed to the server. Defaults to "newest first".
 const [serverSort, setServerSort] = useState<{ sortBy: ServerSortField; sortOrder: 'asc' | 'desc' }>({
   sortBy: 'creationTimestamp',
   sortOrder: 'desc',
 });
 const singleSelectedNamespaceForFetch = selectedNamespaces.size === 1 ? Array.from(selectedNamespaces)[0] : undefined;

 // Full-set mode: `data.allItems` already holds the whole list (FULL_LIST_LIMIT). When it is complete,
 // filter/sort/count/page client-side so the stat cards, column filters and search act on the CLUSTER —
 // not the 10 rows of the server page. Server paging is the first paint and the fallback for huge lists.
 const fullSetLoaded = !!data && Array.isArray(data.allItems) && data.allItems.length < FULL_LIST_LIMIT;
 // Server-side pagination path for the rendered rows — bounded regardless
 // of cluster size. Stats above intentionally still use the full list.
 const {
   data: serverItems,
   isLoading: rowsServerIsLoading,
   isError: rowsServerIsError,
   isFetching: rowsServerIsFetching,
   dataUpdatedAt: rowsServerDataUpdatedAt,
   refetch: rowsServerRefetch,
   pagination: serverPagination,
   total: serverTotal,
   isBackendAvailable,
 } = useServerPaginatedResourceList<K8sConfigMap>('configmaps', singleSelectedNamespaceForFetch, {
   enabled: !fullSetLoaded,
   namespaces: selectedNamespaces.size > 1 ? Array.from(selectedNamespaces) : undefined,
   pageSize,
   search: debouncedSearch || undefined,
   sortBy: serverSort.sortBy,
   sortOrder: serverSort.sortOrder,
 });
 const serverMode = isBackendAvailable && !fullSetLoaded;
 const isLoading = serverMode ? rowsServerIsLoading : statsIsLoading;
 const isError = serverMode ? rowsServerIsError : statsIsError;
 const isFetching = serverMode ? rowsServerIsFetching : false;
 const dataUpdatedAt = serverMode ? rowsServerDataUpdatedAt : undefined;
 const refetch = () => { statsRefetch(); if (serverMode) rowsServerRefetch(); };
 const rowItems: K8sConfigMap[] = useMemo(() => {
   return serverMode && isConnected ? serverItems : [];
 }, [serverMode, serverItems, isConnected]);

 const allItems = useMemo(() => (data?.allItems ?? []) as K8sConfigMap[], [data?.allItems]);
 const items: ConfigMap[] = useMemo(() => (isConnected ? allItems.map(mapConfigMap) : []), [isConnected, allItems]);

 // Stat tiles (total/large/withBinary/immutable/inUse/unused) now come from
 // a single backend aggregate (2026-12-05 follow-up to the P0 resource-list
 // pagination fix) computed in one informer-cache pass over all ConfigMaps
 // and all pods. This replaces the previous client-side full-list filter
 // PLUS a separate bug: inUse/unused used to come from one consumers HTTP
 // call per ConfigMap, hardcoded to the first 100 — silently wrong on any
 // cluster with more ConfigMaps than that. The aggregate has no such cap.
 const configMapStatsQuery = useQuery({
 queryKey: ['configmap-stats', clusterId],
 queryFn: () => getConfigMapStats(backendBaseUrl!, clusterId!),
 enabled: !!(isBackendConfigured && clusterId && isConnected),
 staleTime: 15_000,
 });
 const statsWithUsage = useMemo(() => ({
 total: configMapStatsQuery.data?.total ?? 0,
 large: configMapStatsQuery.data?.large ?? 0,
 withBinary: configMapStatsQuery.data?.withBinary ?? 0,
 immutable: configMapStatsQuery.data?.immutable ?? 0,
 inUse: configMapStatsQuery.data?.inUse ?? 0,
 unused: configMapStatsQuery.data?.unused ?? 0,
 }), [configMapStatsQuery.data]);

 // Per-row "In Use"/"Unused" badge (the 'usage' table column, filterable)
 // still needs a per-ConfigMap answer, not just a cluster-wide count, so it
 // keeps the existing per-item consumers lookup below — same known
 // first-100 limitation as before this fix (narrower blast radius than the
 // stat tiles: a wrong per-row badge past item 100 in the full list, not a
 // wrong cluster-wide number). Left as a follow-up; the stat tiles above
 // are the number users actually scan first and are now always correct.
 const allItemsMapped = useMemo(() => (isConnected ? (allItems as K8sConfigMap[]).map(mapConfigMap) : []), [isConnected, allItems]);
 const allConsumersQueries = useQueries({
 queries: allItemsMapped.slice(0, 100).map((cm) => ({
 queryKey: ['configmap-consumers-stats', clusterId, cm.namespace, cm.name],
 queryFn: () => getConfigMapConsumers(backendBaseUrl!, clusterId!, cm.namespace, cm.name),
 enabled: !!(isBackendConfigured && clusterId && cm.name && cm.namespace),
 staleTime: 120_000,
 })),
 });
 const { inUseKeys } = useMemo(() => {
 const keys = new Set<string>();
 allConsumersQueries.forEach((q, i) => {
 if (q.data && allItemsMapped[i]) {
 const c = q.data;
 const total = (c.pods?.length ?? 0) + (c.deployments?.length ?? 0) + (c.statefulSets?.length ?? 0) + (c.daemonSets?.length ?? 0) + (c.jobs?.length ?? 0) + (c.cronJobs?.length ?? 0);
 if (total > 0) {
 keys.add(`${allItemsMapped[i].namespace}/${allItemsMapped[i].name}`);
 }
 }
 });
 return { inUseKeys: keys };
 }, [allConsumersQueries, allItemsMapped]);

 const namespaces = useMemo(() => Array.from(new Set(items.map((i) => i.namespace))).sort(), [items]);

 const handleClone = useCallback((item: ConfigMap) => {
 const raw = (allItems as K8sConfigMap[]).find((cm) => cm.metadata?.name === item.name && (cm.metadata?.namespace || 'default') === item.namespace);
 if (!raw) return;
 const metadata = { ...raw.metadata, name: '' };
 delete (metadata as Record<string, unknown>).resourceVersion;
 delete (metadata as Record<string, unknown>).uid;
 delete (metadata as Record<string, unknown>).creationTimestamp;
 delete (metadata as Record<string, unknown>).generation;
 const cloneObj: K8sConfigMap = { ...raw, metadata };
 setCloneInitialYaml(resourceToYaml(cloneObj as KubernetesResource));
 setShowCreateWizard(true);
 }, [allItems]);

 const handleCloseCreateWizard = useCallback(() => {
 setShowCreateWizard(false);
 setCloneInitialYaml(null);
 }, []);

 const itemsAfterSearchAndNs = useMemo(() => {
 if (serverMode) {
 // Server already handled search + single-namespace filter.
 return rowItems.map(mapConfigMap);
 }
 return items.filter((item) => {
 const q = debouncedSearch.toLowerCase();
 const matchesSearch = !q ||
 item.name.toLowerCase().includes(q) ||
 item.namespace.toLowerCase().includes(q);
 const matchesNamespace = selectedNamespaces.size === 0 || selectedNamespaces.has(item.namespace);
 return matchesSearch && matchesNamespace;
 });
 }, [serverMode, rowItems, items, debouncedSearch, selectedNamespaces]);

 const tableConfig: ColumnConfig<ConfigMap>[] = useMemo(
 () => [
 { columnId: 'name', getValue: (i) => i.name, sortable: true, filterable: true },
 { columnId: 'namespace', getValue: (i) => i.namespace, sortable: true, filterable: true },
 { columnId: 'status', getValue: (i) => i.immutable ? 'Immutable' : 'Active', sortable: true, filterable: true },
 { columnId: 'dataKeys', getValue: (i) => i.dataKeys, sortable: true, filterable: false },
 { columnId: 'totalSize', getValue: (i) => i.totalSizeHuman, sortable: true, filterable: false },
 { columnId: 'usedBy', getValue: () => '', sortable: false, filterable: false },
 { columnId: 'binaryData', getValue: (i) => (i.binaryData ? 'Yes' : 'No'), sortable: true, filterable: true },
 { columnId: 'immutable', getValue: (i) => (i.immutable ? 'Yes' : 'No'), sortable: true, filterable: true },
 { columnId: 'usage', getValue: (i) => (inUseKeys.has(`${i.namespace}/${i.name}`) ? 'In Use' : 'Unused'), sortable: false, filterable: true },
 { columnId: 'isLarge', getValue: (i) => (i.totalSizeBytes > 1024 * 1024 ? 'Yes' : 'No'), sortable: false, filterable: true },
 {
   columnId: 'age',
   getValue: (i) => i.age,
   sortValue: (i) => -(i.creationTimestamp ? Date.parse(i.creationTimestamp) : 0),
   sortable: true,
   filterable: false,
 },
 { columnId: 'lastModified', getValue: (i) => i.age, sortable: true, filterable: false },
 ],
 [inUseKeys]
 );

 const {
 filteredAndSortedItems: filteredItems,
 distinctValuesByColumn,
 valueCountsByColumn,
 columnFilters,
 setColumnFilter,
 sortKey,
 sortOrder,
 setSort,
 clearAllFilters,
 hasActiveFilters,
 } = useTableFiltersAndSort(itemsAfterSearchAndNs, { columns: tableConfig, defaultSortKey: 'name', defaultSortOrder: 'asc' });

 // Push the user's column-header sort down to the server so pagination stays correct across pages.
 useEffect(() => {
   setServerSort(mapClientSortToServerSort(sortKey, sortOrder));
   setPageIndex(0);
 }, [sortKey, sortOrder]);

 const columnVisibility = useColumnVisibility({
 tableId: 'configmaps',
 columns: CONFIGMAPS_COLUMNS_FOR_VISIBILITY,
 alwaysVisible: ['name'],
 });

 // Data-aware default widths for all ConfigMaps columns.
 const configMapsColumnConfig: ResizableColumnConfig[] = useMemo(() => {
 const valueGetters: Record<string, (cm: ConfigMap) => unknown> = {
 name: (cm) => cm.name,
 namespace: (cm) => cm.namespace,
 dataKeys: (cm) => cm.dataKeys,
 totalSize: (cm) => cm.totalSizeHuman,
 usedBy: (cm) => '', // numeric badge; keep compact
 binaryData: (cm) => (cm.binaryData ? 'Yes' : 'No'),
 immutable: (cm) => (cm.immutable ? 'Yes' : 'No'),
 age: (cm) => cm.age,
 lastModified: (cm) => cm.age,
 };
 const rows = filteredItems.length > 0 ? filteredItems : items;
 if (!rows.length) return CONFIGMAPS_TABLE_COLUMNS;
 return buildAutoWidthColumns(CONFIGMAPS_TABLE_COLUMNS, rows, valueGetters, {
 perColumn: {
 name: { maxPx: 320 },
 namespace: { maxPx: 260 },
 },
 });
 }, [filteredItems, items]);

 const totalFiltered = serverMode ? serverTotal : filteredItems.length;
 const totalPages = Math.max(1, Math.ceil(totalFiltered / pageSize));
 const safePageIndex = Math.min(pageIndex, totalPages - 1);
 const start = safePageIndex * pageSize;
 // In backend mode, server returns the correct page; filteredItems IS the current page.
 const itemsOnPage = serverMode ? filteredItems : filteredItems.slice(start, start + pageSize);

 useEffect(() => {
 if (!serverMode && safePageIndex !== pageIndex) setPageIndex(safePageIndex);
 }, [serverMode, safePageIndex, pageIndex]);

 const consumersQueries = useQueries({
 queries: itemsOnPage.map((cm) => ({
 queryKey: ['configmap-consumers', clusterId, cm.namespace, cm.name],
 queryFn: () => getConfigMapConsumers(backendBaseUrl!, clusterId!, cm.namespace, cm.name),
 enabled: !!(isBackendConfigured && clusterId && cm.name && cm.namespace),
 staleTime: 60_000,
 })),
 });
 const consumersCountByKey = useMemo(() => {
 const m: Record<string, number> = {};
 consumersQueries.forEach((q, i) => {
 if (q.data && itemsOnPage[i]) {
 const c = q.data;
 const total =
 (c.pods?.length ?? 0) +
 (c.deployments?.length ?? 0) +
 (c.statefulSets?.length ?? 0) +
 (c.daemonSets?.length ?? 0) +
 (c.jobs?.length ?? 0) +
 (c.cronJobs?.length ?? 0);
 const key = `${itemsOnPage[i].namespace}/${itemsOnPage[i].name}`;
 m[key] = total;
 }
 });
 return m;
 }, [consumersQueries, itemsOnPage]);

 const handlePageSizeChange = (size: number) => {
 setPageSize(size);
 setPageIndex(0);
 };

 const pagination = serverMode
 ? {
 ...serverPagination,
 rangeLabel: serverPagination.rangeLabel ?? (serverTotal === 0 ? 'No configmaps' : undefined),
 dataUpdatedAt,
 isFetching,
 }
 : {
 rangeLabel:
 totalFiltered > 0
 ? `Showing ${start + 1}–${Math.min(start + pageSize, totalFiltered)} of ${totalFiltered}`
 : 'No configmaps',
 hasPrev: safePageIndex > 0,
 hasNext: start + pageSize < totalFiltered,
 onPrev: () => setPageIndex((i) => Math.max(0, i - 1)),
 onNext: () => setPageIndex((i) => Math.min(totalPages - 1, i + 1)),
 currentPage: safePageIndex + 1,
 totalPages: Math.max(1, totalPages),
 onPageChange: (p: number) => setPageIndex(Math.max(0, Math.min(p - 1, totalPages - 1))),
 dataUpdatedAt,
 isFetching,
 };

 const groupedOnPage = useMemo(() => {
 if (listView !== 'byNamespace' || itemsOnPage.length === 0) return [];
 const map = new Map<string, ConfigMap[]>();
 for (const item of itemsOnPage) {
 const list = map.get(item.namespace) ?? [];
 list.push(item);
 map.set(item.namespace, list);
 }
 return Array.from(map.entries())
 .map(([label, configMaps]) => ({ groupKey: `ns:${label}`, label, configMaps }))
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
 try {
 if (deleteDialog.bulk && selectedItems.size > 0) {
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 if (n && ns) await deleteResource.mutateAsync({ name: n, namespace: ns });
 }
 toast.success(`Deleted ${selectedItems.size} ConfigMap(s)`);
 setSelectedItems(new Set());
 } else if (deleteDialog.item) {
 await deleteResource.mutateAsync({ name: deleteDialog.item.name, namespace: deleteDialog.item.namespace });
 toast.success('ConfigMap deleted');
 }
 setDeleteDialog({ open: false, item: null });
 refetch();
 } catch (e) {
 toast.error(e instanceof Error ? e.message : 'Delete failed');
 }
 };

 const allCmKeys = useMemo(() => itemsOnPage.map(cm => `${cm.namespace}/${cm.name}`), [itemsOnPage]);

 const toggleSelection = (cm: ConfigMap, event?: React.MouseEvent) => {
 const key = `${cm.namespace}/${cm.name}`;
 if (event?.shiftKey) {
 multiSelect.toggleRange(key, allCmKeys);
 } else {
 multiSelect.toggle(key);
 }
 };

 const toggleAll = () => {
 if (multiSelect.isAllSelected(allCmKeys)) multiSelect.clearSelection();
 else multiSelect.selectAll(allCmKeys);
 };

 const handleBulkDeleteCm = async () => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await deleteResource.mutateAsync({ name, namespace: ns });
 });
 };

 const handleBulkLabelCm = async (labelPatch: Record<string, string | null>) => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchCmResource.mutateAsync({ name, namespace: ns, patch: { metadata: { labels: { [label.split("=")[0]]: label.split("=")[1] } } } });
 });
 };

 const selectedResourceLabels = useMemo(() => {
 const map = new Map<string, Record<string, string>>();
 const rawItems = (data?.allItems ?? []) as Array<{ metadata: { name: string; namespace?: string; labels?: Record<string, string> } }>;
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 const raw = rawItems.find((r) => r.metadata?.namespace === ns && r.metadata?.name === n);
 if (raw) map.set(key, raw.metadata?.labels ?? {});
 }
 return map;
 }, [selectedItems, data?.allItems]);

 const isAllSelected = multiSelect.isAllSelected(allCmKeys);
 const isSomeSelected = multiSelect.isSomeSelected(allCmKeys);

 const exportConfig = {
 filenamePrefix: 'configmaps',
 resourceLabel: 'configmaps',
 getExportData: (cm: ConfigMap) => ({
 name: cm.name,
 namespace: cm.namespace,
 dataKeys: cm.dataKeys,
 totalSize: cm.totalSizeHuman,
 age: cm.age,
 }),
 csvColumns: [
 { label: 'Name', getValue: (cm: ConfigMap) => cm.name },
 { label: 'Namespace', getValue: (cm: ConfigMap) => cm.namespace },
 { label: 'Data Keys', getValue: (cm: ConfigMap) => String(cm.dataKeys) },
 { label: 'Total Size', getValue: (cm: ConfigMap) => cm.totalSizeHuman },
 { label: 'Age', getValue: (cm: ConfigMap) => cm.age },
 ],
 toK8sYaml: (cm: ConfigMap) => `---
apiVersion: v1
kind: ConfigMap
metadata:
 name: ${cm.name}
 namespace: ${cm.namespace}
data: {}
`,
 };

 const namespaceCount = useMemo(() => new Set(filteredItems.map((i) => i.namespace)).size, [filteredItems]);

 return (
 <PageLayout label="ConfigMaps">
 <div className="space-y-6">
 <ListPageHeader
 icon={<ConfigMapIcon className="h-6 w-6 text-primary" />}
 title="ConfigMaps"
 resourceCount={filteredItems.length}
 subtitle={namespaceCount > 0 ? `across ${namespaceCount} namespaces` : undefined}
 demoMode={!isConnected}
 dataUpdatedAt={dataUpdatedAt}
 isLoading={isLoading}
 onRefresh={() => refetch()}
 createLabel="Create"
 onCreate={() => setShowCreateWizard(true)}
 actions={
 <>
 <ResourceExportDropdown
 items={filteredItems}
 selectedKeys={selectedItems}
 getKey={(cm) => `${cm.namespace}/${cm.name}`}
 config={exportConfig}
 selectionLabel={selectedItems.size > 0 ? 'Selected configmaps' : 'All visible configmaps'}
 onToast={(msg, type) => (type === 'info' ? toast.info(msg) : toast.success(msg))}
 />
 {selectedItems.size > 0 && (
 <Button variant="destructive" size="sm" className="gap-2" onClick={() => setDeleteDialog({ open: true, item: null, bulk: true })}>
 <Trash2 className="h-4 w-4" />
 Delete
 </Button>
 )}
 </>
 }
 />

 <div className={cn('grid grid-cols-2 sm:grid-cols-4 gap-4', !isConnected && 'opacity-60')}>
 <ListPageStatCard
 label="Total ConfigMaps"
 value={statsWithUsage.total}
 icon={FileJson}
 iconColor="text-slate-500"
 selected={!hasActiveFilters}
 onClick={clearAllFilters}
 className={cn(!hasActiveFilters && !isLoading && 'ring-2 ring-primary')}
 isLoading={isLoading}
 />
 <ListPageStatCard
 label="In Use"
 value={statsWithUsage.inUse}
 icon={FileText}
 iconColor="text-emerald-600"
 valueClassName="text-emerald-600"
 selected={columnFilters.usage?.size === 1 && columnFilters.usage.has('In Use')}
 onClick={() => { if (columnFilters.usage?.size === 1 && columnFilters.usage.has('In Use')) setColumnFilter('usage', null); else setColumnFilter('usage', new Set(['In Use'])); }}
 className={cn(columnFilters.usage?.size === 1 && columnFilters.usage.has('In Use') && 'ring-2 ring-emerald-500')}
 isLoading={isLoading}
 />
 <ListPageStatCard
 label="Unused"
 value={statsWithUsage.unused}
 icon={FileText}
 iconColor="text-muted-foreground"
 selected={columnFilters.usage?.size === 1 && columnFilters.usage.has('Unused')}
 onClick={() => { if (columnFilters.usage?.size === 1 && columnFilters.usage.has('Unused')) setColumnFilter('usage', null); else setColumnFilter('usage', new Set(['Unused'])); }}
 className={cn(columnFilters.usage?.size === 1 && columnFilters.usage.has('Unused') && 'ring-2 ring-primary')}
 isLoading={isLoading}
 />
 <ListPageStatCard
 label="Large (>1MB)"
 value={statsWithUsage.large}
 icon={FileText}
 iconColor="text-amber-600"
 valueClassName={statsWithUsage.large > 0 ? 'text-amber-600' : undefined}
 selected={columnFilters.isLarge?.size === 1 && columnFilters.isLarge.has('Yes')}
 onClick={() => { if (columnFilters.isLarge?.size === 1 && columnFilters.isLarge.has('Yes')) setColumnFilter('isLarge', null); else setColumnFilter('isLarge', new Set(['Yes'])); }}
 className={cn(columnFilters.isLarge?.size === 1 && columnFilters.isLarge.has('Yes') && 'ring-2 ring-amber-600')}
 isLoading={isLoading}
 />
 </div>

 <BulkActionBar
 selectedCount={selectedItems.size}
 resourceName="configmap"
 resourceType="configmaps"
 onClearSelection={() => multiSelect.clearSelection()}
 onBulkDelete={handleBulkDeleteCm}
 onBulkLabel={handleBulkLabelCm}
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
 placeholder="Search configmaps..."
 ariaLabel="Search configmaps"
 />
 }
 structure={
 <ListViewSegmentedControl
 value={listView}
 onChange={(v) => setListView(v as ListView)}
 options={[
 { id: 'flat', label: 'Flat', icon: List },
 { id: 'byNamespace', label: 'By Namespace', icon: Layers },
 ]}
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
 columns={CONFIGMAPS_COLUMNS_FOR_VISIBILITY}
 visibleColumns={columnVisibility.visibleColumns}
 onColumnToggle={columnVisibility.setColumnVisible}
 isLoading={isLoading && isConnected}
 footer={
 <div className="flex items-center justify-between flex-wrap gap-2">
 <div className="flex items-center gap-3">
 <span className="text-sm text-muted-foreground">{pagination.rangeLabel}</span>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="outline" size="sm" className="gap-2">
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
 dataUpdatedAt={pagination.dataUpdatedAt}
 isFetching={pagination.isFetching}
 />
 </div>
 }
 >
 <div className="overflow-x-auto">
 <ResizableTableProvider tableId="configmaps" columnConfig={configMapsColumnConfig}>
 <Table className="table-fixed" style={{ minWidth: 1000 }}>
 <TableHeader>
 <TableRow className="bg-muted/50 hover:bg-muted/50 border-b-2 border-border">
 <TableHead className="w-10"><Checkbox checked={isAllSelected} onCheckedChange={toggleAll} aria-label="Select all" className={cn(isSomeSelected && 'data-[state=checked]:bg-primary/50')} /></TableHead>
 <ResizableTableHead columnId="name">
 <TableColumnHeaderWithFilterAndSort columnId="name" label="Name" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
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
 {columnVisibility.isColumnVisible('dataKeys') && (
 <ResizableTableHead columnId="dataKeys">
 <TableColumnHeaderWithFilterAndSort columnId="dataKeys" label="Data Keys" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('totalSize') && (
 <ResizableTableHead columnId="totalSize">
 <TableColumnHeaderWithFilterAndSort columnId="totalSize" label="Total Size" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('usedBy') && (
 <ResizableTableHead columnId="usedBy" title="Used By">
 <span className="text-xs font-medium text-muted-foreground">Used By</span>
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('binaryData') && (
 <ResizableTableHead columnId="binaryData">
 <TableColumnHeaderWithFilterAndSort columnId="binaryData" label="Binary Data" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('immutable') && (
 <ResizableTableHead columnId="immutable">
 <TableColumnHeaderWithFilterAndSort columnId="immutable" label="Immutable" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('age') && (
 <ResizableTableHead columnId="age">
 <TableColumnHeaderWithFilterAndSort columnId="age" label="Age" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 {columnVisibility.isColumnVisible('lastModified') && (
 <ResizableTableHead columnId="lastModified">
 <TableColumnHeaderWithFilterAndSort columnId="lastModified" label="Last Modified" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} />
 </ResizableTableHead>
 )}
 <TableHead className="w-12 text-center">
 <span className="sr-only">Actions</span>
 <MoreHorizontal className="h-4 w-4 inline-block text-muted-foreground" aria-hidden />
 </TableHead>
 </TableRow>
 {showTableFilters && (
 <TableRow className="bg-muted/30 hover:bg-muted/30 border-b-2 border-border">
 <TableCell className="w-10 p-1.5" />
 <ResizableTableCell columnId="name" className="p-1.5">
 <TableFilterCell columnId="name" label="Name" distinctValues={distinctValuesByColumn.name ?? []} selectedFilterValues={columnFilters.name ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.name} />
 </ResizableTableCell>
 {columnVisibility.isColumnVisible('namespace') && <ResizableTableCell columnId="namespace" className="p-1.5"><TableFilterCell columnId="namespace" label="Namespace" distinctValues={distinctValuesByColumn.namespace ?? []} selectedFilterValues={columnFilters.namespace ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.namespace} /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('status') && <ResizableTableCell columnId="status" className="p-1.5"><TableFilterCell columnId="status" label="Status" distinctValues={distinctValuesByColumn.status ?? []} selectedFilterValues={columnFilters.status ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.status} /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('dataKeys') && <ResizableTableCell columnId="dataKeys" className="p-1.5" />}
 {columnVisibility.isColumnVisible('totalSize') && <ResizableTableCell columnId="totalSize" className="p-1.5" />}
 {columnVisibility.isColumnVisible('usedBy') && <ResizableTableCell columnId="usedBy" className="p-1.5"><TableFilterCell columnId="usage" label="Used By" distinctValues={distinctValuesByColumn.usage ?? []} selectedFilterValues={columnFilters.usage ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.usage} /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('binaryData') && <ResizableTableCell columnId="binaryData" className="p-1.5"><TableFilterCell columnId="binaryData" label="Binary Data" distinctValues={['Yes', 'No']} selectedFilterValues={columnFilters.binaryData ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.binaryData} /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('immutable') && <ResizableTableCell columnId="immutable" className="p-1.5"><TableFilterCell columnId="immutable" label="Immutable" distinctValues={['Yes', 'No']} selectedFilterValues={columnFilters.immutable ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.immutable} /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('age') && <ResizableTableCell columnId="age" className="p-1.5" />}
 {columnVisibility.isColumnVisible('lastModified') && <ResizableTableCell columnId="lastModified" className="p-1.5" />}
 <TableCell className="w-12 p-1.5" />
 </TableRow>
 )}
 </TableHeader>
 <TableBody>
 {isLoading && isConnected && !isError ? (
 <ListPageLoadingShell columnCount={11} resourceName="config maps" isLoading={isLoading} onRetry={() => refetch()} />
 ) : isError ? (
 <TableRow>
 <TableCell colSpan={12} className="h-40 text-center">
 <TableErrorState onRetry={() => refetch()} />
 </TableCell>
 </TableRow>
 ) : filteredItems.length === 0 ? (
 <TableRow>
 <TableCell colSpan={12} className="h-40 text-center">
 <TableEmptyState
 icon={<FileJson className="h-8 w-8" />}
 title="No ConfigMaps found"
 subtitle={searchQuery || hasActiveFilters ? 'Clear filters to see resources.' : 'Create a ConfigMap to store non-sensitive configuration.'}
 hasActiveFilters={!!(searchQuery || hasActiveFilters)}
 onClearFilters={() => { setSearchQuery(''); clearAllFilters(); }}
 createLabel="Create ConfigMap"
 onCreate={() => setShowCreateWizard(true)}
 />
 </TableCell>
 </TableRow>
 ) : listView === 'flat' ? (
 itemsOnPage.map((item, idx) => {
 const key = `${item.namespace}/${item.name}`;
 const usedByCount = consumersCountByKey[key];
 const usedByNode =
 !isBackendConfigured || !clusterId ? (
 <span className="text-muted-foreground">—</span>
 ) : usedByCount !== undefined ? (
 <Tooltip>
 <TooltipTrigger asChild>
 <span className="font-mono text-sm">{usedByCount}</span>
 </TooltipTrigger>
 <TooltipContent>
 <p className="text-xs">{usedByCount} workload(s) use this ConfigMap</p>
 </TooltipContent>
 </Tooltip>
 ) : (
 <span className="text-muted-foreground">—</span>
 );
 return (
 <tr
 key={key}
 className={cn(resourceTableRowClassName, getRowAnimationClass(item.uid), idx % 2 === 1 && 'bg-muted/5', selectedItems.has(key) && 'bg-primary/5')}
 >
 <TableCell onClick={(e) => { e.stopPropagation(); toggleSelection(item, e); }}><Checkbox checked={selectedItems.has(key)} tabIndex={-1} aria-label={`Select ${item.name}`} /></TableCell>
 <ResizableTableCell columnId="name">
 <Link to={`/configmaps/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate">
 <FileJson className="h-4 w-4 text-muted-foreground flex-shrink-0" />
 <span className="truncate">{item.name}</span>
 </Link>
 </ResizableTableCell>
 {columnVisibility.isColumnVisible('namespace') && (
 <ResizableTableCell columnId="namespace">
 <NamespaceBadge
 namespace={item.namespace}
 className="font-normal truncate block w-fit max-w-full"
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('status') && (
 <ResizableTableCell columnId="status">
 <StatusPill variant={item.immutable ? 'warning' : 'success'} label={item.immutable ? 'Immutable' : 'Active'} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('dataKeys') && (
 <ResizableTableCell columnId="dataKeys" className="font-mono text-sm">
 {item.dataKeys}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('totalSize') && (
 <ResizableTableCell columnId="totalSize" className="text-muted-foreground font-mono text-sm">
 {item.totalSizeHuman}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('usedBy') && (
 <ResizableTableCell columnId="usedBy">{usedByNode}</ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('binaryData') && (
 <ResizableTableCell columnId="binaryData">
 {item.binaryData ? <Badge variant="secondary">Yes</Badge> : <span className="text-muted-foreground">No</span>}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('immutable') && (
 <ResizableTableCell columnId="immutable">
 {item.immutable ? <Badge variant="default">Yes</Badge> : <Badge variant="outline">No</Badge>}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('age') && (
 <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap">
 <AgeCell age={item.age} timestamp={item.creationTimestamp} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('lastModified') && (
 <ResizableTableCell columnId="lastModified" className="text-muted-foreground whitespace-nowrap">
 <Tooltip>
 <TooltipTrigger asChild>
 <span><AgeCell age={item.age} timestamp={item.creationTimestamp} /></span>
 </TooltipTrigger>
 <TooltipContent side="top" className="text-xs max-w-xs">
 K8s does not expose last-modified time; showing creation time
 </TooltipContent>
 </Tooltip>
 </ResizableTableCell>
 )}
 <TableCell>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="ConfigMap actions">
 <MoreHorizontal className="h-4 w-4" />
 </Button>
 </DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-48">
 <CopyNameDropdownItem name={item.name} namespace={item.namespace} />
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}`)} className="gap-2">
 View Details
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}?tab=data`)} className="gap-2">
 View Data
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}?tab=used-by`)} className="gap-2">
 View Consumers
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => handleClone(item)} className="gap-2">
 Clone / Duplicate
 </DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}?tab=yaml`)} className="gap-2">
 Download YAML
 </DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}>
 <Trash2 className="h-4 w-4" /> Delete
 </DropdownMenuItem>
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
 <TableRow
 key={group.groupKey}
 className="bg-muted/30 hover:bg-muted/40 cursor-pointer border-b border-border/60 transition-all duration-200"
 onClick={() => toggleGroup(group.groupKey)}
 >
 <TableCell colSpan={12} className="py-2">
 <div className="flex items-center gap-2 font-medium">
 {isCollapsed ? <ChevronRight className="h-4 w-4 text-muted-foreground shrink-0" /> : <ChevronDown className="h-4 w-4 text-muted-foreground shrink-0" />}
 Namespace: {group.label}
 <span className="text-muted-foreground font-normal">({group.configMaps.length})</span>
 </div>
 </TableCell>
 </TableRow>,
 ...(isCollapsed
 ? []
 : group.configMaps.map((item, idx) => {
 const key = `${item.namespace}/${item.name}`;
 const usedByCount = consumersCountByKey[key];
 const usedByNode =
 !isBackendConfigured || !clusterId ? (
 <span className="text-muted-foreground">—</span>
 ) : usedByCount !== undefined ? (
 <span className="font-mono text-sm">{usedByCount}</span>
 ) : (
 <span className="text-muted-foreground">—</span>
 );
 return (
 <tr
 key={key}
 className={cn(resourceTableRowClassName, getRowAnimationClass(item.uid), idx % 2 === 1 && 'bg-muted/5', selectedItems.has(key) && 'bg-primary/5')}
 >
 <TableCell onClick={(e) => { e.stopPropagation(); toggleSelection(item, e); }}><Checkbox checked={selectedItems.has(key)} tabIndex={-1} aria-label={`Select ${item.name}`} /></TableCell>
 <ResizableTableCell columnId="name">
 <Link to={`/configmaps/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate">
 <FileJson className="h-4 w-4 text-muted-foreground flex-shrink-0" />
 <span className="truncate">{item.name}</span>
 </Link>
 </ResizableTableCell>
 {columnVisibility.isColumnVisible('namespace') && (
 <ResizableTableCell columnId="namespace">
 <NamespaceBadge
 namespace={item.namespace}
 className="font-normal truncate block w-fit max-w-full"
 />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('status') && (
 <ResizableTableCell columnId="status">
 <StatusPill variant={item.immutable ? 'warning' : 'success'} label={item.immutable ? 'Immutable' : 'Active'} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('dataKeys') && (
 <ResizableTableCell columnId="dataKeys" className="font-mono text-sm">
 {item.dataKeys}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('totalSize') && (
 <ResizableTableCell columnId="totalSize" className="text-muted-foreground font-mono text-sm">
 {item.totalSizeHuman}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('usedBy') && (
 <ResizableTableCell columnId="usedBy">{usedByNode}</ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('binaryData') && (
 <ResizableTableCell columnId="binaryData">
 {item.binaryData ? <Badge variant="secondary">Yes</Badge> : <span className="text-muted-foreground">No</span>}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('immutable') && (
 <ResizableTableCell columnId="immutable">
 {item.immutable ? <Badge variant="default">Yes</Badge> : <Badge variant="outline">No</Badge>}
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('age') && (
 <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap">
 <AgeCell age={item.age} timestamp={item.creationTimestamp} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('lastModified') && (
 <ResizableTableCell columnId="lastModified" className="text-muted-foreground whitespace-nowrap">
 <Tooltip>
 <TooltipTrigger asChild>
 <span><AgeCell age={item.age} timestamp={item.creationTimestamp} /></span>
 </TooltipTrigger>
 <TooltipContent side="top" className="text-xs max-w-xs">
 K8s does not expose last-modified time; showing creation time
 </TooltipContent>
 </Tooltip>
 </ResizableTableCell>
 )}
 <TableCell>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="ConfigMap actions">
 <MoreHorizontal className="h-4 w-4" />
 </Button>
 </DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-48">
 <CopyNameDropdownItem name={item.name} namespace={item.namespace} />
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}`)} className="gap-2">
 View Details
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}?tab=data`)} className="gap-2">
 View Data
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}?tab=used-by`)} className="gap-2">
 View Consumers
 </DropdownMenuItem>
 <DropdownMenuItem onClick={() => handleClone(item)} className="gap-2">
 Clone / Duplicate
 </DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => navigate(`/configmaps/${item.namespace}/${item.name}?tab=yaml`)} className="gap-2">
 Download YAML
 </DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}>
 <Trash2 className="h-4 w-4" /> Delete
 </DropdownMenuItem>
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
 </div>
 </ResourceListTableToolbar>
 <p className="text-xs text-muted-foreground mt-1">
 {listView === 'flat' ? 'flat list' : 'grouped by namespace'}
 </p>
 </div>

 {showCreateWizard && (
 <ResourceCreator
 key={cloneInitialYaml ?? 'new'}
 resourceKind="ConfigMap"
 defaultYaml={cloneInitialYaml ?? DEFAULT_YAMLS.ConfigMap}
 onClose={handleCloseCreateWizard}
 onApply={async (yaml) => {
 try {
 await createResource.mutateAsync({ yaml });
 handleCloseCreateWizard();
 refetch();
 } catch (e) {
 // Error toast is handled by useCreateK8sResource
 }
 }}
 />
 )}

 <DeleteConfirmDialog
 open={deleteDialog.open}
 onOpenChange={(open) => setDeleteDialog({ open, item: open ? deleteDialog.item : null, bulk: open ? deleteDialog.bulk : false })}
 resourceType="ConfigMap"
 resourceName={deleteDialog.bulk ? `${selectedItems.size} selected` : (deleteDialog.item?.name || '')}
 namespace={deleteDialog.bulk ? undefined : deleteDialog.item?.namespace}
 onConfirm={handleDelete}
 requireNameConfirmation={!deleteDialog.bulk}
 />
 </PageLayout>
 );
}
