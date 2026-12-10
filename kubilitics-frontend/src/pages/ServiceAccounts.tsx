import { useState, useMemo, useEffect } from 'react';
import { PageLayout } from '@/components/layout/PageLayout';
import { useQuery } from '@tanstack/react-query';
import { UserCircle, Search, RefreshCw, MoreHorizontal,
 WifiOff, Plus, ChevronDown, List, Layers, CheckSquare, Trash2 } from 'lucide-react';
import { useMultiSelect } from '@/hooks/useMultiSelect';
import { Link, useNavigate } from 'react-router-dom';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Badge } from '@/components/ui/badge';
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
 DropdownMenuSeparator,
 DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Checkbox } from '@/components/ui/checkbox';
import { usePaginatedResourceList, useDeleteK8sResource, usePatchK8sResource, calculateAge, type KubernetesResource } from '@/hooks/useKubernetes';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { useBackendConfigStore, getEffectiveBackendBaseUrl } from '@/stores/backendConfigStore';
import { useActiveCluster } from '@/stores/clusterPresenceStore';
import { getServiceAccountTokenCounts } from '@/services/backendApiClient';
import { ResourceCreator, DEFAULT_YAMLS } from '@/components/editor';
import { DeleteConfirmDialog, BulkActionBar, executeBulkOperation } from '@/components/resources';
import { toast } from '@/components/ui/sonner';
import { cn } from '@/lib/utils';
import {
 ResourceCommandBar,
 ResourceExportDropdown,
 ListViewSegmentedControl,
 ListPagination,
 ListPageStatCard,
 ListPageHeader,
 TableColumnHeaderWithFilterAndSort,
 resourceTableRowClassName,
 ROW_MOTION,
 PAGE_SIZE_OPTIONS,
 AgeCell,
 TableEmptyState, ListPageLoadingShell, TableErrorState,
 CopyNameDropdownItem,
 NamespaceBadge,
 ResourceListTableToolbar,
 TableFilterCell,
 StatusPill,
 NamespaceFilter,
} from '@/components/list';
import { useTableFiltersAndSort, type ColumnConfig } from '@/hooks/useTableFiltersAndSort';
import { useColumnVisibility } from '@/hooks/useColumnVisibility';
import { useNamespaceFilter } from '@/hooks/useNamespaceFilter';
import { useListSearchState } from '@/hooks/useListSearchState';

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
interface ServiceAccountResource extends KubernetesResource {
 secrets?: Array<{ name?: string }>;
 imagePullSecrets?: Array<{ name?: string }>;
 automountServiceAccountToken?: boolean;
}

interface ServiceAccount {
 name: string;
 namespace: string;
 secrets: number;
 imagePullSecrets: number;
 tokens: number;
 usedByPods: string;
 roles: string;
 clusterRoles: string;
 permissions: string;
 automountToken: boolean;
 age: string;
 creationTimestamp?: string;
 isSystem: boolean;
 hasSecrets: boolean;
}

function transformServiceAccount(sa: ServiceAccountResource): ServiceAccount {
 const ns = sa.metadata?.namespace || '';
 const name = sa.metadata?.name || '';
 const isSystem = ns === 'kube-system' || name.startsWith('system:');
 const secretsCount = sa.secrets?.length ?? 0;
 return {
 name,
 namespace: ns || 'default',
 secrets: secretsCount,
 imagePullSecrets: sa.imagePullSecrets?.length ?? 0,
 tokens: 0,
 usedByPods: '–',
 roles: '–',
 clusterRoles: '–',
 permissions: '–',
 automountToken: sa.automountServiceAccountToken !== false,
 age: calculateAge(sa.metadata?.creationTimestamp),
 creationTimestamp: sa.metadata?.creationTimestamp,
 isSystem,
 hasSecrets: secretsCount > 0,
 };
}

const SA_TABLE_COLUMNS: ResizableColumnConfig[] = [
 { id: 'name', defaultWidth: 280, minWidth: 150 },
 { id: 'namespace', defaultWidth: 180, minWidth: 120 },
 { id: 'status', defaultWidth: 120, minWidth: 80 },
 { id: 'secrets', defaultWidth: 100, minWidth: 70 },
 { id: 'imagePullSecrets', defaultWidth: 160, minWidth: 100 },
 { id: 'tokens', defaultWidth: 100, minWidth: 70 },
 { id: 'usedByPods', defaultWidth: 100, minWidth: 70 },
 { id: 'roles', defaultWidth: 100, minWidth: 70 },
 { id: 'clusterRoles', defaultWidth: 100, minWidth: 70 },
 { id: 'permissions', defaultWidth: 160, minWidth: 100 },
 { id: 'automountToken', defaultWidth: 160, minWidth: 100 },
 { id: 'age', defaultWidth: 110, minWidth: 80 },
];

const SA_COLUMNS_FOR_VISIBILITY = [
 { id: 'namespace', label: 'Namespace' },
 { id: 'status', label: 'Status' },
 { id: 'secrets', label: 'Secrets' },
 { id: 'imagePullSecrets', label: 'Image Pull Secrets' },
 { id: 'tokens', label: 'Tokens' },
 { id: 'usedByPods', label: 'Used By Pods' },
 { id: 'roles', label: 'Roles' },
 { id: 'clusterRoles', label: 'Cluster Roles' },
 { id: 'permissions', label: 'Permissions' },
 { id: 'automountToken', label: 'Auto-Mount Token' },
 { id: 'age', label: 'Age' },
];

export default function ServiceAccounts() {
 const navigate = useNavigate();
 const { isConnected } = useConnectionStatus();
 const currentClusterId = useActiveClusterId();
 const activeCluster = useActiveCluster();
 const storedUrl = useBackendConfigStore((s) => s.backendBaseUrl);
 const backendBaseUrl = getEffectiveBackendBaseUrl(storedUrl);
 const isBackendConfigured = useBackendConfigStore((s) => s.isBackendConfigured());
 const clusterId = currentClusterId ?? null;

 const { data, isLoading, isError, refetch, pagination: hookPagination } = usePaginatedResourceList<ServiceAccountResource>('serviceaccounts');
 const deleteResource = useDeleteK8sResource('serviceaccounts');

 const { data: tokenCounts } = useQuery({
 queryKey: ['backend', 'serviceaccount-token-counts', clusterId],
 queryFn: () => getServiceAccountTokenCounts(backendBaseUrl, clusterId!),
 enabled: !!(isBackendConfigured && clusterId && isConnected),
 staleTime: 30_000,
 });

 const [deleteDialog, setDeleteDialog] = useState<{ open: boolean; item: ServiceAccount | null; bulk?: boolean }>({ open: false, item: null });
 const multiSelect = useMultiSelect();
 const selectedItems = multiSelect.selectedIds;
 const patchSA = usePatchK8sResource('serviceaccounts');
 const [showCreator, setShowCreator] = useState(false);
 const [searchQuery, setSearchQuery] = useListSearchState();
 // Standard list-page namespace-filter pattern (src/hooks/useNamespaceFilter.ts) —
 // multi-select, URL-persisted so it survives navigating away and back.
 const [selectedNamespaces, setSelectedNamespaces] = useNamespaceFilter();
 const [listView, setListView] = useState<'flat' | 'byNamespace'>('flat');
 const [showTableFilters, setShowTableFilters] = useState(false);
 const [pageSize, setPageSize] = useState(10);
 const [pageIndex, setPageIndex] = useState(0);

 // eslint-disable-next-line react-hooks/exhaustive-deps
 const allItems = (data?.allItems ?? []) as ServiceAccountResource[];
 const items: ServiceAccount[] = useMemo(() => {
 if (!isConnected) return [];
 const base = allItems.map(transformServiceAccount);
 if (!tokenCounts) return base;
 return base.map((sa) => ({
 ...sa,
 tokens: tokenCounts[`${sa.namespace}/${sa.name}`] ?? 0,
 }));
 }, [isConnected, allItems, tokenCounts]);

 const namespaces = useMemo(() => Array.from(new Set(items.map((i) => i.namespace))).sort(), [items]);
 const itemsAfterNs = useMemo(() => (selectedNamespaces.size === 0 ? items : items.filter((i) => selectedNamespaces.has(i.namespace))), [items, selectedNamespaces]);

 const tableConfig: ColumnConfig<ServiceAccount>[] = useMemo(() => [
 { columnId: 'name', getValue: (i) => i.name, sortable: true, filterable: false },
 { columnId: 'namespace', getValue: (i) => i.namespace, sortable: true, filterable: true },
 { columnId: 'status', getValue: () => 'Active', sortable: false, filterable: false },
 { columnId: 'hasTokens', getValue: (i) => i.tokens > 0 ? 'Yes' : 'No', sortable: true, filterable: true },
 { columnId: 'hasImagePullSecrets', getValue: (i) => i.imagePullSecrets > 0 ? 'Yes' : 'No', sortable: true, filterable: true },
 { columnId: 'isDefault', getValue: (i) => (i.name === 'default' ? 'Yes' : 'No'), sortable: false, filterable: true },
 { columnId: 'secrets', getValue: (i) => String(i.secrets), sortable: true, filterable: false, compare: (a, b) => a.secrets - b.secrets },
 { columnId: 'imagePullSecrets', getValue: (i) => String(i.imagePullSecrets), sortable: true, filterable: false, compare: (a, b) => a.imagePullSecrets - b.imagePullSecrets },
 { columnId: 'tokens', getValue: (i) => String(i.tokens), sortable: true, filterable: false, compare: (a, b) => a.tokens - b.tokens },
 { columnId: 'usedByPods', getValue: (i) => i.usedByPods, sortable: true, filterable: false },
 { columnId: 'roles', getValue: (i) => i.roles, sortable: true, filterable: false },
 { columnId: 'clusterRoles', getValue: (i) => i.clusterRoles, sortable: true, filterable: false },
 { columnId: 'permissions', getValue: (i) => i.permissions, sortable: true, filterable: false },
 { columnId: 'automountToken', getValue: (i) => String(i.automountToken), sortable: true, filterable: true },
 {
   columnId: 'age',
   getValue: (i) => i.age,
   sortValue: (i) => -(i.creationTimestamp ? Date.parse(i.creationTimestamp) : 0),
   sortable: true,
   filterable: false,
 },
 ], []);

 const { filteredAndSortedItems: filteredItems, distinctValuesByColumn, valueCountsByColumn, columnFilters, setColumnFilter, sortKey, sortOrder, setSort, clearAllFilters, hasActiveFilters } = useTableFiltersAndSort(itemsAfterNs, { columns: tableConfig, defaultSortKey: 'name', defaultSortOrder: 'asc' });
 const columnVisibility = useColumnVisibility({ tableId: 'serviceaccounts', columns: SA_COLUMNS_FOR_VISIBILITY, alwaysVisible: ['name'] });

 const searchFiltered = useMemo(() => {
 if (!searchQuery.trim()) return filteredItems;
 const q = searchQuery.toLowerCase();
 return filteredItems.filter((sa) => sa.name.toLowerCase().includes(q) || sa.namespace.toLowerCase().includes(q));
 }, [filteredItems, searchQuery]);

 const stats = useMemo(() => {
 const total = items.length;
 const withTokens = items.filter((s) => s.tokens > 0).length;
 const withImagePullSecrets = items.filter((s) => s.imagePullSecrets > 0).length;
 const defaultNamed = items.filter((s) => s.name === 'default').length;
 return { total, withTokens, withImagePullSecrets, defaultNamed };
 }, [items]);

 const totalFiltered = searchFiltered.length;
 const totalPages = Math.max(1, Math.ceil(totalFiltered / pageSize));
 const safePageIndex = Math.min(pageIndex, totalPages - 1);
 const start = safePageIndex * pageSize;
 const itemsOnPage = searchFiltered.slice(start, start + pageSize);

 useEffect(() => {
 if (safePageIndex !== pageIndex) setPageIndex(safePageIndex);
 }, [safePageIndex, pageIndex]);

 const handlePageSizeChange = (size: number) => {
 setPageSize(size);
 setPageIndex(0);
 };

 const pagination = {
 rangeLabel: totalFiltered > 0 ? `Showing ${start + 1}–${Math.min(start + pageSize, totalFiltered)} of ${totalFiltered}` : 'No service accounts',
 hasPrev: safePageIndex > 0,
 hasNext: start + pageSize < totalFiltered,
 onPrev: () => setPageIndex((i) => Math.max(0, i - 1)),
 onNext: () => setPageIndex((i) => Math.min(totalPages - 1, i + 1)),
 currentPage: safePageIndex + 1,
 totalPages: Math.max(1, totalPages),
 onPageChange: (p: number) => setPageIndex(Math.max(0, Math.min(p - 1, totalPages - 1))),
 dataUpdatedAt: hookPagination?.dataUpdatedAt,
 isFetching: hookPagination?.isFetching,
 };

 const handleDelete = async () => {
 if (!isConnected) {
 toast.info('Connect cluster to delete resources');
 return;
 }
 if (deleteDialog.bulk && selectedItems.size > 0) {
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 if (n && ns) await deleteResource.mutateAsync({ name: n, namespace: ns });
 }
 toast.success(`Deleted ${selectedItems.size} service account(s)`);
 multiSelect.clearSelection();
 } else if (deleteDialog.item) {
 await deleteResource.mutateAsync({ name: deleteDialog.item.name, namespace: deleteDialog.item.namespace });
 toast.success(`Service account ${deleteDialog.item.name} deleted`);
 }
 setDeleteDialog({ open: false, item: null });
 refetch();
 };

 const allItemKeys = useMemo(() => itemsOnPage.map((sa) => `${sa.namespace}/${sa.name}`), [itemsOnPage]);

 const toggleSelection = (sa: ServiceAccount, event?: React.MouseEvent) => {
 const key = `${sa.namespace}/${sa.name}`;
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
 const isAllSelected = multiSelect.isAllSelected(allItemKeys);
 const isSomeSelected = multiSelect.isSomeSelected(allItemKeys);

 const handleBulkDelete = async () => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await deleteResource.mutateAsync({ name, namespace: ns });
 });
 };

 const handleBulkLabel = async (label: string) => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchSA.mutateAsync({ name, namespace: ns, patch: { metadata: { labels: { [label.split("=")[0]]: label.split("=")[1] } } } });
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

 const exportConfig = {
 filenamePrefix: 'serviceaccounts',
 resourceLabel: 'Service Accounts',
 getExportData: (sa: ServiceAccount) => ({ name: sa.name, namespace: sa.namespace, secrets: sa.secrets, imagePullSecrets: sa.imagePullSecrets, tokens: sa.tokens, automountToken: sa.automountToken, age: sa.age }),
 csvColumns: [
 { label: 'Name', getValue: (sa: ServiceAccount) => sa.name },
 { label: 'Namespace', getValue: (sa: ServiceAccount) => sa.namespace },
 { label: 'Secrets', getValue: (sa: ServiceAccount) => String(sa.secrets) },
 { label: 'Image Pull Secrets', getValue: (sa: ServiceAccount) => String(sa.imagePullSecrets) },
 { label: 'Tokens', getValue: (sa: ServiceAccount) => String(sa.tokens) },
 { label: 'Age', getValue: (sa: ServiceAccount) => sa.age },
 ],
 };

 if (showCreator) {
 return (
 <ResourceCreator
 resourceKind="ServiceAccount"
 defaultYaml={DEFAULT_YAMLS.ServiceAccount}
 onClose={() => setShowCreator(false)}
 onApply={() => {
 toast.success('ServiceAccount created');
 setShowCreator(false);
 refetch();
 }}
 />
 );
 }

 return (
 <>
 <PageLayout label="Service Accounts">
 <ListPageHeader
 icon={<UserCircle className="h-6 w-6 text-primary" />}
 title="Service Accounts"
 resourceCount={searchFiltered.length}
 subtitle={namespaces.length > 1 ? `across ${namespaces.length - 1} namespaces` : undefined}
 demoMode={!isConnected}
 dataUpdatedAt={hookPagination?.dataUpdatedAt}
 isLoading={isLoading}
 onRefresh={() => refetch()}
 createLabel="Create"
 onCreate={() => setShowCreator(true)}
 actions={
 <>
 <ResourceExportDropdown items={searchFiltered} selectedKeys={selectedItems} getKey={(sa) => `${sa.namespace}/${sa.name}`} config={exportConfig} selectionLabel={selectedItems.size > 0 ? 'Selected service accounts' : 'All visible'} onToast={(msg, type) => (type === 'info' ? toast.info(msg) : toast.success(msg))} />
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
 <ListPageStatCard label="Total" value={stats.total} icon={UserCircle} iconColor="text-primary" selected={!hasActiveFilters} onClick={clearAllFilters} className={cn(!hasActiveFilters && !isLoading && 'ring-2 ring-primary')} isLoading={isLoading} />
 <ListPageStatCard label="With Tokens" value={stats.withTokens} icon={UserCircle} iconColor="text-emerald-600" valueClassName="text-emerald-600" selected={columnFilters.hasTokens?.size === 1 && columnFilters.hasTokens.has('Yes')} onClick={() => setColumnFilter('hasTokens', new Set(['Yes']))} className={cn(columnFilters.hasTokens?.size === 1 && columnFilters.hasTokens.has('Yes') && 'ring-2 ring-emerald-500')} isLoading={isLoading} />
 <ListPageStatCard label="With Image Pull Secrets" value={stats.withImagePullSecrets} icon={UserCircle} iconColor="text-blue-500" valueClassName="text-blue-500" selected={columnFilters.hasImagePullSecrets?.size === 1 && columnFilters.hasImagePullSecrets.has('Yes')} onClick={() => setColumnFilter('hasImagePullSecrets', new Set(['Yes']))} className={cn(columnFilters.hasImagePullSecrets?.size === 1 && columnFilters.hasImagePullSecrets.has('Yes') && 'ring-2 ring-blue-500')} isLoading={isLoading} />
 <ListPageStatCard label="Default" selected={columnFilters.isDefault?.size === 1 && columnFilters.isDefault.has('Yes')} onClick={() => setColumnFilter('isDefault', columnFilters.isDefault?.size === 1 && columnFilters.isDefault.has('Yes') ? null : new Set(['Yes']))} className={cn(columnFilters.isDefault?.size === 1 && columnFilters.isDefault.has('Yes') && 'ring-2 ring-primary')} value={stats.defaultNamed} icon={UserCircle} iconColor="text-muted-foreground" title="Named &quot;default&quot;" isLoading={isLoading} />
 </div>

 <BulkActionBar
 selectedCount={selectedItems.size}
 resourceName="service account"
 resourceType="serviceaccounts"
 onClearSelection={() => multiSelect.clearSelection()}
 onBulkDelete={handleBulkDelete}
 onBulkLabel={handleBulkLabel}
 />

 <ResourceListTableToolbar
 hasActiveFilters={hasActiveFilters}
 onClearAllFilters={clearAllFilters}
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
 <Input placeholder="Search service accounts..." value={searchQuery} onChange={(e) => setSearchQuery(e.target.value)} className="w-full h-10 pl-9 rounded-lg border border-border bg-background text-sm font-medium shadow-sm placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-primary/20" aria-label="Search service accounts" />
 </div>
 }
 structure={
 <ListViewSegmentedControl
 value={listView}
 onChange={(v) => setListView(v as 'flat' | 'byNamespace')}
 options={[
 { id: 'flat', label: 'Flat', icon: List },
 { id: 'byNamespace', label: 'By Namespace', icon: Layers },
 ]}
 label=""
 ariaLabel="List structure"
 />
 }
 />
 }
 showTableFilters={showTableFilters}
 onToggleTableFilters={() => setShowTableFilters((v) => !v)}
 columns={SA_COLUMNS_FOR_VISIBILITY}
 visibleColumns={columnVisibility.visibleColumns}
 onColumnToggle={columnVisibility.setColumnVisible}
 isLoading={isLoading && isConnected}
 footer={
 <div className="flex items-center justify-between flex-wrap gap-2">
 <div className="flex items-center gap-3">
 <span className="text-sm text-muted-foreground">{pagination.rangeLabel}</span>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="outline" size="sm" className="gap-2">{pageSize} per page<ChevronDown className="h-4 w-4 opacity-50" /></Button>
 </DropdownMenuTrigger>
 <DropdownMenuContent align="start">
 {PAGE_SIZE_OPTIONS.map((size) => (
 <DropdownMenuItem key={size} onClick={() => handlePageSizeChange(size)} className={cn(pageSize === size && 'bg-accent')}>{size} per page</DropdownMenuItem>
 ))}
 </DropdownMenuContent>
 </DropdownMenu>
 </div>
 <ListPagination hasPrev={pagination.hasPrev} hasNext={pagination.hasNext} onPrev={pagination.onPrev} onNext={pagination.onNext} rangeLabel={undefined} currentPage={pagination.currentPage} totalPages={pagination.totalPages} onPageChange={pagination.onPageChange} dataUpdatedAt={pagination.dataUpdatedAt} isFetching={pagination.isFetching} />
 </div>
 }
 >
 <ResizableTableProvider tableId="serviceaccounts" columnConfig={SA_TABLE_COLUMNS}>
 <Table className="table-fixed" style={{ minWidth: 1100 }}>
 <TableHeader>
 <TableRow className="bg-muted/50 hover:bg-muted/50 border-b-2 border-border">
 <TableHead className="w-10"><Checkbox checked={isAllSelected} onCheckedChange={toggleAll} aria-label="Select all" className={cn(isSomeSelected && 'data-[state=checked]:bg-primary/50')} /></TableHead>
 <ResizableTableHead columnId="name"><TableColumnHeaderWithFilterAndSort columnId="name" label="Name" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="namespace"><TableColumnHeaderWithFilterAndSort columnId="namespace" label="Namespace" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="secrets"><TableColumnHeaderWithFilterAndSort columnId="secrets" label="Secrets" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="imagePullSecrets"><TableColumnHeaderWithFilterAndSort columnId="imagePullSecrets" label="Image Pull Secrets" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="tokens"><TableColumnHeaderWithFilterAndSort columnId="tokens" label="Tokens" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="usedByPods"><TableColumnHeaderWithFilterAndSort columnId="usedByPods" label="Used By Pods" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="roles"><TableColumnHeaderWithFilterAndSort columnId="roles" label="Roles" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="clusterRoles"><TableColumnHeaderWithFilterAndSort columnId="clusterRoles" label="Cluster Roles" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="permissions"><TableColumnHeaderWithFilterAndSort columnId="permissions" label="Permissions" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="automountToken"><TableColumnHeaderWithFilterAndSort columnId="automountToken" label="Auto-Mount Token" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <ResizableTableHead columnId="age"><TableColumnHeaderWithFilterAndSort columnId="age" label="Age" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => {}} /></ResizableTableHead>
 <TableHead className="w-12 text-center"><span className="sr-only">Actions</span><MoreHorizontal className="h-4 w-4 inline-block text-muted-foreground" aria-hidden /></TableHead>
 </TableRow>
 {showTableFilters && (
 <TableRow className="bg-muted/30 hover:bg-muted/30 border-b-2 border-border">
 <TableCell className="w-10" />
 <ResizableTableCell columnId="name" className="p-1.5" />
 <ResizableTableCell columnId="namespace" className="p-1.5"><TableFilterCell columnId="namespace" label="Namespace" distinctValues={distinctValuesByColumn.namespace ?? []} selectedFilterValues={columnFilters.namespace ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.namespace} /></ResizableTableCell>
 <ResizableTableCell columnId="secrets" className="p-1.5" />
 <ResizableTableCell columnId="imagePullSecrets" className="p-1.5"><TableFilterCell columnId="hasImagePullSecrets" label="Image Pull Secrets" distinctValues={['Yes', 'No']} selectedFilterValues={columnFilters.hasImagePullSecrets ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.hasImagePullSecrets} /></ResizableTableCell>
 <ResizableTableCell columnId="tokens" className="p-1.5"><TableFilterCell columnId="hasTokens" label="Has Tokens" distinctValues={['Yes', 'No']} selectedFilterValues={columnFilters.hasTokens ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.hasTokens} /></ResizableTableCell>
 <ResizableTableCell columnId="usedByPods" className="p-1.5" />
 <ResizableTableCell columnId="roles" className="p-1.5" />
 <ResizableTableCell columnId="clusterRoles" className="p-1.5" />
 <ResizableTableCell columnId="permissions" className="p-1.5" />
 <ResizableTableCell columnId="automountToken" className="p-1.5"><TableFilterCell columnId="automountToken" label="Auto-Mount Token" distinctValues={distinctValuesByColumn.automountToken ?? []} selectedFilterValues={columnFilters.automountToken ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.automountToken} /></ResizableTableCell>
 <ResizableTableCell columnId="age" className="p-1.5" />
 <TableCell className="w-12" />
 </TableRow>
 )}
 </TableHeader>
 <TableBody>
 {isLoading && isConnected && !isError ? (
 <ListPageLoadingShell columnCount={13} resourceName="service accounts" isLoading={isLoading} onRetry={() => refetch()} />
 ) : isError ? (
 <TableRow>
 <TableCell colSpan={13} className="h-40 text-center">
 <TableErrorState onRetry={() => refetch()} />
 </TableCell>
 </TableRow>
 ) : searchFiltered.length === 0 ? (
 <TableRow>
 <TableCell colSpan={13} className="h-40 text-center">
 <TableEmptyState
 icon={<UserCircle className="h-8 w-8" />}
 title="No ServiceAccounts found"
 subtitle={searchQuery || hasActiveFilters ? 'Clear filters to see resources.' : 'Create a ServiceAccount for pod identity.'}
 hasActiveFilters={!!(searchQuery || hasActiveFilters)}
 onClearFilters={() => { setSearchQuery(''); clearAllFilters(); }}
 createLabel="Create ServiceAccount"
 onCreate={() => setShowCreator(true)}
 />
 </TableCell>
 </TableRow>
 ) : (
 itemsOnPage.map((sa, idx) => (
 <tr key={`${sa.namespace}/${sa.name}`} className={cn(resourceTableRowClassName, idx % 2 === 1 && 'bg-muted/5', selectedItems.has(`${sa.namespace}/${sa.name}`) && 'bg-primary/5')}>
 <TableCell onClick={(e) => { e.stopPropagation(); toggleSelection(sa, e); }}><Checkbox checked={selectedItems.has(`${sa.namespace}/${sa.name}`)} tabIndex={-1} aria-label={`Select ${sa.name}`} /></TableCell>
 <ResizableTableCell columnId="name">
 <Link to={`/serviceaccounts/${sa.namespace}/${sa.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate">
 <UserCircle className="h-4 w-4 text-muted-foreground flex-shrink-0" />
 <span className="truncate">{sa.name}</span>
 </Link>
 </ResizableTableCell>
 <ResizableTableCell columnId="namespace"><NamespaceBadge namespace={sa.namespace} /></ResizableTableCell>
 <ResizableTableCell columnId="secrets" className="font-mono text-sm">{sa.secrets}</ResizableTableCell>
 <ResizableTableCell columnId="imagePullSecrets" className="font-mono text-sm">{sa.imagePullSecrets}</ResizableTableCell>
 <ResizableTableCell columnId="tokens" className="font-mono text-sm">{sa.tokens}</ResizableTableCell>
 <ResizableTableCell columnId="usedByPods" className="text-muted-foreground">{sa.usedByPods}</ResizableTableCell>
 <ResizableTableCell columnId="roles" className="text-muted-foreground">{sa.roles}</ResizableTableCell>
 <ResizableTableCell columnId="clusterRoles" className="text-muted-foreground">{sa.clusterRoles}</ResizableTableCell>
 <ResizableTableCell columnId="permissions" className="text-muted-foreground">{sa.permissions}</ResizableTableCell>
 <ResizableTableCell columnId="automountToken">{sa.automountToken ? 'Yes' : 'No'}</ResizableTableCell>
 <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap"><AgeCell age={sa.age} timestamp={sa.creationTimestamp} /></ResizableTableCell>
 <TableCell>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60" aria-label="Service account actions">
 <MoreHorizontal className="h-4 w-4" />
 </Button>
 </DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-48">
 <CopyNameDropdownItem name={sa.name} namespace={sa.namespace} />
 <DropdownMenuItem onClick={() => navigate(`/serviceaccounts/${sa.namespace}/${sa.name}`)} className="gap-2">View Details</DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/serviceaccounts/${sa.namespace}/${sa.name}?tab=permissions`)} className="gap-2">View Permissions</DropdownMenuItem>
 <DropdownMenuItem onClick={() => navigate(`/pods?namespace=${encodeURIComponent(sa.namespace)}`)} className="gap-2">View Pods</DropdownMenuItem>
 <DropdownMenuItem onClick={() => toast.info('Create Token not implemented')} className="gap-2">Create Token</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => navigate(`/serviceaccounts/${sa.namespace}/${sa.name}?tab=yaml`)} className="gap-2">Download YAML</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item: sa })} disabled={!isConnected}>Delete</DropdownMenuItem>
 </DropdownMenuContent>
 </DropdownMenu>
 </TableCell>
 </tr>
 ))
 )}
 </TableBody>
 </Table>
 </ResizableTableProvider>
 </ResourceListTableToolbar>
 </PageLayout>

 <DeleteConfirmDialog
 open={deleteDialog.open}
 onOpenChange={(open) => setDeleteDialog({ open, item: open ? deleteDialog.item : null, bulk: open ? deleteDialog.bulk : false })}
 resourceType="ServiceAccount"
 resourceName={deleteDialog.bulk ? `${selectedItems.size} selected` : (deleteDialog.item?.name || '')}
 namespace={deleteDialog.bulk ? undefined : deleteDialog.item?.namespace}
 onConfirm={handleDelete}
 requireNameConfirmation={!deleteDialog.bulk}
 />
 </>
 );
}
