import { useEffect } from 'react';

/**
 * Asks the browser to confirm before the page is closed or reloaded, while `on` is true.
 *
 * Browsers keep some shortcuts for themselves, and a page can't stop them: Ctrl+W, Ctrl+T, Ctrl+N and Ctrl+Q on Linux
 * and Windows, Cmd+W and Cmd+Q on macOS. In a lab, Ctrl+W deletes a word in bash and starts window commands in vim,
 * so one press can close the tab. The browser's own "Leave site?" prompt is the one thing every browser still shows.
 * It needs the page to have had a key press or click first, which typing in the terminal gives.
 *
 * Moving around inside Urumi only changes the URL's hash, so it never triggers the prompt.
 */
export function useLeaveWarning(on: boolean) {
  useEffect(() => {
    if (!on) return;
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      // Older Chrome and Safari show the prompt only when returnValue is set.
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, [on]);
}
