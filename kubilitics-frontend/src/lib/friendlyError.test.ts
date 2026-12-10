import { describe, it, expect } from 'vitest';
import { friendlyErrorMessage, isProgrammingError, technicalDetails, GENERIC_ERROR_MESSAGE } from './friendlyError';

describe('friendlyError', () => {
  it('hides raw JS engine errors', () => {
    const err = new TypeError("null is not an object (evaluating 't.slice')");
    expect(isProgrammingError(err)).toBe(true);
    expect(friendlyErrorMessage(err)).toBe(GENERIC_ERROR_MESSAGE);
    expect(technicalDetails(err)).toContain('t.slice');
  });

  it('hides engine messages even when not a TypeError instance', () => {
    expect(friendlyErrorMessage({ message: "Cannot read properties of undefined (reading 'x')" })).toBe(GENERIC_ERROR_MESSAGE);
  });

  it('passes deliberate messages through', () => {
    expect(friendlyErrorMessage(new Error('Backend API error: 503 - cluster unreachable'))).toContain('503');
  });

  it('falls back for empty/unknown values', () => {
    expect(friendlyErrorMessage(undefined)).toBe(GENERIC_ERROR_MESSAGE);
    expect(friendlyErrorMessage(null, 'custom')).toBe('custom');
  });
});
