import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { X } from 'lucide-react';
import type { ReactNode } from 'react';

export interface DrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  subtitle?: string;
  children: ReactNode;
}

export function Drawer({ open, onOpenChange, title, subtitle, children }: DrawerProps) {
  return (
    <BaseDialog.Root open={open} onOpenChange={onOpenChange}>
      <BaseDialog.Portal>
        <BaseDialog.Backdrop className="fixed inset-0 z-50 bg-[var(--shade)]/45 backdrop-blur-[1px]" />
        <BaseDialog.Popup className="fixed inset-y-0 right-0 z-50 flex w-full max-w-md flex-col border-l border-[var(--line)] bg-[var(--surface)] text-[var(--ink)] shadow-2xl focus:outline-none">
          <div className="flex items-start justify-between gap-4 border-b border-[var(--line)] px-5 py-4">
            <div>
              <BaseDialog.Title className="font-display text-lg font-semibold">
                {title}
              </BaseDialog.Title>
              {subtitle && (
                <BaseDialog.Description className="mt-0.5 text-xs text-[var(--ink2)]">
                  {subtitle}
                </BaseDialog.Description>
              )}
            </div>
            <BaseDialog.Close
              aria-label="Close drawer"
              className="rounded p-1.5 text-[var(--ink3)] hover:bg-[var(--well)] hover:text-[var(--ink)] cursor-pointer"
            >
              <X className="w-4 h-4" />
            </BaseDialog.Close>
          </div>
          <div className="flex-1 overflow-y-auto p-5">{children}</div>
        </BaseDialog.Popup>
      </BaseDialog.Portal>
    </BaseDialog.Root>
  );
}
