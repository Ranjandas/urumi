/** Close code the server sends when a page falls too far behind a terminal's output. */
export const PTY_CLOSE_BEHIND = 4000;

/** How many times a page may connect again on its own within {@link CATCH_UP_WINDOW_MS}. */
export const MAX_CATCH_UPS = 3;
export const CATCH_UP_WINDOW_MS = 30_000;

/**
 * Says whether the page should connect again after falling behind, and records the try.
 * A page that keeps falling behind stops after a few tries, so it shows Disconnected
 * instead of connecting over and over.
 */
export function shouldCatchUp(tries: number[], now: number): boolean {
  const recent = tries.filter((t) => now - t < CATCH_UP_WINDOW_MS);
  tries.length = 0;
  tries.push(...recent);
  if (recent.length >= MAX_CATCH_UPS) {
    return false;
  }
  tries.push(now);
  return true;
}
