import { useState } from 'react';
import { Square } from 'lucide-react';
import type { SessionRecord } from '../api/types';
import { Button, type ButtonVariant } from './ui/Button';

export interface StopLabButtonProps {
  sessionId: string;
  onStopLab: (sessionId: string) => Promise<void>;
  variant?: ButtonVariant;
  label?: string;
  busyLabel?: string;
}

/** Stops a lab that outlived its session, and says so if that fails. */
export function StopLabButton({
  sessionId,
  onStopLab,
  variant = 'hero-outline',
  label = 'Stop lab',
  busyLabel = 'Stopping lab...',
}: StopLabButtonProps) {
  const [stopping, setStopping] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleStop = async () => {
    setStopping(true);
    setError(null);
    try {
      await onStopLab(sessionId);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to stop the lab');
    } finally {
      setStopping(false);
    }
  };

  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <Button variant={variant} size="sm" disabled={stopping} onClick={() => void handleStop()}>
        <Square className="w-3 h-3 fill-current" />
        {stopping ? busyLabel : label}
      </Button>
      {error && (
        <span role="alert" className="text-xs">
          {error}
        </span>
      )}
    </span>
  );
}

const SUBMITTABLE = ['active', 'paused', 'grading'];

export interface InterruptedSessionsNoticeProps {
  sessions: SessionRecord[];
  /** The title of the scenario a session runs. */
  titleOf: (session: SessionRecord) => string;
  onSubmit: (sessionId: string) => Promise<void>;
  onRemoveLab: (sessionId: string) => Promise<void>;
}

/** Lists sessions that were cut short, for example by a crash, and lets people submit or remove them. */
export function InterruptedSessionsNotice({
  sessions,
  titleOf,
  onSubmit,
  onRemoveLab,
}: InterruptedSessionsNoticeProps) {
  const interrupted = sessions.filter((s) => s.interrupted);
  if (interrupted.length === 0) return null;
  return (
    <section
      aria-label="Unfinished sessions"
      className="rounded-md bg-[var(--heroflagt)] border border-[var(--herowarn)]/60 px-3.5 py-2.5 text-xs text-[var(--heroflag)] space-y-2"
    >
      <p>
        {interrupted.length === 1 ? 'This session' : 'These sessions'} didn&apos;t finish: Urumi stopped,
        or grading or removing the lab failed. Labs may still be running. Submit to grade the lab as it is now, or remove the lab without a
        score.
      </p>
      <ul className="space-y-1.5">
        {interrupted.map((s) => (
          <InterruptedSessionRow
            key={s.id}
            session={s}
            title={titleOf(s)}
            onSubmit={onSubmit}
            onRemoveLab={onRemoveLab}
          />
        ))}
      </ul>
    </section>
  );
}

function InterruptedSessionRow({
  session,
  title,
  onSubmit,
  onRemoveLab,
}: {
  session: SessionRecord;
  title: string;
  onSubmit: (sessionId: string) => Promise<void>;
  onRemoveLab: (sessionId: string) => Promise<void>;
}) {
  const [busy, setBusy] = useState<'submit' | 'remove' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const run = async (kind: 'submit' | 'remove', action: (id: string) => Promise<void>) => {
    setBusy(kind);
    setError(null);
    try {
      await action(session.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Something went wrong');
    } finally {
      setBusy(null);
    }
  };

  return (
    <li className="space-y-1">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span>
          {title}{' '}
          <span className="font-mono-tabular opacity-75">
            · {session.mode} · {new Date(session.createdAt).toLocaleString()}
          </span>
        </span>
        <span className="inline-flex flex-wrap items-center gap-2">
          {SUBMITTABLE.includes(session.state) && !session.report && (
            <Button
              variant="hero-invert"
              size="sm"
              disabled={busy !== null}
              onClick={() => void run('submit', onSubmit)}
            >
              {busy === 'submit' ? 'Grading...' : 'Submit now'}
            </Button>
          )}
          <Button
            variant="hero-outline"
            size="sm"
            disabled={busy !== null}
            onClick={() => void run('remove', onRemoveLab)}
          >
            {busy === 'remove' ? 'Removing lab...' : 'Remove lab'}
          </Button>
        </span>
      </div>
      {error && <p role="alert">{error}</p>}
    </li>
  );
}

export interface KeptLabsNoticeProps {
  sessions: SessionRecord[];
  /** The title of the scenario a session runs. */
  titleOf: (session: SessionRecord) => string;
  onStopLab: (sessionId: string) => Promise<void>;
}

/** Lists every kept lab, so that starting another one alongside it is a deliberate choice. */
export function KeptLabsNotice({ sessions, titleOf, onStopLab }: KeptLabsNoticeProps) {
  const kept = sessions.filter((s) => s.state === 'kept');
  if (kept.length === 0) return null;
  return (
    <section
      aria-label="Labs still running"
      className="rounded-md bg-[var(--heroflagt)] border border-[var(--herowarn)]/60 px-3.5 py-2.5 text-xs text-[var(--heroflag)] space-y-2"
    >
      <p>
        {kept.length === 1 ? 'A lab you kept is' : `${kept.length} labs you kept are`} still
        running. You can start another, but they share this computer&apos;s memory and ports.
      </p>
      <ul className="space-y-1.5">
        {kept.map((s) => (
          <li key={s.id} className="flex flex-wrap items-center justify-between gap-2">
            <span>
              {titleOf(s)}{' '}
              <span className="font-mono-tabular opacity-75">
                · {s.profile} · {new Date(s.createdAt).toLocaleString()}
              </span>
            </span>
            <StopLabButton sessionId={s.id} onStopLab={onStopLab} />
          </li>
        ))}
      </ul>
    </section>
  );
}
