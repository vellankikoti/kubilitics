import { useState, useMemo, useEffect } from 'react';
import { PageLayout } from '@/components/layout/PageLayout';
import {
 Search, RefreshCw, MoreHorizontal, Loader2, History, ChevronDown, CheckSquare, Trash2, FileText,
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
import {
 ResourceCommandBar,
 ResourceExportDropdown,
 ListPagination,
 ListPageStatCard,
 ListPageHeader,
 TableColumnHeaderWithFilterAndSort,
 TableFilterCell,
 resourceTableRowClassName,
 ROW_MOTION,
 PAGE_SIZE_OPTIONS,
 AgeCell,
 TableEmptyState,
 TableErrorState, ListPageLoadingShell,
 CopyNameDropdownItem,
 NamespaceBadge,
 ResourceListTableToolbar,
 NamespaceFilter,
} from '@/components/list';
import { useTableFiltersAndSort, type ColumnConfig } from '@/hooks/useTableFiltersAndSort';
import { useColumnVisibility } from '@/hooks/useColumnVisibility';
import { useNamespaceFilter } from '@/hooks/useNamespaceFilter';
import { useListSearchState } from '@/hooks/useListSearchState';
import { usePaginatedResourceList, useDeleteK8sResource, useCreateK8sResource, usePatchK8sResource, calculateAge, type KubernetesResource } from '@/hooks/useKubernetes';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { DeleteConfirmDialog, BulkActionBar, executeBulkOperation } from '@/components/resources';
import { ResourceCreator, DEFAULT_YAMLS } from '@/components/editor/ResourceCreator';
import { toast } from '@/components/ui/sonner';
import { useMultiSelect } from '@/hooks/useMultiSelect';

interface ControllerRevision {
 name: string;
 namespace: string;
 ownerKind: string;
 ownerName: string;
 revision: number;
 age: string;
 creationTimestamp?: string;
}

interface K8sControllerRevision extends KubernetesResource {
 metadata: KubernetesResource['metadata'] & {
 ownerReferences?: Array<{ kind: string; name: string }>;
 };
 revision: number;
}

const CR_TABLE_COLUMNS: ResizableColumnConfig[] = [
 { id: 'name', defaultWidth: 300, minWidth: 150 },
 { id: 'namespace', defaultWidth: 180, minWidth: 120 },
 { id: 'owner', defaultWidth: 160, minWidth: 100 },
 { id: 'revision', defaultWidth: 100, minWidth: 70 },
 { id: 'age', defaultWidth: 110, minWidth: 80 },
];

const CR_COLUMNS_FOR_VISIBILITY = [
 { id: 'namespace', label: 'Namespace' },
 { id: 'owner', label: 'Owner' },
 { id: 'revision', label: 'Revision' },
 { id: 'age', label: 'Age' },
];

function mapCR(cr: K8sControllerRevision): ControllerRevision {
 const ownerRef = cr.metadata?.ownerReferences?.find((r) => r.kind === 'StatefulSet' || r.kind === 'DaemonSet');
 return {
 name: cr.metadata?.name ?? '',
 namespace: cr.metadata?.namespace ?? 'default',
 ownerKind: ownerRef?.kind ?? '—',
 ownerName: ownerRef?.name ?? '—',
 revision: (cr as { revision?: number }).revision ?? 0,
 age: calculateAge(cr.metadata?.creationTimestamp),
 creationTimestamp: cr.metadata?.creationTimestamp,
 };
}

function ownerLink(item: ControllerRevision): string | null {
 if (item.ownerKind === 'StatefulSet' && item.ownerName !== '—') {
 return `/statefulsets/${item.namespace}/${item.ownerName}`;
 }
 if (item.ownerKind === 'DaemonSet' && item.ownerName !== '—') {
 return `/daemonsets/${item.namespace}/${item.ownerName}`;
 }
 return null;
}

export default function ControllerRevisions() {
 const navigate = useNavigate();
 const { isConnected } = useConnectionStatus();
 const { data, isLoading, isError, refetch, pagination: hookPagination } = usePaginatedResourceList<K8sControllerRevision>('controllerrevisions');
 const [deleteDialog, setDeleteDialog] = useState<{ open: boolean; item: ControllerRevision | null; bulk?: boolean }>({ open: false, item: null });
 const [showCreateWizard, setShowCreateWizard] = useState(false);
 const multiSelect = useMultiSelect();
 const selectedItems = multiSelect.selectedIds;
 const patchResource = usePatchK8sResource('controllerrevisions');
 const [searchQuery, setSearchQuery] = useListSearchState();
 // Standard list-page namespace-filter pattern (src/hooks/useNamespaceFilter.ts) —
 // multi-select, URL-persisted so it survives navigating away and back.
 const [selectedNamespaces, setSelectedNamespaces] = useNamespaceFilter();
 const [showTableFilters, setShowTableFilters] = useState(false);
 const [pageSize, setPageSize] = useState(10);
 const [pageIndex, setPageIndex] = useState(0);
 const deleteCR = useDeleteK8sResource('controllerrevisions');
 const createCR = useCreateK8sResource('controllerrevisions');

 const allItems = useMemo(() => (data?.allItems ?? []) as K8sControllerRevision[], [data?.allItems]);
 const items: ControllerRevision[] = useMemo(() => (isConnected ? allItems.map(mapCR) : []), [isConnected, allItems]);

 const namespaces = useMemo(() => Array.from(new Set(items.map((i) => i.namespace))).sort(), [items]);
 const itemsAfterNs = useMemo(() => (selectedNamespaces.size === 0 ? items : items.filter((i) => selectedNamespaces.has(i.namespace))), [items, selectedNamespaces]);

 const itemsAfterSearch = useMemo(
 () => itemsAfterNs.filter((i) =>
 i.name.toLowerCase().includes(searchQuery.toLowerCase()) ||
 i.namespace.toLowerCase().includes(searchQuery.toLowerCase()) ||
 i.ownerName.toLowerCase().includes(searchQuery.toLowerCase())
 ),
 [itemsAfterNs, searchQuery]
 );

 const tableConfig: ColumnConfig<ControllerRevision>[] = useMemo(
 () => [
 { columnId: 'name', getValue: (i) => i.name, sortable: true, filterable: false },
 { columnId: 'namespace', getValue: (i) => i.namespace, sortable: true, filterable: true },
 { columnId: 'owner', getValue: (i) => `${i.ownerKind}/${i.ownerName}`, sortable: true, filterable: true },
 { columnId: 'ownerKind', getValue: (i) => i.ownerKind, sortable: false, filterable: true },
 { columnId: 'revision', getValue: (i) => String(i.revision), sortable: true, filterable: false },
 {
   columnId: 'age',
   getValue: (i) => i.age,
   sortValue: (i) => -(i.creationTimestamp ? Date.parse(i.creationTimestamp) : 0),
   sortable: true,
   filterable: false,
 },
 ],
 []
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
 } = useTableFiltersAndSort(itemsAfterSearch, { columns: tableConfig, defaultSortKey: 'name', defaultSortOrder: 'asc' });
 const columnVisibility = useColumnVisibility({ tableId: 'controllerrevisions', columns: CR_COLUMNS_FOR_VISIBILITY, alwaysVisible: ['name'] });

 const stats = useMemo(() => ({
 total: items.length,
 statefulSets: items.filter((i) => i.ownerKind === 'StatefulSet').length,
 daemonSets: items.filter((i) => i.ownerKind === 'DaemonSet').length,
 }), [items]);

 const totalFiltered = filteredItems.length;
 const totalPages = Math.max(1, Math.ceil(totalFiltered / pageSize));
 const safePageIndex = Math.min(pageIndex, totalPages - 1);
 const start = safePageIndex * pageSize;
 const itemsOnPage = filteredItems.slice(start, start + pageSize);

 useEffect(() => {
 if (safePageIndex !== pageIndex) setPageIndex(safePageIndex);
 }, [safePageIndex, pageIndex]);

 const handlePageSizeChange = (size: number) => {
 setPageSize(size);
 setPageIndex(0);
 };

 const handleDelete = async () => {
 if (!isConnected) {
 toast.info('Connect cluster to delete resources');
 return;
 }
 if (deleteDialog.bulk && selectedItems.size > 0) {
 for (const key of selectedItems) {
 const [ns, n] = key.split('/');
 if (n && ns) await deleteCR.mutateAsync({ name: n, namespace: ns });
 }
 toast.success(`Deleted ${selectedItems.size} controller revision(s)`);
 multiSelect.clearSelection();
 } else if (deleteDialog.item) {
 await deleteCR.mutateAsync({ name: deleteDialog.item.name, namespace: deleteDialog.item.namespace });
 toast.success(`ControllerRevision ${deleteDialog.item.name} deleted`);
 }
 setDeleteDialog({ open: false, item: null });
 refetch();
 };
 const handleCreate = () => setShowCreateWizard(true);
 const handleApplyCreate = async (yaml: string) => {
 try {
 await createCR.mutateAsync({ yaml });
 setShowCreateWizard(false);
 refetch();
 } catch (err) {
 // toast handled in hook
 }
 };

 const getItemKey = (item: ControllerRevision) => `${item.namespace}/${item.name}`;
 const allKeys = useMemo(() => itemsOnPage.map(getItemKey), [itemsOnPage]);

 const toggleSelection = (item: ControllerRevision, event?: React.MouseEvent) => {
 const key = getItemKey(item);
 if (event?.shiftKey) {
 multiSelect.toggleRange(key, allKeys);
 } else {
 multiSelect.toggle(key);
 }
 };
 const toggleAll = () => {
 if (multiSelect.isAllSelected(allKeys)) multiSelect.clearSelection();
 else multiSelect.selectAll(allKeys);
 };
 const isAllSelected = multiSelect.isAllSelected(allKeys);
 const isSomeSelected = multiSelect.isSomeSelected(allKeys);

 const handleBulkDelete = async () => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await deleteCR.mutateAsync({ name, namespace: ns });
 });
 };

 const handleBulkLabel = async (label: string) => {
 return executeBulkOperation(Array.from(selectedItems), async (_key, ns, name) => {
 await patchResource.mutateAsync({ name, namespace: ns, patch: { metadata: { labels: { [label.split('=')[0]]: label.split('=')[1] } } } });
 });
 };

 const pagination = {
 rangeLabel: totalFiltered > 0 ? `Showing ${start + 1}–${Math.min(start + pageSize, totalFiltered)} of ${totalFiltered}` : 'No controller revisions',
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

 const exportConfig = {
 filenamePrefix: 'controllerrevisions',
 resourceLabel: 'ControllerRevisions',
 getExportData: (v: ControllerRevision) => ({ name: v.name, namespace: v.namespace, owner: `${v.ownerKind}/${v.ownerName}`, revision: v.revision, age: v.age }),
 csvColumns: [
 { label: 'Name', getValue: (v: ControllerRevision) => v.name },
 { label: 'Namespace', getValue: (v: ControllerRevision) => v.namespace },
 { label: 'Owner', getValue: (v: ControllerRevision) => `${v.ownerKind}/${v.ownerName}` },
 { label: 'Revision', getValue: (v: ControllerRevision) => String(v.revision) },
 { label: 'Age', getValue: (v: ControllerRevision) => v.age },
 ],
 toK8sYaml: () => 'ControllerRevisions are managed by StatefulSets and DaemonSets.',
 };

 return (
 <PageLayout label="Controller Revisions">
 <ListPageHeader
 icon={<History className="h-6 w-6 text-primary" />}
 title="Controller Revisions"
 resourceCount={filteredItems.length}
 subtitle="Namespace-scoped · StatefulSet/DaemonSet history"
 demoMode={!isConnected}
 dataUpdatedAt={hookPagination?.dataUpdatedAt}
 isLoading={isLoading}
 onRefresh={() => refetch()}
 createLabel="Create Controller Revision"
 onCreate={handleCreate}
 actions={
 <>
 <ResourceExportDropdown items={filteredItems} selectedKeys={selectedItems} getKey={getItemKey} config={exportConfig} selectionLabel={selectedItems.size > 0 ? 'Selected revisions' : 'All visible'} onToast={(msg, type) => (type === 'info' ? toast.info(msg) : toast.success(msg))} />
 {selectedItems.size > 0 && (
 <Button variant="destructive" size="sm" className="gap-2" onClick={() => setDeleteDialog({ open: true, item: null, bulk: true })}>
 <Trash2 className="h-4 w-4" />
 Delete
 </Button>
 )}
 </>
 }
 />

 <div className={cn('grid grid-cols-2 sm:grid-cols-3 gap-4', !isConnected && 'opacity-60')}>
 <ListPageStatCard label="Total" value={stats.total} icon={History} iconColor="text-primary" selected={!hasActiveFilters} onClick={clearAllFilters} className={cn(!hasActiveFilters && !isLoading && 'ring-2 ring-primary')} isLoading={isLoading} />
 <ListPageStatCard label="StatefulSets" selected={columnFilters.ownerKind?.size === 1 && columnFilters.ownerKind.has('StatefulSet')} onClick={() => setColumnFilter('ownerKind', columnFilters.ownerKind?.size === 1 && columnFilters.ownerKind.has('StatefulSet') ? null : new Set(['StatefulSet']))} className={cn(columnFilters.ownerKind?.size === 1 && columnFilters.ownerKind.has('StatefulSet') && 'ring-2 ring-primary')} value={stats.statefulSets} icon={History} iconColor="text-muted-foreground" isLoading={isLoading} />
 <ListPageStatCard label="DaemonSets" selected={columnFilters.ownerKind?.size === 1 && columnFilters.ownerKind.has('DaemonSet')} onClick={() => setColumnFilter('ownerKind', columnFilters.ownerKind?.size === 1 && columnFilters.ownerKind.has('DaemonSet') ? null : new Set(['DaemonSet']))} className={cn(columnFilters.ownerKind?.size === 1 && columnFilters.ownerKind.has('DaemonSet') && 'ring-2 ring-primary')} value={stats.daemonSets} icon={History} iconColor="text-muted-foreground" isLoading={isLoading} />
 </div>

 <BulkActionBar
 selectedCount={selectedItems.size}
 resourceName="controller revision"
 resourceType="controllerrevisions"
 onClearSelection={() => multiSelect.clearSelection()}
 onBulkDelete={handleBulkDelete}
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
 <Input placeholder="Search controller revisions..." value={searchQuery} onChange={(e) => setSearchQuery(e.target.value)} className="w-full h-10 pl-9 rounded-lg border border-border bg-background text-sm font-medium shadow-sm placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-primary/20" aria-label="Search controller revisions" />
 </div>
 }
 />
 }
 hasActiveFilters={hasActiveFilters}
 onClearAllFilters={clearAllFilters}
 showTableFilters={showTableFilters}
 onToggleTableFilters={() => setShowTableFilters((v) => !v)}
 columns={CR_COLUMNS_FOR_VISIBILITY}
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
 <ResizableTableProvider tableId="controllerrevisions" columnConfig={CR_TABLE_COLUMNS}>
 <Table className="table-fixed" style={{ minWidth: 780 }}>
 <TableHeader>
 <TableRow className="bg-muted/50 hover:bg-muted/50 border-b-2 border-border">
 <TableHead className="w-10"><Checkbox checked={isAllSelected} onCheckedChange={toggleAll} aria-label="Select all" className={cn(isSomeSelected && 'data-[state=checked]:bg-primary/50')} /></TableHead>
 <ResizableTableHead columnId="name"><TableColumnHeaderWithFilterAndSort columnId="name" label="Name" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} /></ResizableTableHead>
 {columnVisibility.isColumnVisible('namespace') && <ResizableTableHead columnId="namespace"><TableColumnHeaderWithFilterAndSort columnId="namespace" label="Namespace" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} /></ResizableTableHead>}
 {columnVisibility.isColumnVisible('owner') && <ResizableTableHead columnId="owner"><TableColumnHeaderWithFilterAndSort columnId="owner" label="Owner" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} /></ResizableTableHead>}
 {columnVisibility.isColumnVisible('revision') && <ResizableTableHead columnId="revision"><TableColumnHeaderWithFilterAndSort columnId="revision" label="Revision" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} /></ResizableTableHead>}
 {columnVisibility.isColumnVisible('age') && <ResizableTableHead columnId="age"><TableColumnHeaderWithFilterAndSort columnId="age" label="Age" sortKey={sortKey} sortOrder={sortOrder} onSort={setSort} filterable={false} distinctValues={[]} selectedFilterValues={new Set()} onFilterChange={() => { }} /></ResizableTableHead>}
 <TableHead className="w-12 text-center"><span className="sr-only">Actions</span><MoreHorizontal className="h-4 w-4 inline-block text-muted-foreground" aria-hidden /></TableHead>
 </TableRow>
 {showTableFilters && (
 <TableRow className="bg-muted/30 hover:bg-muted/30 border-b-2 border-border">
 <TableCell className="w-10 p-1.5" />
 <ResizableTableCell columnId="name" className="p-1.5" />
 {columnVisibility.isColumnVisible('namespace') && (
 <ResizableTableCell columnId="namespace" className="p-1.5">
 <TableFilterCell columnId="namespace" label="Namespace" distinctValues={distinctValuesByColumn.namespace ?? []} selectedFilterValues={columnFilters.namespace ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.namespace} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('owner') && (
 <ResizableTableCell columnId="owner" className="p-1.5">
 <TableFilterCell columnId="owner" label="Owner" distinctValues={distinctValuesByColumn.owner ?? []} selectedFilterValues={columnFilters.owner ?? new Set()} onFilterChange={setColumnFilter} valueCounts={valueCountsByColumn.owner} />
 </ResizableTableCell>
 )}
 {columnVisibility.isColumnVisible('revision') && <ResizableTableCell columnId="revision" className="p-1.5" />}
 {columnVisibility.isColumnVisible('age') && <ResizableTableCell columnId="age" className="p-1.5" />}
 <TableCell className="w-12 p-1.5" />
 </TableRow>
 )}
 </TableHeader>
 <TableBody>
 {isLoading && isConnected && !isError ? (
 <ListPageLoadingShell columnCount={8} resourceName="controller revisions" isLoading={isLoading} onRetry={() => refetch()} />
 ) : isError ? (
 <TableRow>
 <TableCell colSpan={8} className="h-40 text-center">
 <TableErrorState onRetry={() => refetch()} />
 </TableCell>
 </TableRow>
 ) : itemsOnPage.length === 0 ? (
 <TableRow>
 <TableCell colSpan={8} className="h-40 text-center">
 <TableEmptyState
 icon={<History className="h-8 w-8" />}
 title="No Controller Revisions found"
 subtitle={searchQuery || hasActiveFilters || selectedNamespaces.size > 0 ? 'Clear filters to see resources.' : 'ControllerRevisions store revision history for StatefulSets and DaemonSets. They are created automatically when you update workloads.'}
 hasActiveFilters={!!(searchQuery || hasActiveFilters || selectedNamespaces.size > 0)}
 onClearFilters={() => { setSearchQuery(''); setSelectedNamespaces(new Set()); clearAllFilters(); }}
 />
 </TableCell>
 </TableRow>
 ) : (
 itemsOnPage.map((item, idx) => {
 const link = ownerLink(item);
 return (
 <tr key={getItemKey(item)} className={cn(resourceTableRowClassName, idx % 2 === 1 && 'bg-muted/5', selectedItems.has(getItemKey(item)) && 'bg-primary/5')}>
 <TableCell onClick={(e) => { e.stopPropagation(); toggleSelection(item, e); }}><Checkbox checked={selectedItems.has(getItemKey(item))} tabIndex={-1} aria-label={`Select ${item.name}`} /></TableCell>
 <ResizableTableCell columnId="name">
 <Link to={`/controllerrevisions/${item.namespace}/${item.name}`} className="font-medium text-primary hover:underline flex items-center gap-2 truncate">
 <History className="h-4 w-4 text-muted-foreground flex-shrink-0" />
 <span className="truncate font-mono text-sm">{item.name}</span>
 </Link>
 </ResizableTableCell>
 {columnVisibility.isColumnVisible('namespace') && <ResizableTableCell columnId="namespace"><NamespaceBadge namespace={item.namespace} /></ResizableTableCell>}
 {columnVisibility.isColumnVisible('owner') && <ResizableTableCell columnId="owner">{link ? (<Link to={link} className="text-primary hover:underline font-mono text-sm truncate block">{item.ownerKind}/{item.ownerName}</Link>) : (<span className="truncate text-muted-foreground">{item.ownerKind}/{item.ownerName}</span>)}</ResizableTableCell>}
 {columnVisibility.isColumnVisible('revision') && <ResizableTableCell columnId="revision"><Badge variant="outline" className="font-mono">{item.revision}</Badge></ResizableTableCell>}
 {columnVisibility.isColumnVisible('age') && <ResizableTableCell columnId="age" className="text-muted-foreground whitespace-nowrap"><AgeCell age={item.age} timestamp={item.creationTimestamp} /></ResizableTableCell>}
 <TableCell>
 <DropdownMenu>
 <DropdownMenuTrigger asChild>
 <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-foreground hover:bg-muted/60 transition-colors" aria-label="Actions">
 <MoreHorizontal className="h-4 w-4" />
 </Button>
 </DropdownMenuTrigger>
 <DropdownMenuContent align="end" className="w-48">
 <CopyNameDropdownItem name={item.name} />
 <DropdownMenuItem onClick={() => navigate(`/controllerrevisions/${item.namespace}/${item.name}`)} className="gap-2">View Details</DropdownMenuItem>
 {link && (
 <DropdownMenuItem asChild>
 <Link to={link} className="gap-2">View {item.ownerKind}</Link>
 </DropdownMenuItem>
 )}
 <DropdownMenuSeparator />
 <DropdownMenuItem onClick={() => navigate(`/controllerrevisions/${item.namespace}/${item.name}?tab=yaml`)} className="gap-2"><FileText className="h-4 w-4" />Download YAML</DropdownMenuItem>
 <DropdownMenuSeparator />
 <DropdownMenuItem className="gap-2 text-destructive" onClick={() => setDeleteDialog({ open: true, item })} disabled={!isConnected}><Trash2 className="h-4 w-4" />Delete</DropdownMenuItem>
 </DropdownMenuContent>
 </DropdownMenu>
 </TableCell>
 </tr>
 );
 })
 )}
 </TableBody>
 </Table>
 </ResizableTableProvider>
 </ResourceListTableToolbar>

 <DeleteConfirmDialog
 open={deleteDialog.open}
 onOpenChange={(open) => setDeleteDialog({ open, item: open ? deleteDialog.item : null })}
 resourceType="ControllerRevision"
 resourceName={deleteDialog.bulk ? `${selectedItems.size} controller revisions` : (deleteDialog.item?.name || '')}
 namespace={deleteDialog.item?.namespace}
 onConfirm={handleDelete}
 />

 {showCreateWizard && (
 <ResourceCreator
 resourceKind="ControllerRevision"
 onClose={() => setShowCreateWizard(false)}
 onApply={handleApplyCreate}
 defaultYaml={DEFAULT_YAMLS.ControllerRevision}
 />
 )}
 </PageLayout>
 );
}
