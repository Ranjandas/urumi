import { useCallback, useState } from 'react';

function readStored(key: string): boolean {
  try {
    return sessionStorage.getItem(key) === '1';
  } catch {
    return false;
  }
}

function writeStored(key: string, on: boolean) {
  try {
    if (on) sessionStorage.setItem(key, '1');
    else sessionStorage.removeItem(key);
  } catch {
    // Storage can be blocked; Zen Mode then lasts until the page reloads.
  }
}

/**
 * Zen Mode: a quieter workbench, with a thin header and no question rail. It is
 * kept apart from full screen, which works across the whole app, and is
 * remembered for each lab session.
 */
export function useZenMode(storageKey: string) {
  const [zen, setZen] = useState(() => readStored(storageKey));

  const toggle = useCallback(() => {
    const next = !zen;
    setZen(next);
    writeStored(storageKey, next);
  }, [storageKey, zen]);

  return { zen, toggle };
}
