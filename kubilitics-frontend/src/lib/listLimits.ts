/**
 * Largest list a page loads whole for client-side filtering, sorting, counting
 * and paging. Matches the backend's per-request cap. A list that reaches this
 * size is treated as truncated and the page stays on server pagination.
 */
export const FULL_LIST_LIMIT = 5000;
