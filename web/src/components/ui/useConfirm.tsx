import { useCallback, useRef, useState, type ReactNode } from 'react';
import { Button } from './Button';
import { Dialog } from './Dialog';

export interface ConfirmOptions {
  title: string;
  body: ReactNode;
  confirmLabel: string;
  /** A wider dialog, such as 'max-w-2xl'. */
  maxWidthClass?: string;
  /** The confirm button is red, for answers that remove a protection. */
  danger?: boolean;
}

/** Asks a question in a dialog. Render the returned element, and await confirm() for the answer. */
export function useConfirm(): [(options: ConfirmOptions) => Promise<boolean>, ReactNode] {
  const [options, setOptions] = useState<ConfirmOptions | null>(null);
  const resolveRef = useRef<((answer: boolean) => void) | null>(null);

  const answer = useCallback((value: boolean) => {
    resolveRef.current?.(value);
    resolveRef.current = null;
    setOptions(null);
  }, []);

  const confirm = useCallback(
    (next: ConfirmOptions) =>
      new Promise<boolean>((resolve) => {
        resolveRef.current?.(false);
        resolveRef.current = resolve;
        setOptions(next);
      }),
    [],
  );

  const element = options && (
    <Dialog
      open
      onOpenChange={(open) => !open && answer(false)}
      title={options.title}
      maxWidthClass={options.maxWidthClass}
    >
      <div className="px-5 py-4 space-y-4 text-sm">
        <div className="space-y-2 max-h-[65vh] overflow-y-auto -mx-1 px-1">{options.body}</div>
        <div className="flex justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={() => answer(false)}>
            Cancel
          </Button>
          <Button variant={options.danger ? 'danger' : 'primary'} size="sm" onClick={() => answer(true)}>
            {options.confirmLabel}
          </Button>
        </div>
      </div>
    </Dialog>
  );
  return [confirm, element];
}

export interface Choice<T extends string> {
  value: T;
  label: string;
  variant?: 'primary' | 'secondary' | 'danger';
}

export interface ChooseOptions<T extends string> {
  title: string;
  body: ReactNode;
  /** The answers, left to right. Cancel comes first and answers null. */
  choices: Choice<T>[];
  maxWidthClass?: string;
}

/** Asks a question with several answers in a dialog. Render the returned element, and await choose() for the answer. */
export function useChoose<T extends string>(): [(options: ChooseOptions<T>) => Promise<T | null>, ReactNode] {
  const [options, setOptions] = useState<ChooseOptions<T> | null>(null);
  const resolveRef = useRef<((answer: T | null) => void) | null>(null);

  const answer = useCallback((value: T | null) => {
    resolveRef.current?.(value);
    resolveRef.current = null;
    setOptions(null);
  }, []);

  const choose = useCallback(
    (next: ChooseOptions<T>) =>
      new Promise<T | null>((resolve) => {
        resolveRef.current?.(null);
        resolveRef.current = resolve;
        setOptions(next);
      }),
    [],
  );

  const element = options && (
    <Dialog
      open
      onOpenChange={(open) => !open && answer(null)}
      title={options.title}
      maxWidthClass={options.maxWidthClass}
    >
      <div className="px-5 py-4 space-y-4 text-sm">
        <div className="space-y-2 max-h-[65vh] overflow-y-auto -mx-1 px-1">{options.body}</div>
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={() => answer(null)}>
            Cancel
          </Button>
          {options.choices.map((c) => (
            <Button key={c.value} variant={c.variant ?? 'secondary'} size="sm" onClick={() => answer(c.value)}>
              {c.label}
            </Button>
          ))}
        </div>
      </div>
    </Dialog>
  );
  return [choose, element];
}
