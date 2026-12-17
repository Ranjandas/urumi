import { describe, expect, it } from 'vitest';
import { splitInput } from './splitInput';

describe('splitInput', () => {
  it('keeps a 1 MB paste complete and in order in small pieces', () => {
    const paste = 'line é 終\n'.repeat(100_000);
    const chunks = splitInput(paste);
    expect(Math.max(...chunks.map((c) => c.length))).toBeLessThanOrEqual(16 * 1024);
    const decoder = new TextDecoder();
    const joined = chunks.map((c) => decoder.decode(c, { stream: true })).join('');
    expect(joined === paste).toBe(true);
  });
});
