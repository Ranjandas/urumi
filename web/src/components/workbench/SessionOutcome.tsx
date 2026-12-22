import { useState, type ReactNode } from 'react';
import { AlertTriangle, Loader2 } from 'lucide-react';
import type { SessionState } from '../../api/types';
import { UrumiMark } from '../brand/UrumiMark';
import { Button } from '../ui/Button';

export interface SessionStatus {
  state: SessionState;
  errorMessage?: string;
  /** No process runs this session any more. */
  interrupted?: boolean;
}

/** True once a session has left the workbench for good. */
export function isSettling(state: SessionState): boolean {
  return state !== 'preflight' && state !== 'provisioning' && state !== 'active' && state !== 'paused';
}

/** True when the session's lab is gone, kept or stuck, and only its report is left to look at. */
export function isOver(status: SessionStatus): boolean {
  if (status.state === 'grading') return false;
  if (status.state === 'cleaning_up') return status.interrupted === true;
  return isSettling(status.state);
}

interface View {
  title: string;
  body: ReactNode;
  /** The session is still being worked on, and the page moves on by itself. */
  busy?: boolean;
  retry?: boolean;
}

function viewOf({ state, errorMessage, interrupted }: SessionStatus): View {
  switch (state) {
    case 'preflight':
    case 'provisioning':
      return {
        busy: true,
        title: 'The lab is still being built',
        body: 'The workbench opens here when the lab is ready.',
      };
    case 'grading':
      if (errorMessage || interrupted) {
        return {
          retry: true,
          title: "Your work isn't graded yet",
          body: 'Grading stopped before it finished. The lab was kept, so you can try again. You can also submit it later, or remove its lab, from the Library.',
        };
      }
      return {
        busy: true,
        title: 'Grading your work',
        body: 'Urumi is checking the lab and your answers. Your score report opens when it is done.',
      };
    case 'cleaning_up':
      if (interrupted) {
        return {
          title: 'The lab may still be running',
          body: 'Urumi stopped while it was removing this lab, and this attempt has no score report. You can remove the lab from the Library.',
        };
      }
      return {
        busy: true,
        title: 'Removing the lab',
        body: 'This can take a few minutes for a large lab. If your work was graded, your score report opens when it is done.',
      };
    case 'orphaned':
      return {
        title: 'The lab could not be removed',
        body: (
          <>
            This attempt has ended without a score report, and parts of its lab may still be running. Remove the lab from
            the Library, or run <code className="font-mono">urumi cleanup</code> in a terminal.
          </>
        ),
      };
    case 'failed':
      return {
        title: "This lab didn't start",
        body: 'There is nothing to grade. You can start the scenario again from the Library.',
      };
    default:
      return {
        title: 'This session has ended',
        body: 'It was stopped without being graded, so it has no score report. You can start the scenario again from the Library.',
      };
  }
}

export interface SessionOutcomeProps {
  packTitle: string;
  status: SessionStatus;
  /** Whether a practice run may keep its lab after another try at grading. */
  allowKeepAlive: boolean;
  keepAlive: boolean;
  onKeepAliveChange: (keep: boolean) => void;
  onRetry: () => Promise<void>;
  onBackToLibrary: () => void;
}

/** What the workbench shows when there is no running lab to work in: what is going on, and what to do next. */
export function SessionOutcome({
  packTitle,
  status,
  allowKeepAlive,
  keepAlive,
  onKeepAliveChange,
  onRetry,
  onBackToLibrary,
}: SessionOutcomeProps) {
  const [retrying, setRetrying] = useState(false);
  const [retryError, setRetryError] = useState<string | null>(null);
  const view = viewOf(retrying ? { state: status.state } : status);
  const reason = retrying || view.busy ? null : (retryError ?? status.errorMessage);

  const retry = async () => {
    setRetrying(true);
    setRetryError(null);
    try {
      await onRetry();
    } catch (err) {
      setRetryError(err instanceof Error ? err.message : 'Unable to grade the session');
    } finally {
      setRetrying(false);
    }
  };

  return (
    <main className="flex-1 min-h-0 overflow-y-auto flex items-center justify-center p-6">
      <div className="w-full max-w-lg rounded-lg border border-[var(--line)] bg-[var(--surface)] p-6 shadow-sm space-y-5">
        <UrumiMark size={26} withWordmark className="text-[var(--ink)]" />
        <div role={view.busy ? 'status' : 'alert'} className="space-y-1.5">
          <p className="text-xs font-medium text-[var(--ink3)]">{packTitle}</p>
          <h1 className="flex items-center gap-2.5 font-display text-xl font-semibold text-[var(--ink)]">
            {view.busy ? (
              <Loader2 className="h-5 w-5 shrink-0 animate-spin text-[var(--fill)]" aria-hidden />
            ) : (
              <AlertTriangle className="h-5 w-5 shrink-0 text-[var(--flag)]" aria-hidden />
            )}
            {view.title}
          </h1>
          <p className="text-sm leading-relaxed text-[var(--ink2)]">{view.body}</p>
        </div>

        {reason && (
          <div className="rounded-md border border-[var(--line)] bg-[var(--well)] px-3 py-2">
            <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink3)]">What went wrong</div>
            <p className="max-h-40 overflow-y-auto whitespace-pre-wrap break-words font-mono-tabular text-xs text-[var(--ink)]">
              {reason}
            </p>
          </div>
        )}

        {view.retry && allowKeepAlive && (
          <label className="flex items-center gap-2.5 text-xs text-[var(--ink)] cursor-pointer">
            <input
              type="checkbox"
              checked={keepAlive}
              onChange={(e) => onKeepAliveChange(e.target.checked)}
              className="h-4 w-4 accent-[var(--fill)]"
            />
            Keep the lab running after it is graded
          </label>
        )}

        <div className="flex flex-wrap items-center gap-2.5">
          {view.retry && (
            <Button variant="primary" onClick={() => void retry()}>
              Try again
            </Button>
          )}
          <Button variant={view.retry || view.busy ? 'secondary' : 'primary'} onClick={onBackToLibrary}>
            Back to Library
          </Button>
        </div>
      </div>
    </main>
  );
}
