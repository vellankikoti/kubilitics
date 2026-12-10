package rest

import (
	"context"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// maxFallbackItems bounds how many objects the direct-API fallback will pull
// into memory for one list request. Above it the response is flagged
// `truncated` instead of silently pretending the partial set is the whole set.
const maxFallbackItems = 5000

// fallbackPageSize is the Limit used for each API-server round trip.
const fallbackPageSize = 500

type listPageFn func(ctx context.Context, namespace string, opts metav1.ListOptions) (*unstructured.UnstructuredList, error)

// listAllPages walks the API server's limit/continue pagination until the list
// is exhausted or maxItems is reached. Servers answering from their watch cache
// report no remainingItemCount, so the only honest total is "what we walked".
func listAllPages(ctx context.Context, list listPageFn, namespace string, base metav1.ListOptions, maxItems int) (items []unstructured.Unstructured, resourceVersion string, truncated bool, err error) {
	opts := base
	opts.Continue = ""
	if opts.Limit <= 0 || opts.Limit > fallbackPageSize {
		opts.Limit = fallbackPageSize
	}
	for {
		part, lerr := list(ctx, namespace, opts)
		if lerr != nil {
			return nil, "", false, lerr
		}
		if part == nil {
			return items, resourceVersion, false, nil
		}
		if resourceVersion == "" {
			resourceVersion = part.GetResourceVersion()
		}
		remaining := maxItems - len(items)
		if len(part.Items) > remaining {
			items = append(items, part.Items[:remaining]...)
			return items, resourceVersion, true, nil
		}
		items = append(items, part.Items...)
		next := part.GetContinue()
		if next == "" {
			return items, resourceVersion, false, nil
		}
		if len(items) >= maxItems {
			return items, resourceVersion, true, nil
		}
		opts.Continue = next
	}
}

// applyListQuery filters, sorts and paginates a complete item set in memory,
// with the same contract as the informer-cache path: case-insensitive
// substring match on name or namespace; default order name then namespace.
// It returns the requested page and the pre-pagination total.
func applyListQuery(items []unstructured.Unstructured, search, sortBy, sortOrder string, offset, limit int) ([]unstructured.Unstructured, int64) {
	if q := strings.ToLower(strings.TrimSpace(search)); q != "" {
		filtered := make([]unstructured.Unstructured, 0, len(items))
		for i := range items {
			if strings.Contains(strings.ToLower(items[i].GetName()), q) ||
				strings.Contains(strings.ToLower(items[i].GetNamespace()), q) {
				filtered = append(filtered, items[i])
			}
		}
		items = filtered
	}
	// Offset paging needs a deterministic order; the API gives none across
	// namespaces. Unknown sort keys fall back to the default rather than
	// scrambling pages.
	if canSortUnstructured(sortBy) && len(items) > 1 {
		sortUnstructuredList(items, sortBy, sortOrder)
	}
	total := int64(len(items))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []unstructured.Unstructured{}, total
	}
	items = items[offset:]
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, total
}
