import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, renderHook } from '@testing-library/react';
import { useLeaveWarning } from './leaveWarning';

afterEach(cleanup);

function leave(): Event {
  const e = new Event('beforeunload', { cancelable: true });
  window.dispatchEvent(e);
  return e;
}

describe('useLeaveWarning', () => {
  it('asks before leaving only while on', () => {
    const { rerender, unmount } = renderHook(({ on }) => useLeaveWarning(on), { initialProps: { on: true } });
    expect(leave().defaultPrevented).toBe(true);

    rerender({ on: false });
    expect(leave().defaultPrevented).toBe(false);

    rerender({ on: true });
    unmount();
    expect(leave().defaultPrevented).toBe(false);
  });
});
