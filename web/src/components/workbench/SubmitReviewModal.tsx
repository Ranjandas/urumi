import { useState } from 'react';
import { Flag } from 'lucide-react';
import type {
  AnswerRecord,
  QuestionCheckResult,
  RenderedQuestion,
  SessionMode,
} from '../../api/types';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { Dialog } from '../ui/Dialog';
import { isQuestionTouched, questionStatus } from './questionStatus';

export interface SubmitReviewModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  questions: RenderedQuestion[];
  answers: Record<string, AnswerRecord>;
  checkResults: Record<string, QuestionCheckResult>;
  visited: ReadonlySet<string>;
  mode: SessionMode;
  allowKeepAlive: boolean;
  onSelectQuestion: (index: number) => void;
  onConfirmSubmit: (keepAlive: boolean) => Promise<void>;
  /** Paths of files in the editor with edits that aren't saved to the lab. */
  unsavedFiles?: string[];
  /** Saves them, and returns false if one couldn't be saved. */
  onSaveFiles?: () => Promise<boolean>;
}

export function SubmitReviewModal({
  open,
  onOpenChange,
  questions,
  answers,
  checkResults,
  visited,
  mode,
  allowKeepAlive,
  onSelectQuestion,
  onConfirmSubmit,
  unsavedFiles = [],
  onSaveFiles,
}: SubmitReviewModalProps) {
  const [savingFiles, setSavingFiles] = useState(false);
  const [saveFailed, setSaveFailed] = useState(false);
  const [keepAlive, setKeepAlive] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const flaggedCount = questions.filter((q) => answers[q.id]?.flagged).length;
  const isTouched = (q: RenderedQuestion) =>
    isQuestionTouched(q, answers[q.id], visited.has(q.id));
  const touchedCount = questions.filter(isTouched).length;

  const saveFiles = async () => {
    setSavingFiles(true);
    setSaveFailed(false);
    setSaveFailed(!(await onSaveFiles?.()));
    setSavingFiles(false);
  };

  const handleSubmit = async () => {
    setSubmitting(true);
    setError(null);
    try {
      await onConfirmSubmit(keepAlive);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to submit session');
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={mode === 'strict' ? 'Review & submit' : 'Finish practice session'}
      description={`${touchedCount} of ${questions.length} answered or visited • ${flaggedCount} flagged for review`}
      maxWidthClass="max-w-xl"
    >
      <div className="p-5 space-y-4">
        <div className="max-h-72 overflow-y-auto divide-y divide-[var(--line)] border border-[var(--line)] rounded-md">
          {questions.map((q, idx) => {
            const status = questionStatus(q, mode, isTouched(q), checkResults[q.id]);
            const flagged = answers[q.id]?.flagged ?? false;
            return (
              <button
                key={q.id}
                type="button"
                onClick={() => {
                  onSelectQuestion(idx);
                  onOpenChange(false);
                }}
                className="w-full flex items-center justify-between gap-3 px-3.5 py-2.5 text-left hover:bg-[var(--well)] cursor-pointer"
              >
                <div className="flex items-center gap-2.5 min-w-0">
                  <span className="font-mono-tabular text-xs font-semibold text-[var(--ink3)] w-6">
                    Q{idx + 1}
                  </span>
                  <span className="text-sm font-medium truncate">{q.title}</span>
                </div>
                <div className="flex items-center gap-1.5 shrink-0">
                  {flagged && (
                    <Badge tone="warn">
                      <Flag className="w-3 h-3 fill-current" />
                      Flagged
                    </Badge>
                  )}
                  <Badge tone={status.tone}>{status.label}</Badge>
                </div>
              </button>
            );
          })}
        </div>

        {unsavedFiles.length > 0 && (
          <div
            role="alert"
            className="flex items-start justify-between gap-3 rounded-md border border-[var(--flagf)]/50 bg-[var(--flagt)] px-3.5 py-2.5 text-xs"
          >
            <div className="min-w-0">
              <span className="font-semibold text-[var(--flag)]">
                {unsavedFiles.length === 1 ? 'A file has unsaved edits.' : `${unsavedFiles.length} files have unsaved edits.`}
              </span>{' '}
              Your score only counts what is saved in the lab.
              <ul className="mt-1 max-h-24 overflow-y-auto font-mono-tabular text-[var(--ink2)]">
                {unsavedFiles.map((path, i) => (
                  <li key={i} className="truncate" title={path}>
                    {path}
                  </li>
                ))}
              </ul>
              {saveFailed && (
                <p className="mt-1 text-[var(--fail)]">
                  Not every file was saved. Select <strong>Keep working</strong>, and the editor shows why.
                </p>
              )}
            </div>
            <Button
              variant="secondary"
              size="sm"
              className="shrink-0"
              disabled={savingFiles || submitting}
              onClick={() => void saveFiles()}
            >
              {savingFiles ? 'Saving...' : unsavedFiles.length === 1 ? 'Save it' : 'Save all'}
            </Button>
          </div>
        )}

        {mode === 'practice' && allowKeepAlive && (
          <label className="flex items-center gap-2.5 rounded-md border border-[var(--line)] bg-[var(--ground)] px-3.5 py-2.5 text-xs cursor-pointer">
            <input
              type="checkbox"
              checked={keepAlive}
              onChange={(e) => setKeepAlive(e.target.checked)}
              className="h-4 w-4 accent-[var(--fill)]"
            />
            <span>
              Keep lab environment running after closing so I can continue experimenting
              <span className="block mt-1 text-[var(--ink2)]">
                The lab keeps using memory, ports and any paid cloud resources, even after you
                close Urumi. To remove it, select <strong>Stop lab</strong> on your score report
                or in the Library.
              </span>
            </span>
          </label>
        )}

        {error && (
          <p className="text-xs text-[var(--fail)]" role="alert">
            {error}
          </p>
        )}

        <div className="flex items-center justify-end gap-2.5 pt-2">
          <Button variant="secondary" onClick={() => onOpenChange(false)} disabled={submitting}>
            Keep working
          </Button>
          <Button variant="primary" onClick={() => void handleSubmit()} disabled={submitting || savingFiles}>
            {submitting
              ? keepAlive
                ? 'Submitting...'
                : 'Submitting & cleaning up...'
              : 'Confirm submit'}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
