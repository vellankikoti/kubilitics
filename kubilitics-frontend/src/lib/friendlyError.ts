/**
 * Turns thrown values into text that is safe to show a user (FE-8).
 *
 * Programming errors ("null is not an object (evaluating 't.slice')") are
 * meaningless to users and look like a broken product. Show a plain message
 * and keep the raw text behind a "Details" disclosure for bug reports.
 * Errors that already carry a deliberate message (backend API errors) pass
 * through.
 */

const PROGRAMMING_ERROR_NAMES = new Set(['TypeError', 'ReferenceError', 'RangeError', 'SyntaxError']);

const PROGRAMMING_ERROR_PATTERNS = [
  /is not an object/i,
  /is not a function/i,
  /is not iterable/i,
  /cannot read propert/i,
  /cannot set propert/i,
  /undefined is not/i,
  /null is not/i,
  /\(evaluating '/i,
  /is not defined/i,
];

export function isProgrammingError(error: unknown): boolean {
  if (!error) return false;
  const e = error as { name?: string; message?: string };
  if (e.name && PROGRAMMING_ERROR_NAMES.has(e.name)) return true;
  const msg = typeof e.message === 'string' ? e.message : '';
  return PROGRAMMING_ERROR_PATTERNS.some((p) => p.test(msg));
}

export const GENERIC_ERROR_MESSAGE =
  'Something went wrong while showing this. Try again; if it keeps happening, copy the details below into a bug report.';

/** User-facing message for an unknown thrown value. */
export function friendlyErrorMessage(error: unknown, fallback = GENERIC_ERROR_MESSAGE): string {
  if (isProgrammingError(error)) return GENERIC_ERROR_MESSAGE;
  const msg = (error as { message?: unknown } | null | undefined)?.message;
  return typeof msg === 'string' && msg.trim() ? msg : fallback;
}

/** Raw technical text for the collapsible details block. */
export function technicalDetails(error: unknown): string {
  if (!error) return '';
  const e = error as { name?: string; message?: string };
  return [e.name, e.message].filter(Boolean).join(': ') || String(error);
}
