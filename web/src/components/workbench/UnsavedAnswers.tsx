import { useEffect, useState } from 'react';
import { AlertTriangle } from 'lucide-react';
import type { RenderedQuestion } from '../../api/types';
import { Button } from '../ui/Button';
import type { SaveState } from './answerSaver';

export interface UnsavedAnswersProps {
  questions: RenderedQuestion[];
  states: Record<string, SaveState>;
  /** Left out when the session has ended, and another try can't work. */
  onRetry?: () => void;
}

/** Says which answers couldn't be saved, whichever question is open, and when they are saved after all. */
export function UnsavedAnswers({ questions, states, onRetry }: UnsavedAnswersProps) {
  const failed = questions.flatMap((q, i) =>
    states[q.id]?.status === 'failed' ? [{ number: i + 1, state: states[q.id] }] : [],
  );
  const anyFailed = failed.length > 0;
  const [hadFailed, setHadFailed] = useState(false);
  useEffect(() => {
    if (anyFailed) setHadFailed(true);
  }, [anyFailed]);

  const numbers = failed.map((f) => f.number);
  const list =
    numbers.length > 1 ? `${numbers.slice(0, -1).join(', ')} and ${numbers.at(-1)}` : `${numbers[0]}`;
  const retrying = failed.some((f) => f.state.retrying);

  return (
    <>
      <span role="status" className="sr-only">
        {hadFailed && !anyFailed ? 'Your answers are saved.' : ''}
      </span>
      {anyFailed && (
        <div className="flex items-center justify-between gap-3 border-b border-[var(--fail)]/35 bg-[var(--fail)]/10 px-4 py-2 text-xs text-[var(--ink)]">
          <div role="alert" className="flex items-start gap-2 min-w-0">
            <AlertTriangle className="h-4 w-4 shrink-0 text-[var(--fail)] mt-0.5" />
            <div className="min-w-0">
              <span className="font-semibold">
                {numbers.length > 1
                  ? `Your answers to questions ${list} aren't saved.`
                  : `Your answer to question ${list} isn't saved.`}
              </span>{' '}
              <span className="text-[var(--ink2)]">
                {failed[0].state.reason}
                {retrying ? ' Urumi keeps trying. Leave this page open.' : ''}
              </span>
            </div>
          </div>
          {onRetry && (
            <Button variant="secondary" size="sm" className="shrink-0" onClick={onRetry}>
              Retry now
            </Button>
          )}
        </div>
      )}
    </>
  );
}
