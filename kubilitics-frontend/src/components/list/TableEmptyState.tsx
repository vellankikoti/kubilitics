import { type ReactNode } from 'react';
import { Button } from '@/components/ui/button';
import { Loader2, Plus, WifiOff } from 'lucide-react';
import { cn } from '@/lib/utils';
import { useConnectionStatus } from '@/hooks/useConnectionStatus';
import { useActiveClusterId } from '@/hooks/useActiveClusterId';
import { useClusterReachability } from '@/hooks/useClusterReachability';

export interface TableEmptyStateProps {
  /** Resource-specific icon (e.g. from KubernetesIcons or lucide-react) */
  icon: ReactNode;
  /** Title, e.g. "No Deployments found" */
  title: string;
  /** Optional subtitle for context, e.g. "No deployments in this namespace" or "Clear filters to see resources" */
  subtitle?: ReactNode;
  /** Show "Clear filters" button when user has active search/filters */
  hasActiveFilters?: boolean;
  onClearFilters?: () => void;
  /** When creation is supported: label for the create button, e.g. "Create Deployment" */
  createLabel?: string;
  /** When creation is supported: opens ResourceCreator or create flow */
  onCreate?: () => void;
  className?: string;
}

/**
 * Standard empty state for list page tables. Use when the table has no rows to display.
 * Shows resource icon, title, optional subtitle, optional "Clear filters", and optional "Create" button.
 * Apple-level UX with slide-up animation, accessible semantics, and prominent actions.
 */
export function TableEmptyState({
  icon,
  title,
  subtitle,
  hasActiveFilters,
  onClearFilters,
  createLabel,
  onCreate,
  className,
}: TableEmptyStateProps) {
  const { isConnected } = useConnectionStatus();
  const activeClusterId = useActiveClusterId();
  // User-reported regression (2026-12-06): a Pods page showed "No Pods
  // found" — indistinguishable from "this cluster genuinely has zero
  // pods" — while the sidebar badge (reading the same cluster) still
  // showed a real cached pod count, because the cluster's connection was
  // still being established (or had dropped) and this component never
  // checked that. useClusterReachability is the one canonical signal
  // every other part of the UI (sidebar, health score, dashboard cards)
  // already defers to — this is every resource-list page's empty state,
  // so fixing it here fixes all of them at once instead of per-page.
  const reachability = useClusterReachability(activeClusterId ?? undefined);

  if (!isConnected) {
    return (
      <div
        className={cn('empty-state animate-slide-up', className)}
        role="status"
        aria-label="No cluster connected"
      >
        <div className="empty-state-icon [&>svg]:h-8 [&>svg]:w-8 [&>svg]:opacity-70 text-muted-foreground">
          <WifiOff className="h-8 w-8" />
        </div>
        <div className="space-y-2">
          <h3 className="empty-state-title">No cluster connected</h3>
          <p className="empty-state-description">Connect a Kubernetes cluster to view resources.</p>
        </div>
      </div>
    );
  }

  if (reachability.status === 'connecting' || reachability.status === 'unknown') {
    return (
      <div
        className={cn('empty-state animate-slide-up', className)}
        role="status"
        aria-label="Connecting to cluster"
      >
        <div className="empty-state-icon [&>svg]:h-8 [&>svg]:w-8 [&>svg]:opacity-70 text-muted-foreground">
          <Loader2 className="h-8 w-8 animate-spin" />
        </div>
        <div className="space-y-2">
          <h3 className="empty-state-title">Connecting to cluster…</h3>
          <p className="empty-state-description">Resource data isn't confirmed yet — this is not necessarily an empty list.</p>
        </div>
      </div>
    );
  }

  if (reachability.status === 'unreachable' || reachability.status === 'error') {
    return (
      <div
        className={cn('empty-state animate-slide-up', className)}
        role="status"
        aria-label="Cluster unreachable"
      >
        <div className="empty-state-icon [&>svg]:h-8 [&>svg]:w-8 [&>svg]:opacity-70 text-muted-foreground">
          <WifiOff className="h-8 w-8" />
        </div>
        <div className="space-y-2">
          <h3 className="empty-state-title">Cluster unreachable</h3>
          <p className="empty-state-description">This list is empty because the cluster can't be reached right now — not because it has no resources.</p>
        </div>
      </div>
    );
  }

  const ariaLabel = hasActiveFilters
    ? `${title}. Clear filters to see resources`
    : title;

  return (
    <div
      className={cn('empty-state animate-slide-up', className)}
      role="status"
      aria-label={ariaLabel}
    >
      <div className="empty-state-icon [&>svg]:h-8 [&>svg]:w-8 [&>svg]:opacity-70 text-muted-foreground">
        {icon}
      </div>
      <div className="space-y-2">
        <h3 className="empty-state-title">{title}</h3>
        {subtitle && <p className="empty-state-description">{subtitle}</p>}
      </div>
      <div className="flex flex-wrap items-center justify-center gap-3 mt-6">
        {hasActiveFilters && onClearFilters && (
          <Button
            variant="outline"
            size="sm"
            className="gap-2 press-effect"
            onClick={onClearFilters}
            aria-label="Clear active filters"
          >
            Clear filters
          </Button>
        )}
        {createLabel && onCreate && (
          <Button
            size="sm"
            className="gap-2 press-effect"
            onClick={onCreate}
            aria-label={`Create new ${createLabel.toLowerCase()}`}
          >
            <Plus className="h-4 w-4" />
            {createLabel}
          </Button>
        )}
      </div>
    </div>
  );
}
