import { useState, type ReactNode } from 'react';
import { Button } from '../ui/Button';

interface UnsavedFilesNoticeProps {
  files: string[];
  /** Saves every file. False means at least one was not saved. */
  onSave: () => Promise<boolean>;
  /** Why it matters here, after "A file has unsaved edits." */
  children: ReactNode;
  /** What to do when a file was not saved, after "Not every file was saved." */
  failedHint: ReactNode;
  /** Replaces "Save it" and "Save all". */
  saveLabel?: string;
  disabled?: boolean;
  /** Tells the parent while files are being saved. */
  onSavingChange?: (saving: boolean) => void;
  /** Use "status" where the notice comes and goes while the person types. */
  role?: 'alert' | 'status';
}

/** Names the files that have edits Urumi can't see yet, with a button to save them. */
export function UnsavedFilesNotice({
  files,
  onSave,
  children,
  failedHint,
  saveLabel,
  disabled = false,
  onSavingChange,
  role = 'alert',
}: UnsavedFilesNoticeProps) {
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);

  const save = async () => {
    setSaving(true);
    onSavingChange?.(true);
    setFailed(false);
    try {
      setFailed(!(await onSave()));
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
      onSavingChange?.(false);
    }
  };

  if (files.length === 0) return null;
  return (
    <div
      role={role}
      className="flex items-start justify-between gap-3 rounded-md border border-[var(--flagf)]/50 bg-[var(--flagt)] px-3.5 py-2.5 text-xs"
    >
      <div className="min-w-0">
        <span className="font-semibold text-[var(--flag)]">
          {files.length === 1 ? 'A file has unsaved edits.' : `${files.length} files have unsaved edits.`}
        </span>{' '}
        {children}
        <ul className="mt-1 max-h-24 overflow-y-auto font-mono-tabular text-[var(--ink2)]">
          {files.map((path, i) => (
            <li key={i} className="truncate" title={path}>
              {path}
            </li>
          ))}
        </ul>
        {failed && <p className="mt-1 text-[var(--fail)]">Not every file was saved. {failedHint}</p>}
      </div>
      <Button
        type="button"
        variant="secondary"
        size="sm"
        className="shrink-0"
        disabled={saving || disabled}
        onClick={() => void save()}
      >
        {saving ? 'Saving...' : (saveLabel ?? (files.length === 1 ? 'Save it' : 'Save all'))}
      </Button>
    </div>
  );
}
