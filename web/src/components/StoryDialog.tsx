import { lazy, Suspense, useEffect } from 'react';
import { X } from 'lucide-react';
import { RawDialog } from './ui/Dialog';

const Story = lazy(() => import('./Story'));

export interface StoryDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** Marks the history entry the story adds, so Back closes the story instead of leaving Urumi. */
const STORY_STATE = 'urumi-story';

/**
 * Back, or swiping back on a touchpad, closes the story. Opening it adds a history entry; Back removes it and
 * closes the story. Closing it any other way removes the entry too, so Back afterwards does what it did before.
 */
function useBackCloses(open: boolean, onOpenChange: (open: boolean) => void) {
  // Both checks look at the current entry, so running twice (as React's strict mode does) adds only one.
  useEffect(() => {
    const onStoryEntry = Boolean(window.history.state?.[STORY_STATE]);
    if (open && !onStoryEntry) window.history.pushState({ [STORY_STATE]: true }, '');
    if (!open && onStoryEntry) window.history.back();
  }, [open]);

  useEffect(() => {
    const onPop = () => {
      if (!window.history.state?.[STORY_STATE]) onOpenChange(false);
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, [onOpenChange]);
}

/** What an urumi is and why the app is named after it, in a window over the library. The docs show the same story. */
export function StoryDialog({ open, onOpenChange }: StoryDialogProps) {
  useBackCloses(open, onOpenChange);

  return (
    <RawDialog.Root open={open} onOpenChange={onOpenChange}>
      <RawDialog.Portal>
        <RawDialog.Backdrop className="story-backdrop fixed inset-0 z-50 bg-[var(--shade)]/60 backdrop-blur-[2px]" />
        <RawDialog.Popup className="story-window fixed inset-0 z-50 flex flex-col bg-[var(--surface)] text-[var(--ink)] focus:outline-none sm:inset-auto sm:left-1/2 sm:top-1/2 sm:h-[min(56rem,calc(100dvh-4rem))] sm:w-[min(62rem,calc(100vw-4rem))] sm:-translate-x-1/2 sm:-translate-y-1/2 sm:overflow-hidden sm:rounded-xl sm:shadow-2xl">
          <header className="flex shrink-0 items-center justify-between gap-4 border-b border-[var(--line)] bg-[var(--surface)] px-5 py-3">
            <RawDialog.Title className="font-display text-lg font-semibold">
              The story behind Urumi
            </RawDialog.Title>
            <RawDialog.Close
              aria-label="Close the story"
              className="rounded p-1.5 text-[var(--ink3)] hover:bg-[var(--well)] hover:text-[var(--ink)] cursor-pointer"
            >
              <X className="w-5 h-5" />
            </RawDialog.Close>
          </header>
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain bg-[var(--ground)] px-4 py-6 sm:px-8 sm:py-10">
            <div className="mx-auto max-w-3xl">
              <Suspense fallback={null}>
                <Story />
              </Suspense>
            </div>
          </div>
        </RawDialog.Popup>
      </RawDialog.Portal>
    </RawDialog.Root>
  );
}
