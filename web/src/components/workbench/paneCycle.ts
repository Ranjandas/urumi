/** The key that moves between the question, the files and the terminal. */
export const PANE_KEY = 'F6';

/**
 * Picks the pane to move to: the next one, or the one before with Shift. From
 * outside every pane, it starts at the first, or the last going back.
 */
export function nextPaneIndex(count: number, current: number, back: boolean): number {
  if (count === 0) return -1;
  if (current < 0) return back ? count - 1 : 0;
  return (current + (back ? -1 : 1) + count) % count;
}

/** Says whether a key press is the pane key, with nothing but Shift held. */
export function isPaneKey(e: Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'altKey' | 'metaKey'>): boolean {
  return e.key === PANE_KEY && !e.ctrlKey && !e.altKey && !e.metaKey;
}
