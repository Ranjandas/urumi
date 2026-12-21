import { useCallback, useEffect, useState } from 'react';
import { Maximize, Minimize } from 'lucide-react';
import { Button, type ButtonVariant } from './Button';

/** The full screen shortcut, as shown to people. */
export const FULLSCREEN_KEY_LABEL = 'Ctrl+Shift+F';

/** The same shortcut, spelled for aria-keyshortcuts. */
export const FULLSCREEN_KEY_ARIA = 'Control+Shift+F';

/** Says whether a key press is the full screen shortcut: Ctrl+Shift+F, on every platform. */
export function isFullscreenKey(
  e: Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'shiftKey' | 'altKey' | 'metaKey'>,
): boolean {
  return e.ctrlKey && e.shiftKey && !e.altKey && !e.metaKey && e.key.toLowerCase() === 'f';
}

// Keyboard Lock is only in Chromium browsers, and TypeScript does not describe it.
interface KeyboardLock {
  lock?: (keys?: string[]) => Promise<void>;
  unlock?: () => void;
}

function keyboardLock(): KeyboardLock | undefined {
  return (navigator as Navigator & { keyboard?: KeyboardLock }).keyboard;
}

/**
 * The keys the page takes from the browser in full screen, where Keyboard Lock allows it (Chromium only). Esc stays
 * with vim and the editor. W, T, N and Q keep Ctrl+W (delete a word, vim window commands, nano search), Ctrl+T,
 * Ctrl+N and Ctrl+Q for the terminal instead of closing the tab or opening a new one. Each lock() replaces the last
 * list, so this is the whole list. Never call lock() with no list: that takes Alt+Tab too.
 */
export const LOCKED_KEYS = ['Escape', 'KeyW', 'KeyT', 'KeyN', 'KeyQ'];

/** Makes the whole page full screen, or leaves full screen. */
export function toggleFullscreen() {
  if (document.fullscreenElement) {
    void document.exitFullscreen().catch(() => {});
  } else if (document.fullscreenEnabled) {
    // The whole document, so dialogs and menus in portals still show.
    document.documentElement.requestFullscreen({ navigationUI: 'hide' }).catch(() => {});
  }
}

/**
 * Follows the page in and out of full screen. Esc leaves full screen in every
 * browser, and people press it all the time in vim; where the browser allows
 * it, Esc goes to the page instead, and holding it leaves full screen. The
 * browser's tab and window shortcuts go to the page too: see LOCKED_KEYS.
 */
export function useFullscreen() {
  const [fullscreen, setFullscreen] = useState(() => Boolean(document.fullscreenElement));

  useEffect(() => {
    const onChange = () => {
      const on = Boolean(document.fullscreenElement);
      setFullscreen(on);
      if (on) keyboardLock()?.lock?.(LOCKED_KEYS).catch(() => {});
      else keyboardLock()?.unlock?.();
    };
    document.addEventListener('fullscreenchange', onChange);
    return () => document.removeEventListener('fullscreenchange', onChange);
  }, []);

  return { fullscreen, canFullscreen: Boolean(document.fullscreenEnabled) };
}

/** Ctrl+Shift+F, anywhere in the app. Caught before the terminal and the editor see it. */
export function useFullscreenShortcut() {
  const onKeyDown = useCallback((e: KeyboardEvent) => {
    if (!isFullscreenKey(e) || e.repeat) return;
    e.preventDefault();
    e.stopPropagation();
    toggleFullscreen();
  }, []);

  useEffect(() => {
    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
  }, [onKeyDown]);
}

/** The full screen button. It hides itself where the browser can't go full screen. */
export function FullscreenButton({ variant = 'ghost' }: { variant?: ButtonVariant }) {
  const { fullscreen, canFullscreen } = useFullscreen();
  if (!canFullscreen) return null;
  const label = fullscreen ? 'Exit full screen' : 'Full screen';
  return (
    <Button
      variant={variant}
      size="sm"
      onClick={toggleFullscreen}
      aria-label={label}
      aria-keyshortcuts={FULLSCREEN_KEY_ARIA}
      title={`${label} (${FULLSCREEN_KEY_LABEL})`}
    >
      {fullscreen ? <Minimize className="w-4 h-4" /> : <Maximize className="w-4 h-4" />}
    </Button>
  );
}
