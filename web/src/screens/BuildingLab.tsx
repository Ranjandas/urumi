import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { ArrowRight, CheckCircle2, Loader2, Trash2, XCircle } from 'lucide-react';
import { apiClient } from '../api/client';
import { streamSSE } from '../api/sse';
import type { SessionRecord, SessionState } from '../api/types';
import { UrumiMark } from '../components/brand/UrumiMark';
import { BladeGauge } from '../components/brand/BladeGauge';
import { Badge } from '../components/ui/Badge';
import { Button } from '../components/ui/Button';
import { useLeaveWarning } from '../components/ui/leaveWarning';

type StepKey = 'preflight' | 'tools' | 'pre_start' | 'provision' | 'post_start' | 'render';
type StepStatus = 'pending' | 'active' | 'done' | 'failed';

interface BuildStep {
  key: StepKey;
  label: string;
  status: StepStatus;
  message?: string;
  // Shown only once the server reports it, because only some labs have it.
  optional?: boolean;
}

const INITIAL_STEPS: BuildStep[] = [
  { key: 'preflight', label: 'Verify machine pre-flight requirements', status: 'pending' },
  { key: 'tools', label: "Get the lab's tools", status: 'pending', optional: true },
  { key: 'pre_start', label: 'Run pre-start lifecycle hooks', status: 'pending' },
  { key: 'provision', label: 'Provision infrastructure & endpoints', status: 'pending' },
  { key: 'post_start', label: 'Seed environment & post-start hooks', status: 'pending' },
  { key: 'render', label: 'Resolve topology & questions', status: 'pending' },
];

export interface BuildingLabProps {
  session: SessionRecord;
  packTitle: string;
  onEnterSession: (sessionId: string) => void;
  onCancelled: () => void;
}

function formatElapsed(sec: number): string {
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

export function BuildingLab({
  session,
  packTitle,
  onEnterSession,
  onCancelled,
}: BuildingLabProps) {
  const [steps, setSteps] = useState<BuildStep[]>(INITIAL_STEPS);
  const [logs, setLogs] = useState<string[]>([
    `[${session.id}] Initializing ${session.driver} (${session.profile}) environment...`,
  ]);
  const [sessionState, setSessionState] = useState<SessionState>(session.state);
  const [errorMessage, setErrorMessage] = useState<string | null>(session.errorMessage ?? null);
  const [elapsedSec, setElapsedSec] = useState(0);
  const [cancelling, setCancelling] = useState(false);

  useLeaveWarning(sessionState === 'preflight' || sessionState === 'provisioning');

  const logRef = useRef<HTMLDivElement | null>(null);
  // Follow new lines until the reader scrolls up, and again once they return to the end.
  const followLogRef = useRef(true);

  useEffect(() => {
    if (sessionState === 'active' || sessionState === 'failed' || sessionState === 'completed') {
      return;
    }
    const timer = window.setInterval(() => {
      setElapsedSec((s) => s + 1);
    }, 1000);
    return () => window.clearInterval(timer);
  }, [sessionState]);

  useLayoutEffect(() => {
    const el = logRef.current;
    if (el && followLogRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [logs]);

  useEffect(() => {
    const ac = new AbortController();

    void streamSSE(
      `/api/sessions/${encodeURIComponent(session.id)}/events`,
      {
        step: (raw) => {
          try {
            const data = JSON.parse(raw) as {
              step: StepKey;
              status: StepStatus;
              message?: string;
            };
            setSteps((prev) =>
              prev.map((item) =>
                item.key === data.step
                  ? { ...item, status: data.status, message: data.message }
                  : item,
              ),
            );
          } catch {
            // Ignore malformed event payload.
          }
        },
        log: (raw) => {
          try {
            const data = JSON.parse(raw) as { line: string };
            if (data.line) {
              setLogs((prev) => [...prev, data.line]);
            }
          } catch {
            // Ignore malformed log event.
          }
        },
        state: (raw) => {
          try {
            const data = JSON.parse(raw) as {
              state: SessionState;
              errorMessage?: string;
            };
            setSessionState(data.state);
            if (data.errorMessage) {
              setErrorMessage(data.errorMessage);
            }
            if (data.state === 'active') {
              setSteps((prev) =>
                prev.map((s) => (s.optional && s.status === 'pending' ? s : { ...s, status: 'done' })),
              );
            }
            if (
              data.state === 'active' ||
              data.state === 'failed' ||
              data.state === 'completed' ||
              data.state === 'orphaned' ||
              data.state === 'abandoned'
            ) {
              ac.abort();
            }
          } catch {
            // Ignore malformed state event.
          }
        },
      },
      {
        signal: ac.signal,
        onOpen: () => {
          setLogs([]);
        },
      },
    );

    return () => {
      ac.abort();
    };
  }, [session.id]);

  const fillPercent = useMemo(() => {
    if (sessionState === 'active') return 100;
    const perStep = 100 / steps.length;
    let total = 0;
    for (const st of steps) {
      if (st.status === 'done') total += perStep;
      else if (st.status === 'active') total += perStep * 0.45;
    }
    return Math.round(total);
  }, [steps, sessionState]);

  const handleCancel = async () => {
    setCancelling(true);
    try {
      await apiClient.cancelSession(session.id);
      onCancelled();
    } catch (err) {
      setErrorMessage(err instanceof Error ? err.message : 'Failed to cancel lab build');
      setCancelling(false);
    }
  };

  const isReady = sessionState === 'active';
  const isFailed = sessionState === 'failed' || sessionState === 'orphaned';

  return (
    <main className="min-h-screen grid grid-cols-1 lg:h-screen lg:overflow-hidden lg:grid-cols-[480px_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]">
      {/* Left full-bleed theme colour panel */}
      <section
        data-surface="hero"
        className="flex min-h-0 flex-col bg-[var(--hero)] text-on-hero p-7 lg:p-9"
      >
        <div className="flex-1 min-h-0 space-y-6 lg:overflow-y-auto">
          <div className="flex items-center justify-between gap-2">
            <UrumiMark size={26} withWordmark className="text-on-hero" />
            <div className="flex items-center gap-1.5">
              <Badge tone="navy" className="capitalize">
                {session.mode}
              </Badge>
              <Badge tone="navy" className="font-mono-tabular">
                {session.profile}
              </Badge>
            </div>
          </div>

          <div>
            <p className="text-xs uppercase tracking-wider text-on-hero/70">{packTitle}</p>
            <h1 className="mt-1 font-display text-2xl lg:text-3xl font-semibold tracking-tight">
              {isReady
                ? 'Your lab is ready'
                : isFailed
                  ? 'Lab build failed'
                  : 'Building your lab...'}
            </h1>
            {errorMessage && (
              <p className="mt-2 rounded bg-[var(--herofailt)] border border-[var(--herofail)]/40 px-3 py-2 text-xs text-[var(--herofail2)]">
                {errorMessage}
              </p>
            )}
          </div>

          <div className="flex justify-center py-2">
            <BladeGauge
              className="w-44 h-auto"
              fillPercent={fillPercent}
              fillColor={isFailed ? 'var(--herofail)' : 'var(--topic1)'}
            />
          </div>

          {/* 5-Step Progress Checklist */}
          <ol className="space-y-2.5">
            {steps.filter((step) => !(step.optional && step.status === 'pending')).map((step) => (
              <li
                key={step.key}
                className="flex items-start gap-3 rounded-md border border-on-hero/15 bg-on-hero/5 px-3.5 py-2.5"
              >
                <span className="mt-0.5 shrink-0">
                  {step.status === 'done' && (
                    <CheckCircle2 className="w-4 h-4 text-[var(--heropass)]" />
                  )}
                  {step.status === 'active' && (
                    <Loader2 className="w-4 h-4 text-[var(--herowarn)] animate-spin" />
                  )}
                  {step.status === 'failed' && <XCircle className="w-4 h-4 text-[var(--herofail)]" />}
                  {step.status === 'pending' && (
                    <span className="block w-4 h-4 rounded-full border border-on-hero/40" />
                  )}
                </span>
                <div className="min-w-0 flex-1">
                  <div
                    className={`text-xs font-medium ${
                      step.status === 'pending' ? 'text-on-hero/65' : 'text-on-hero'
                    }`}
                  >
                    {step.label}
                  </div>
                  {step.message && (
                    <div className="mt-0.5 text-[11px] text-on-hero/70 truncate">
                      {step.message}
                    </div>
                  )}
                </div>
              </li>
            ))}
          </ol>
        </div>

        <div className="shrink-0 pt-6 flex flex-wrap items-center gap-3">
          <Button
            variant="hero-invert"
            size="lg"
            disabled={!isReady}
            onClick={() => onEnterSession(session.id)}
          >
            Enter {session.mode === 'strict' ? 'strict mode' : 'practice'}
            <ArrowRight className="w-4 h-4" />
          </Button>
          <Button
            variant="hero-outline"
            size="lg"
            disabled={cancelling}
            onClick={() => void handleCancel()}
          >
            <Trash2 className="w-4 h-4" />
            {cancelling ? 'Cleaning up...' : 'Cancel and clean up'}
          </Button>
        </div>
      </section>

      {/* Right Deep-Navy Build Log Pane */}
      <section className="flex h-[60vh] min-h-0 flex-col bg-[var(--term)] text-[var(--tink)] lg:h-auto">
        <header className="flex items-center justify-between px-5 py-3.5 bg-[var(--tbar)] border-b border-[var(--tline)]">
          <div className="flex items-center gap-2.5">
            <span
              className={`w-2 h-2 rounded-full ${
                isReady
                  ? 'bg-[var(--tpass)]'
                  : isFailed
                    ? 'bg-[var(--tfail)]'
                    : 'bg-[var(--tmark)] animate-pulse'
              }`}
            />
            <span className="font-mono-tabular text-xs font-semibold uppercase tracking-wider">
              Build log
            </span>
          </div>
          <span className="font-mono-tabular text-xs text-[var(--tdim)]">
            Elapsed {formatElapsed(elapsedSec)}
          </span>
        </header>

        <div
          ref={logRef}
          role="region"
          aria-label="Build log"
          tabIndex={0}
          onScroll={(e) => {
            const el = e.currentTarget;
            followLogRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
          }}
          className="flex-1 min-h-0 overflow-y-auto [scrollbar-color:var(--tscroll)_transparent] p-5 font-mono-tabular text-xs leading-relaxed space-y-1"
        >
          {logs.map((line, i) => (
            <div key={i} className="whitespace-pre-wrap break-all text-[var(--tink)]/90">
              <span aria-hidden="true" className="select-none text-[var(--tdim)] mr-3">
                {String(i + 1).padStart(3, '0')}
              </span>
              {line}
            </div>
          ))}
        </div>
      </section>
    </main>
  );
}
