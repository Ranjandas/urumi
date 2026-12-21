import { useEffect, useState } from 'react';
import { ArrowRight, Clock, Coffee, Hammer, Square } from 'lucide-react';
import type { SessionRecord } from '../api/types';
import { Button } from './ui/Button';
import { formatClock, practiceClock } from './workbench/WorkbenchHeader';

/** The sessions this run of Urumi is building or running, which a page can go back to. */
export function runningSessions(sessions: SessionRecord[]): SessionRecord[] {
  return sessions.filter((s) => s.running);
}

/** Ticks once a second, and says how many whole seconds have passed since `since` changed. */
function useSecondsSince(since: unknown): number {
  const [start, setStart] = useState(() => Date.now());
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    setStart(Date.now());
    setNow(Date.now());
  }, [since]);
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, []);
  return Math.max(0, Math.floor((now - start) / 1000));
}

export interface SessionClock {
  kind: 'building' | 'break' | 'left' | 'spent';
  /** What the clock says, such as "23:41 left" or "34:12 · 04:12 over". */
  text: string;
  /** Strict mode under 15 and 5 minutes. */
  tone: 'calm' | 'warn' | 'urgent';
}

/** What a running session's clock says, `ticked` seconds after the session was fetched. */
export function sessionClock(s: SessionRecord, ticked: number): SessionClock {
  if (s.state === 'preflight' || s.state === 'provisioning') {
    return { kind: 'building', text: 'Building the lab', tone: 'calm' };
  }
  if (s.state === 'paused') {
    return {
      kind: 'break',
      text: `On a break · ${formatClock(Math.max(0, s.breakRemainingSeconds - ticked))} left`,
      tone: 'calm',
    };
  }
  const remaining = s.remainingSeconds - ticked;
  if (s.mode === 'strict') {
    const left = Math.max(0, remaining);
    return {
      kind: 'left',
      text: `${formatClock(left)} left`,
      tone: left <= 300 ? 'urgent' : left <= 900 ? 'warn' : 'calm',
    };
  }
  const { elapsed, over } = practiceClock(s.durationSeconds, remaining);
  return {
    kind: 'spent',
    text: over > 0 ? `${formatClock(elapsed)} · ${formatClock(over)} over` : `${formatClock(elapsed)} / ${formatClock(s.durationSeconds)}`,
    tone: 'calm',
  };
}

const TONE_CLASSES: Record<SessionClock['tone'], string> = {
  calm: 'bg-on-hero/10 text-on-hero border-on-hero/25',
  warn: 'bg-[var(--flagf)] text-[var(--shade)] border-[var(--flagline)]/30',
  urgent: 'bg-[var(--urgent)] text-white border-[var(--herofail)]/50',
};

export interface RunningSessionsNoticeProps {
  sessions: SessionRecord[];
  /** The title of the scenario a session runs. */
  titleOf: (session: SessionRecord) => string;
  onContinue: (session: SessionRecord) => void;
  /** Ask first, then submit and grade the lab as it is now. */
  onSubmit: (session: SessionRecord) => Promise<void>;
  /** Ask first, then remove the lab without a score. */
  onStop: (session: SessionRecord) => Promise<void>;
}

/**
 * Lists the sessions still running in this run of Urumi, at the top of the Library, with their clock. A tab closed by
 * mistake doesn't stop the lab or the clock, so this is the way back.
 */
export function RunningSessionsNotice({
  sessions,
  titleOf,
  onContinue,
  onSubmit,
  onStop,
}: RunningSessionsNoticeProps) {
  const running = runningSessions(sessions);
  const ticked = useSecondsSince(sessions);
  if (running.length === 0) return null;
  return (
    <section
      aria-label="Running now"
      className="rounded-lg border border-on-hero/25 bg-on-hero/[0.06] px-4 py-3 space-y-2.5"
    >
      <div className="flex items-center gap-2 text-[11px] font-semibold uppercase tracking-wider text-on-hero/75">
        <span className="relative flex h-2 w-2" aria-hidden>
          <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-[var(--heropass)] opacity-60" />
          <span className="relative inline-flex h-2 w-2 rounded-full bg-[var(--heropass)]" />
        </span>
        Running now
      </div>
      <ul className="space-y-2">
        {running.map((s) => (
          <RunningSessionRow
            key={s.id}
            session={s}
            title={titleOf(s)}
            clock={sessionClock(s, ticked)}
            onContinue={onContinue}
            onSubmit={onSubmit}
            onStop={onStop}
          />
        ))}
      </ul>
    </section>
  );
}

function RunningSessionRow({
  session,
  title,
  clock,
  onContinue,
  onSubmit,
  onStop,
}: {
  session: SessionRecord;
  title: string;
  clock: SessionClock;
  onContinue: (session: SessionRecord) => void;
  onSubmit: (session: SessionRecord) => Promise<void>;
  onStop: (session: SessionRecord) => Promise<void>;
}) {
  const [busy, setBusy] = useState<'submit' | 'stop' | null>(null);
  const [error, setError] = useState<string | null>(null);
  const building = clock.kind === 'building';

  const run = async (kind: 'submit' | 'stop', action: (s: SessionRecord) => Promise<void>) => {
    setBusy(kind);
    setError(null);
    try {
      await action(session);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Something went wrong');
    } finally {
      setBusy(null);
    }
  };

  const ClockIcon = clock.kind === 'building' ? Hammer : clock.kind === 'break' ? Coffee : Clock;

  return (
    <li className="space-y-1">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
          <span className="font-display text-sm font-semibold text-on-hero truncate">{title}</span>
          <span className="text-[11px] font-semibold uppercase tracking-wider text-on-hero/70">
            {session.mode === 'strict' ? 'Strict mode' : 'Practice mode'}
          </span>
          <span
            aria-label={clock.kind === 'left' ? 'Time left' : clock.kind === 'spent' ? 'Time spent' : undefined}
            className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-mono-tabular font-semibold ${TONE_CLASSES[clock.tone]}`}
          >
            <ClockIcon className="h-3 w-3" aria-hidden />
            {clock.text}
          </span>
        </div>
        <span className="inline-flex flex-wrap items-center gap-2">
          <Button variant="hero-invert" size="sm" disabled={busy !== null} onClick={() => onContinue(session)}>
            Continue
            <ArrowRight className="h-3.5 w-3.5" aria-hidden />
          </Button>
          {!building && (
            <Button
              variant="hero-outline"
              size="sm"
              disabled={busy !== null}
              onClick={() => void run('submit', onSubmit)}
            >
              {busy === 'submit' ? 'Grading...' : 'Submit'}
            </Button>
          )}
          <Button variant="hero-outline" size="sm" disabled={busy !== null} onClick={() => void run('stop', onStop)}>
            <Square className="h-3 w-3 fill-current" aria-hidden />
            {busy === 'stop' ? 'Stopping lab...' : 'Stop lab'}
          </Button>
        </span>
      </div>
      {error && (
        <p role="alert" className="text-xs text-[var(--heroflag)]">
          {error}
        </p>
      )}
    </li>
  );
}

export type SecondSessionAnswer = 'continue' | 'stop' | 'start';

/**
 * What to offer when someone starts a scenario while others run. Continue only when one runs, since it goes back to
 * that one. Start anyway only when the new run and every running one are practice runs: two timed exams at once, or an
 * exam's clock running out unseen, is almost always a mistake.
 */
export function secondSessionChoices(
  mode: SessionRecord['mode'],
  running: SessionRecord[],
): { value: SecondSessionAnswer; label: string; variant: 'primary' | 'secondary' | 'danger' }[] {
  const choices: { value: SecondSessionAnswer; label: string; variant: 'primary' | 'secondary' | 'danger' }[] = [];
  const allPractice = mode === 'practice' && running.every((s) => s.mode === 'practice');
  if (allPractice) choices.push({ value: 'start', label: 'Start anyway', variant: 'secondary' });
  choices.push({
    value: 'stop',
    label: running.length === 1 ? 'Stop it and start this' : 'Stop them and start this',
    variant: 'danger',
  });
  if (running.length === 1) choices.push({ value: 'continue', label: 'Continue it', variant: 'primary' });
  return choices;
}
