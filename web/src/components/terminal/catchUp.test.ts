import { describe, expect, it } from 'vitest';
import { CATCH_UP_WINDOW_MS, MAX_CATCH_UPS, shouldCatchUp } from './catchUp';

describe('shouldCatchUp', () => {
  it('connects again a few times, then stops', () => {
    const tries: number[] = [];
    for (let i = 0; i < MAX_CATCH_UPS; i++) {
      expect(shouldCatchUp(tries, 1000 + i)).toBe(true);
    }
    expect(shouldCatchUp(tries, 2000)).toBe(false);
  });

  it('forgets old tries', () => {
    const tries: number[] = [];
    for (let i = 0; i < MAX_CATCH_UPS; i++) {
      shouldCatchUp(tries, i);
    }
    expect(shouldCatchUp(tries, CATCH_UP_WINDOW_MS + MAX_CATCH_UPS)).toBe(true);
  });
});
