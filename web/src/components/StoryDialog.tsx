import { lazy, Suspense } from 'react';
import { X } from 'lucide-react';
import { RawDialog } from './ui/Dialog';

const Story = lazy(() => import('./Story'));

export interface StoryDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** What an urumi is and why the app is named after it. The docs show the same story. */
export function StoryDialog({ open, onOpenChange }: StoryDialogProps) {
  return (
    <RawDialog.Root open={open} onOpenChange={onOpenChange}>
      <RawDialog.Portal>
        <RawDialog.Popup className="fixed inset-0 z-50 flex flex-col bg-[var(--ground)] text-[var(--ink)] focus:outline-none">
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
          <div className="min-h-0 flex-1 overflow-y-auto px-4 py-6 sm:px-8 sm:py-10">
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
