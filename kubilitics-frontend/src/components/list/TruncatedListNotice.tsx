import { Info } from 'lucide-react';
import { FULL_LIST_LIMIT } from '@/lib/listLimits';

/**
 * Shown above the stat cards when a list is larger than the FULL_LIST_LIMIT
 * the page can load whole. Cards and card filters are computed from the rows
 * the browser holds, so on such lists they cover only those rows. Say so
 * instead of presenting a page-local number as the cluster total.
 */
export function TruncatedListNotice({ total }: { total: number }) {
  return (
    <div
      role="status"
      data-testid="truncated-list-notice"
      className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm text-amber-900 dark:text-amber-200"
    >
      <Info className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
      <span>
        This list has {total.toLocaleString()} items, more than the {FULL_LIST_LIMIT.toLocaleString()} loaded for instant
        filtering. Card counts and card filters cover only the rows loaded in this view. Narrow by namespace or search
        for exact numbers.
      </span>
    </div>
  );
}
