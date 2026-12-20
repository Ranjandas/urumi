import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';
import { useZenMode } from './zenMode';

describe('useZenMode', () => {
  beforeEach(() => sessionStorage.clear());

  it('turns on and off without touching full screen', () => {
    const { result } = renderHook(() => useZenMode('zen:s1'));
    expect(result.current.zen).toBe(false);
    act(() => result.current.toggle());
    expect(result.current.zen).toBe(true);
    expect(document.fullscreenElement ?? null).toBeNull();
    act(() => result.current.toggle());
    expect(result.current.zen).toBe(false);
  });

  it('is remembered for each lab session', () => {
    const first = renderHook(() => useZenMode('zen:s1'));
    act(() => first.result.current.toggle());
    first.unmount();

    expect(renderHook(() => useZenMode('zen:s1')).result.current.zen).toBe(true);
    expect(renderHook(() => useZenMode('zen:s2')).result.current.zen).toBe(false);
  });
});
