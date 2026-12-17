import { GhosttyAdapter } from './GhosttyAdapter';
import type { TerminalEngine } from './TerminalEngine';
import { XtermAdapter } from './XtermAdapter';

/**
 * Instantiates the primary ghostty-web Zig/WASM terminal engine,
 * transparently falling back to xterm.js if WASM cannot initialize.
 */
export async function createTerminalEngine(fontSize: number): Promise<TerminalEngine> {
  try {
    return await GhosttyAdapter.create(fontSize);
  } catch {
    return new XtermAdapter(fontSize);
  }
}
