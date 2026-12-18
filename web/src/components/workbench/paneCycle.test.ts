import { describe, expect, it } from 'vitest';
import { isPaneKey, nextPaneIndex } from './paneCycle';

describe('nextPaneIndex', () => {
  it('goes round the panes both ways', () => {
    expect(nextPaneIndex(3, 0, false)).toBe(1);
    expect(nextPaneIndex(3, 2, false)).toBe(0);
    expect(nextPaneIndex(3, 0, true)).toBe(2);
  });

  it('starts at an end from outside the panes', () => {
    expect(nextPaneIndex(3, -1, false)).toBe(0);
    expect(nextPaneIndex(3, -1, true)).toBe(2);
    expect(nextPaneIndex(0, -1, false)).toBe(-1);
  });
});

describe('isPaneKey', () => {
  const key = { key: 'F6', ctrlKey: false, altKey: false, metaKey: false };
  it('takes F6 and Shift+F6 only', () => {
    expect(isPaneKey(key)).toBe(true);
    expect(isPaneKey({ ...key, ctrlKey: true })).toBe(false);
    expect(isPaneKey({ ...key, key: 'Tab' })).toBe(false);
  });
});
