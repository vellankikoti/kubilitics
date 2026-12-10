/**
 * Largest list a page loads whole for client-side filtering, sorting, counting
 * and paging. Matches the backend's per-request cap. A list that reaches this
 * size is "truncated": the page switches to server pagination AND server-side
 * facets, so stat cards and card filters stay exact (see useServerFacets).
 *
 * VITE_FULL_LIST_LIMIT lowers it for testing (e.g. 5) so the server-side path
 * can be exercised against a small cluster. It can never exceed the backend cap.
 */
const BACKEND_LIST_CAP = 5000;
const override = Number(import.meta.env?.VITE_FULL_LIST_LIMIT);
export const FULL_LIST_LIMIT =
  Number.isInteger(override) && override > 0 && override <= BACKEND_LIST_CAP ? override : BACKEND_LIST_CAP;
