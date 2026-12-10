import { describe, it, expect, vi } from 'vitest';
import { parseWsFrame } from './useBackendWebSocket';

describe('parseWsFrame (REL-7)', () => {
  it('parses a single message', () => {
    expect(parseWsFrame('{"type":"a"}')).toEqual([{ type: 'a' }]);
  });
  it('parses newline-coalesced bursts instead of dropping them', () => {
    expect(parseWsFrame('{"type":"a"}\n{"type":"b"}\n\n{"type":"c"}\n')).toEqual([
      { type: 'a' }, { type: 'b' }, { type: 'c' },
    ]);
  });
  it('skips a malformed line but keeps the rest', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    expect(parseWsFrame('{"type":"a"}\nnot-json\n{"type":"c"}')).toEqual([{ type: 'a' }, { type: 'c' }]);
    warn.mockRestore();
  });
  it('ignores binary frames', () => {
    expect(parseWsFrame(new ArrayBuffer(4))).toEqual([]);
  });
});
