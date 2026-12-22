import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AlertTriangle, Columns2, FileCode2, SquareTerminal, X } from 'lucide-react';
import { APIError, apiClient } from '../api/client';
import { streamSSE } from '../api/sse';
import type {
  AnswerRecord,
  ProcessExitEvent,
  QuestionCheckResult,
  SessionDetailResponse,
  SessionState,
  TimerSnapshot,
} from '../api/types';
import { TerminalPane } from '../components/terminal/TerminalPane';
import { EditorWorkspace, type EditorHandle } from '../components/editor/EditorWorkspace';
import { Button } from '../components/ui/Button';
import { useLeaveWarning } from '../components/ui/leaveWarning';
import { AnswerSaver, type SaveState } from '../components/workbench/answerSaver';
import { BreakOverlay } from '../components/workbench/BreakOverlay';
import { EnvironmentDrawer } from '../components/workbench/EnvironmentDrawer';
import { PicturesContext } from '../components/workbench/PackPicture';
import { QuestionPane } from '../components/workbench/QuestionPane';
import { QuestionRail } from '../components/workbench/QuestionRail';
import { isOver, isSettling, SessionOutcome, type SessionStatus } from '../components/workbench/SessionOutcome';
import { SubmitReviewModal } from '../components/workbench/SubmitReviewModal';
import { normalizeTargets } from '../components/workbench/targetSelection';
import { UnsavedAnswers } from '../components/workbench/UnsavedAnswers';
import { WorkbenchHeader } from '../components/workbench/WorkbenchHeader';
import { isPaneKey, nextPaneIndex } from '../components/workbench/paneCycle';
import { useZenMode } from '../components/workbench/zenMode';

type WorkspaceLayout = 'editor' | 'split' | 'terminal';

/** In strict mode, edits are saved without a wait when this little time is left. */
const SAVE_AT_ONCE_SECONDS = 5;

export interface WorkbenchProps {
  sessionId: string;
  initialQuestionId?: string;
  /** Opens the score report. */
  onCompleted: () => void;
  onBackToLibrary: () => void;
}

export function Workbench({
  sessionId,
  initialQuestionId,
  onCompleted,
  onBackToLibrary,
}: WorkbenchProps) {
  const [detail, setDetail] = useState<SessionDetailResponse | null>(null);
  const [answersMap, setAnswersMap] = useState<Record<string, AnswerRecord>>({});
  const [visited, setVisited] = useState<ReadonlySet<string>>(new Set());
  const [timerSnap, setTimerSnap] = useState<TimerSnapshot | null>(null);
  // From the server's events once they arrive, because the loaded session can be older.
  const [status, setStatus] = useState<SessionStatus | null>(null);
  const [keepAlive, setKeepAlive] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saveStates, setSaveStates] = useState<Record<string, SaveState>>({});

  const [submitOpen, setSubmitOpen] = useState(false);
  const editorRef = useRef<EditorHandle>(null);
  const [unsavedFiles, setUnsavedFiles] = useState<string[]>([]);
  const [envOpen, setEnvOpen] = useState(false);
  const [checkResults, setCheckResults] = useState<Record<string, QuestionCheckResult>>({});
  const [checkingMap, setCheckingMap] = useState<Record<string, boolean>>({});
  const [checkErrors, setCheckErrors] = useState<Record<string, string | null>>({});
  const [exitedProcesses, setExitedProcesses] = useState<ProcessExitEvent[]>([]);
  const [dismissedProcAlerts, setDismissedProcAlerts] = useState<Record<string, boolean>>({});

  // Split pane geometry
  const [leftPct, setLeftPct] = useState(44);
  const [topPct, setTopPct] = useState(48);
  const [layout, setLayout] = useState<WorkspaceLayout>('split');
  const [openFileReq, setOpenFileReq] = useState<{
    targetId: string;
    path: string;
    seq: number;
  } | null>(null);
  const [openWebReq, setOpenWebReq] = useState<{
    targetId: string;
    urlKey?: string;
    label?: string;
    seq: number;
  } | null>(null);

  const [focusTermReq, setFocusTermReq] = useState<{ targetId: string; seq: number } | null>(
    null,
  );
  const [newTermReq, setNewTermReq] = useState<{ targetId: string; seq: number } | null>(
    null,
  );

  const zenMode = useZenMode(`urumi-zen:${sessionId}`);

  const containerRef = useRef<HTMLElement | null>(null);
  const questionRegionRef = useRef<HTMLDivElement | null>(null);
  const filesRegionRef = useRef<HTMLDivElement | null>(null);
  const terminalRegionRef = useRef<HTMLDivElement | null>(null);
  const [terminalFocusSeq, setTerminalFocusSeq] = useState(0);
  const rightPaneRef = useRef<HTMLDivElement | null>(null);
  const draggingVerticalRef = useRef(false);
  const draggingHorizontalRef = useRef(false);

  // The latest answers, also for a second edit before React has drawn the first.
  const answersRef = useRef<Record<string, AnswerRecord>>({});
  const showAnswers = useCallback((answers: Record<string, AnswerRecord>) => {
    answersRef.current = answers;
    setAnswersMap(answers);
  }, []);

  // In strict mode, answers can't be saved once the clock reaches zero.
  const lastSecondsRef = useRef(false);

  const onCompletedRef = useRef(onCompleted);
  useEffect(() => {
    onCompletedRef.current = onCompleted;
  }, [onCompleted]);

  const saver = useMemo(
    () =>
      new AnswerSaver({
        save: (record) =>
          apiClient.upsertAnswer(sessionId, record.questionId, {
            selected: record.selected,
            textAnswer: record.textAnswer,
            flagged: record.flagged,
            notes: record.notes,
            steps: record.steps,
          }),
        onSaved: ({ questionId, updatedAt, timeSpentSeconds }) => {
          const shown = answersRef.current[questionId];
          if (!shown) return;
          showAnswers({
            ...answersRef.current,
            [questionId]: { ...shown, updatedAt, timeSpentSeconds },
          });
        },
        onStates: setSaveStates,
      }),
    [sessionId, showAnswers],
  );
  useEffect(() => {
    saver.start();
    return () => saver.stop();
  }, [saver]);

  const loadDetail = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const data = await apiClient.getSession(sessionId);
      setDetail(data);
      const map: Record<string, AnswerRecord> = {};
      for (const ans of data.answers ?? []) {
        map[ans.questionId] = ans;
      }
      showAnswers(map);
      // Time is only recorded for opened questions, so this survives a refresh.
      setVisited(
        new Set(Object.values(map).filter((a) => a.timeSpentSeconds > 0).map((a) => a.questionId)),
      );
      const { state, errorMessage, interrupted } = data.session;
      setStatus((prev) => (prev ? { ...prev, interrupted } : { state, errorMessage, interrupted }));
      setTimerSnap((prev) => prev ?? {
        sessionId: data.session.id,
        state: data.session.state,
        remainingSeconds: data.session.remainingSeconds,
        breaksUsed: data.session.breaksUsed,
        maxBreaks: data.session.maxBreaks,
        breakRemainingSeconds: data.session.breakRemainingSeconds,
      });
      const initialExited: ProcessExitEvent[] = (data.processes ?? [])
        .filter((p) => p.state === 'exited')
        .map((p) => ({
          name: p.name,
          exitCode: p.exitCode ?? null,
          error: p.errorMessage,
        }));
      if (initialExited.length > 0) {
        setExitedProcesses((prev) => {
          const byName = new Map(prev.map((item) => [item.name, item]));
          for (const item of initialExited) {
            if (!byName.has(item.name)) {
              byName.set(item.name, item);
            }
          }
          return Array.from(byName.values());
        });
      }
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : 'Unable to load active session');
    } finally {
      setLoading(false);
    }
  }, [sessionId, showAnswers]);

  useEffect(() => {
    void loadDetail();
  }, [loadDetail]);

  useEffect(() => {
    const ac = new AbortController();

    void streamSSE(
      `/api/sessions/${encodeURIComponent(sessionId)}/events`,
      {
        timer: (raw) => {
          try {
            const snap = JSON.parse(raw) as TimerSnapshot;
            setTimerSnap(snap);
            lastSecondsRef.current = !snap.runsOver && snap.remainingSeconds <= SAVE_AT_ONCE_SECONDS;
            if (lastSecondsRef.current && snap.state === 'active') void saver.flush().catch(() => undefined);
            // A last tick must not bring back a session that was submitted.
            setStatus((prev) => {
              if (prev && (prev.state === snap.state || isSettling(prev.state))) return prev;
              return { state: snap.state };
            });
          } catch {
            // Ignore malformed timer snapshot.
          }
        },
        state: (raw) => {
          try {
            const data = JSON.parse(raw) as { state: SessionState; errorMessage?: string };
            setStatus((prev) => ({
              state: data.state,
              errorMessage: data.errorMessage,
              // Reconnecting repeats the state. A new one means that something runs the session again.
              interrupted: prev?.state === data.state ? prev.interrupted : undefined,
            }));
          } catch {
            // Ignore malformed state update.
          }
        },
        process_exit: (raw) => {
          try {
            const data = JSON.parse(raw) as ProcessExitEvent;
            if (!data.name) return;
            setExitedProcesses((prev) => {
              const rest = prev.filter((item) => item.name !== data.name);
              return [...rest, data];
            });
            setDismissedProcAlerts((prev) => {
              const next = { ...prev };
              delete next[data.name];
              return next;
            });
          } catch {
            // Ignore malformed process_exit event.
          }
        },
      },
      { signal: ac.signal },
    );

    return () => {
      ac.abort();
    };
  }, [sessionId, saver]);

  const over = status !== null && isOver(status);
  const loadedState = detail?.session.state;
  const becameActive = status?.state === 'active' && (loadedState === 'preflight' || loadedState === 'provisioning');
  // The lab's targets and questions are only known once it is built.
  useEffect(() => {
    if (becameActive) void loadDetail();
  }, [becameActive, loadDetail]);

  // A session that is over shows its report, however it ended. Without one, the page says what happened.
  const [noReport, setNoReport] = useState(false);
  const [reportError, setReportError] = useState<string | null>(null);
  const lookForReport = useCallback(async () => {
    setReportError(null);
    try {
      return (await apiClient.getSession(sessionId)).session.report !== undefined;
    } catch (err) {
      setReportError(err instanceof Error ? err.message : 'Unable to load the session');
      return null;
    }
  }, [sessionId]);
  const [lookSeq, setLookSeq] = useState(0);
  useEffect(() => {
    if (!over) return;
    let cancelled = false;
    void lookForReport().then((found) => {
      if (cancelled || found === null) return;
      if (found) onCompletedRef.current();
      else setNoReport(true);
    });
    return () => {
      cancelled = true;
    };
  }, [over, lookForReport, lookSeq]);

  useEffect(() => {
    const handleMove = (e: PointerEvent) => {
      if (draggingVerticalRef.current && containerRef.current) {
        const rect = containerRef.current.getBoundingClientRect();
        const railWidth = 64;
        const available = rect.width - railWidth;
        if (available > 0) {
          const x = e.clientX - rect.left - railWidth;
          setLeftPct(Math.max(28, Math.min(64, (x / available) * 100)));
        }
      }
      if (draggingHorizontalRef.current && rightPaneRef.current) {
        const rect = rightPaneRef.current.getBoundingClientRect();
        const headerHeight = 40;
        const available = rect.height - headerHeight;
        if (available > 0) {
          const y = e.clientY - rect.top - headerHeight;
          setTopPct(Math.max(20, Math.min(78, (y / available) * 100)));
        }
      }
    };
    const handleUp = () => {
      draggingVerticalRef.current = false;
      draggingHorizontalRef.current = false;
    };
    window.addEventListener('pointermove', handleMove);
    window.addEventListener('pointerup', handleUp);
    return () => {
      window.removeEventListener('pointermove', handleMove);
      window.removeEventListener('pointerup', handleUp);
    };
  }, []);

  const questions = detail?.rendered?.questions ?? [];
  const activeQuestion = questions[activeIndex] ?? null;

  const appliedInitialQRef = useRef<string | null>(null);
  useEffect(() => {
    if (!initialQuestionId || questions.length === 0) return;
    if (appliedInitialQRef.current === `${sessionId}:${initialQuestionId}`) return;
    const idx = questions.findIndex((q) => q.id === initialQuestionId);
    if (idx >= 0) {
      appliedInitialQRef.current = `${sessionId}:${initialQuestionId}`;
      setActiveIndex(idx);
    }
  }, [initialQuestionId, questions, sessionId]);

  const activeQuestionId = activeQuestion?.id ?? null;

  // The server counts time against the question focused last, in whichever tab that was.
  const focusChainRef = useRef<Promise<unknown>>(Promise.resolve());
  useEffect(() => {
    if (!activeQuestionId) return;
    setVisited((prev) => (prev.has(activeQuestionId) ? prev : new Set(prev).add(activeQuestionId)));
    const reportFocus = () => {
      // One at a time, so quick question changes can't reach the server out of order.
      focusChainRef.current = focusChainRef.current.then(() =>
        apiClient.focusQuestion(sessionId, activeQuestionId).catch(() => undefined),
      );
    };
    const handleVisibility = () => {
      if (document.visibilityState === 'visible') reportFocus();
    };
    reportFocus();
    window.addEventListener('focus', reportFocus);
    document.addEventListener('visibilitychange', handleVisibility);
    return () => {
      window.removeEventListener('focus', reportFocus);
      document.removeEventListener('visibilitychange', handleVisibility);
    };
  }, [activeQuestionId, sessionId]);

  const handleUpdateAnswer = (
    patch: Partial<Pick<AnswerRecord, 'selected' | 'textAnswer' | 'flagged' | 'notes' | 'steps'>>,
    immediate = false,
  ) => {
    if (!activeQuestion) return;
    const qid = activeQuestion.id;
    const current: AnswerRecord = answersRef.current[qid] ?? {
      sessionId,
      questionId: qid,
      selected: [],
      textAnswer: '',
      flagged: false,
      notes: '',
      steps: [],
      timeSpentSeconds: 0,
      updatedAt: new Date().toISOString(),
    };
    const next: AnswerRecord = { ...current, ...patch };
    showAnswers({ ...answersRef.current, [qid]: next });
    saver.edit(next, immediate || lastSecondsRef.current);
  };

  const handlePause = async () => {
    // Answers cannot be changed during a break, so without a save there is no break. The page says why.
    try {
      await saver.flush();
    } catch {
      return;
    }
    await apiClient.pauseSession(sessionId);
  };

  const handleResume = async () => {
    await apiClient.resumeSession(sessionId);
  };

  const handleConfirmSubmit = async (keep: boolean) => {
    setKeepAlive(keep);
    try {
      await saver.flush();
    } catch (err) {
      // 409: the session is already being graded, so submitting only waits for its result.
      if (!(err instanceof APIError && err.status === 409)) {
        throw new Error("Not submitted, because your latest answers aren't saved. Try again.");
      }
    }
    await submit(keep);
  };

  const submit = async (keep: boolean) => {
    const rec = await apiClient.submitSession(sessionId, keep);
    // The events normally say this too, but they may be cut off.
    setStatus({ state: rec.state, errorMessage: rec.errorMessage });
  };

  const handleRunCheck = async (questionId: string) => {
    await saver.flush().catch(() => undefined);
    setCheckingMap((prev) => ({ ...prev, [questionId]: true }));
    setCheckErrors((prev) => ({ ...prev, [questionId]: null }));
    try {
      const res = await apiClient.checkQuestion(sessionId, questionId);
      setCheckResults((prev) => ({ ...prev, [questionId]: res }));
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Unable to run verification check';
      setCheckErrors((prev) => ({ ...prev, [questionId]: msg }));
    } finally {
      setCheckingMap((prev) => ({ ...prev, [questionId]: false }));
    }
  };

  const focusTerminalTarget = (targetId: string) => {
    if (layout === 'editor') {
      setLayout('split');
    }
    setFocusTermReq((prev) => ({ targetId, seq: (prev?.seq ?? 0) + 1 }));
  };

  const openNewTerminalTarget = (targetId: string) => {
    if (layout === 'editor') {
      setLayout('split');
    }
    setNewTermReq((prev) => ({ targetId, seq: (prev?.seq ?? 0) + 1 }));
  };

  const openWebTabTarget = (targetId: string, urlKey?: string, label?: string) => {
    if (layout === 'terminal') {
      setLayout('split');
    }
    setOpenWebReq((prev) => ({
      targetId,
      urlKey,
      label,
      seq: (prev?.seq ?? 0) + 1,
    }));
  };

  const targetList = useMemo(
    () => normalizeTargets(detail?.topology?.targets),
    [detail],
  );
  const targetsMap = useMemo(
    () => Object.fromEntries(targetList.map((t) => [t.id, t])),
    [targetList],
  );
  const outputs = useMemo(() => detail?.topology?.outputs ?? {}, [detail]);

  // F6 and Shift+F6 move between the question, the files and the terminal. Tab
  // belongs to the shell and the editor, so this is the way out of them.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (!isPaneKey(e)) return;
      const active = document.activeElement;
      if (active?.closest('[role="dialog"], [role="alertdialog"]')) return;
      const panes = [
        questionRegionRef.current,
        layout !== 'terminal' ? filesRegionRef.current : null,
        layout !== 'editor' ? terminalRegionRef.current : null,
      ].filter((el): el is HTMLDivElement => el !== null);
      const next = panes[nextPaneIndex(panes.length, panes.findIndex((el) => el.contains(active)), e.shiftKey)];
      if (!next) return;
      e.preventDefault();
      e.stopPropagation();
      next.focus();
      if (next === terminalRegionRef.current) {
        setTerminalFocusSeq((n) => n + 1);
      }
    };
    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
  }, [layout]);

  // Ctrl+W in the terminal closes the tab in most browsers, so ask first while the scenario runs.
  const liveState = status?.state;
  useLeaveWarning(liveState === 'active' || liveState === 'paused');

  useEffect(() => {
    if (liveState) saver.setRunning(liveState === 'active');
  }, [saver, liveState]);

  if (loading || (over && !noReport && !reportError)) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] text-[var(--ink2)] text-sm">
        {over ? 'Opening your score report...' : 'Loading active workbench...'}
      </div>
    );
  }

  if (loadError || !detail) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] p-6">
        <div className="max-w-md rounded-lg border border-[var(--line)] bg-[var(--surface)] p-6 space-y-4 text-center">
          <h1 className="font-display text-lg font-semibold">Unable to load session</h1>
          <p className="text-sm text-[var(--ink2)]">{loadError ?? 'Session missing'}</p>
          <Button variant="primary" onClick={onBackToLibrary}>
            Return to Library
          </Button>
        </div>
      </div>
    );
  }

  const state = status?.state ?? detail.session.state;
  const remainingSeconds = timerSnap?.remainingSeconds ?? detail.session.remainingSeconds;
  const breakRemainingSeconds =
    timerSnap?.breakRemainingSeconds ?? detail.session.breakRemainingSeconds;
  const breaksUsed = timerSnap?.breaksUsed ?? detail.session.breaksUsed;
  const maxBreaks = timerSnap?.maxBreaks ?? detail.session.maxBreaks;

  const packTitle = detail.pack?.title ?? detail.session.packId;
  const domains = detail.pack?.domains ?? [];
  const allowHints = detail.pack?.settings.modes?.practice?.allowHints ?? true;
  const allowLiveCheck = detail.pack?.settings.modes?.practice?.allowLiveCheck ?? true;
  const allowKeepAlive =
    detail.pack?.settings.modes?.practice?.allowKeepAliveOnFinish ?? true;

  const showTopPane = layout !== 'terminal';
  const showBottomPane = layout !== 'editor';

  if (over && !noReport) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] p-6">
        <div className="max-w-md rounded-lg border border-[var(--line)] bg-[var(--surface)] p-6 space-y-4 text-center">
          <h1 className="font-display text-lg font-semibold">Unable to open the score report</h1>
          <p role="alert" className="text-sm text-[var(--ink2)]">{reportError}</p>
          <div className="flex justify-center gap-2.5">
            <Button variant="primary" onClick={() => setLookSeq((n) => n + 1)}>
              Try again
            </Button>
            <Button variant="secondary" onClick={onBackToLibrary}>
              Back to Library
            </Button>
          </div>
        </div>
      </div>
    );
  }

  if (state !== 'active' && state !== 'paused') {
    return (
      <div className="h-screen flex flex-col overflow-hidden bg-[var(--ground)] text-[var(--ink)]">
        <UnsavedAnswers questions={questions} states={saveStates} />
        <SessionOutcome
          packTitle={packTitle}
          status={status ?? detail.session}
          allowKeepAlive={detail.session.mode === 'practice' && allowKeepAlive}
          keepAlive={keepAlive}
          onKeepAliveChange={setKeepAlive}
          onRetry={() => submit(keepAlive)}
          onBackToLibrary={onBackToLibrary}
        />
      </div>
    );
  }

  const pictures = { sessionId: detail.session.id };

  return (
    <PicturesContext.Provider value={pictures}>
    <div className="h-screen flex flex-col overflow-hidden bg-[var(--ground)] text-[var(--ink)]">
      <WorkbenchHeader
        title={packTitle}
        mode={detail.session.mode}
        profile={detail.session.profile}
        state={state}
        durationSeconds={detail.session.durationSeconds}
        remainingSeconds={remainingSeconds}
        breaksUsed={breaksUsed}
        maxBreaks={maxBreaks}
        onOpenEnvironment={() => setEnvOpen(true)}
        onTakeBreak={() => void handlePause()}
        onOpenSubmit={() => setSubmitOpen(true)}
        zen={zenMode.zen}
        onToggleZen={zenMode.toggle}
      />

      <UnsavedAnswers
        questions={questions}
        states={saveStates}
        onRetry={state === 'active' ? () => void saver.flush().catch(() => undefined) : undefined}
      />

      {exitedProcesses
        .filter((p) => !dismissedProcAlerts[p.name])
        .map((proc) => (
          <div
            key={proc.name}
            role="alert"
            className="flex items-start justify-between gap-3 border-b border-[var(--flagf)]/45 bg-[var(--flagt)] px-4 py-2 text-xs text-[var(--ink)]"
          >
            <div className="flex items-start gap-2 min-w-0">
              <AlertTriangle className="h-4 w-4 shrink-0 text-[var(--flag)] mt-0.5" />
              <div className="min-w-0">
                <span className="font-semibold">
                  Lab process <code className="font-mono">{proc.name}</code> exited unexpectedly
                  {proc.exitCode !== undefined && proc.exitCode !== null ? ` (exit ${proc.exitCode})` : ''}
                </span>
                {proc.error ? <span className="text-[var(--ink2)]"> — {proc.error}</span> : null}
                <span className="text-[var(--ink2)]">
                  . Urumi does not restart failed processes automatically so in-memory lab state is not silently lost.
                </span>
              </div>
            </div>
            <button
              type="button"
              aria-label={`Dismiss ${proc.name} warning`}
              onClick={() =>
                setDismissedProcAlerts((prev) => ({ ...prev, [proc.name]: true }))
              }
              className="shrink-0 rounded p-0.5 text-[var(--ink2)] hover:text-[var(--ink)]"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        ))}

      <main ref={containerRef} className="flex-1 min-h-0 flex">
        {!zenMode.zen && (
          <QuestionRail
            questions={questions}
            answers={answersMap}
            checkResults={checkResults}
            visited={visited}
            activeIndex={activeIndex}
            onSelect={setActiveIndex}
          />
        )}

        {/* Resizable Question Pane */}
        <div
          ref={questionRegionRef}
          role="region"
          aria-label="Question"
          aria-keyshortcuts="F6 Shift+F6"
          tabIndex={-1}
          className="min-w-[280px] h-full overflow-hidden border-r border-[var(--line)] focus-visible:-outline-offset-2"
          style={{ width: `${leftPct}%` }}
        >
          {activeQuestion ? (
            <QuestionPane
              question={activeQuestion}
              index={activeIndex}
              totalQuestions={questions.length}
              domains={domains}
              mode={detail.session.mode}
              allowHints={allowHints}
              allowLiveCheck={allowLiveCheck}
              answer={answersMap[activeQuestion.id]}
              outputs={outputs}
              targets={targetsMap}
              targetList={targetList}
              saveStatus={saveStates[activeQuestion.id]?.status ?? 'saved'}
              checkResult={checkResults[activeQuestion.id] ?? null}
              checking={checkingMap[activeQuestion.id] ?? false}
              checkError={checkErrors[activeQuestion.id] ?? null}
              onUpdateAnswer={handleUpdateAnswer}
              onRunCheck={() => void handleRunCheck(activeQuestion.id)}
              unsavedFiles={unsavedFiles}
              onSaveFiles={async () => (await editorRef.current?.saveAll()) ?? false}
              onPrevious={() => setActiveIndex((i) => Math.max(0, i - 1))}
              onNext={() => setActiveIndex((i) => Math.min(questions.length - 1, i + 1))}
              onOpenFile={(tid, filePath) => {
                setOpenFileReq((prev) => ({
                  targetId: tid,
                  path: filePath,
                  seq: (prev?.seq ?? 0) + 1,
                }));
                if (layout === 'terminal') setLayout('split');
              }}
              onFocusTerminal={focusTerminalTarget}
            />
          ) : (
            <div className="p-6 text-sm text-[var(--ink2)]">No questions rendered.</div>
          )}
        </div>

        {/* Draggable Vertical Splitter */}
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize question and workspace panels"
          onPointerDown={() => {
            draggingVerticalRef.current = true;
          }}
          className="w-1.5 shrink-0 cursor-col-resize bg-[var(--well)] hover:bg-[var(--fill)]/35 transition-colors"
        />

        {/* Right Split Workspace: Top (Files/Web/Brief) + Bottom (Terminals) */}
        <section
          ref={rightPaneRef}
          className="flex-1 min-w-[280px] flex flex-col overflow-hidden bg-[var(--surface)]"
        >
          {(() => {
            const layoutControls = (
              <div
                role="group"
                aria-label="Workspace layout"
                className="inline-flex items-center rounded border border-[var(--line)] bg-[var(--surface)] p-0.5 text-[11px]"
              >
                {(
                  [
                    { id: 'editor', label: 'Editor only', icon: FileCode2 },
                    { id: 'split', label: 'Split', icon: Columns2 },
                    { id: 'terminal', label: 'Terminal only', icon: SquareTerminal },
                  ] as const
                ).map(({ id, label, icon: Icon }) => {
                  const active = layout === id;
                  return (
                    <button
                      key={id}
                      type="button"
                      onClick={() => setLayout(id)}
                      className={`inline-flex items-center gap-1 rounded-xs px-2 py-0.5 font-medium transition-colors cursor-pointer ${
                        active
                          ? 'bg-[var(--fill)] text-[var(--onfill)]'
                          : 'text-[var(--ink2)] hover:text-[var(--ink)]'
                      }`}
                    >
                      <Icon className="w-3 h-3" />
                      <span className="hidden xl:inline">{label}</span>
                    </button>
                  );
                })}
              </div>
            );

            return (
              <>
                {!showTopPane && (
                  <div className="h-9 shrink-0 flex items-center justify-end px-3 border-b border-[var(--line)] bg-[var(--ground)]">
                    {layoutControls}
                  </div>
                )}

                <div
                  ref={filesRegionRef}
                  role="region"
                  aria-label="Files"
                  aria-keyshortcuts="F6 Shift+F6"
                  tabIndex={-1}
                  className={showTopPane ? 'overflow-hidden focus-visible:-outline-offset-2' : 'hidden'}
                  style={{ height: showBottomPane ? `${topPct}%` : '100%' }}
                >
                  <EditorWorkspace
                    sessionId={sessionId}
                    targets={targetList}
                    topologyMarkdown={detail.rendered?.topologyMarkdown}
                    topologyDir={detail.rendered?.topologyDir}
                    openFileRequest={openFileReq}
                    openWebRequest={openWebReq}
                    layoutControls={layoutControls}
                    handle={editorRef}
                    onUnsavedChange={setUnsavedFiles}
                  />
                </div>
              </>
            );
          })()}

          {/* Horizontal Splitter */}
          {showTopPane && showBottomPane && (
            <div
              role="separator"
              aria-orientation="horizontal"
              aria-label="Resize workspace and terminal panels"
              onPointerDown={() => {
                draggingHorizontalRef.current = true;
              }}
              className="h-1.5 shrink-0 cursor-row-resize bg-[var(--well)] border-y border-[var(--line)] hover:bg-[var(--fill)]/35 transition-colors"
            />
          )}

          {/* Bottom Interactive Terminal Pane (kept mounted across layout toggles) */}
          <div
            ref={terminalRegionRef}
            role="region"
            aria-label="Terminal"
            aria-keyshortcuts="F6 Shift+F6"
            tabIndex={-1}
            className={showBottomPane ? 'flex-1 min-h-0 focus-visible:-outline-offset-2' : 'hidden'}
          >
            <TerminalPane
              focusRequest={terminalFocusSeq}
              sessionId={sessionId}
              targets={targetList}
              visible={showBottomPane}
              focusTargetRequest={focusTermReq}
              newTerminalRequest={newTermReq}
            />
          </div>
        </section>
      </main>

      <EnvironmentDrawer
        open={envOpen}
        onOpenChange={setEnvOpen}
        sessionId={detail.session.id}
        profile={detail.session.profile}
        targets={targetList}
        outputs={outputs}
        topologyMarkdown={detail.rendered?.topologyMarkdown}
                    topologyDir={detail.rendered?.topologyDir}
        onNewTerminal={openNewTerminalTarget}
        onFocusTerminal={focusTerminalTarget}
        onOpenWebTab={openWebTabTarget}
      />

      <SubmitReviewModal
        open={submitOpen}
        onOpenChange={setSubmitOpen}
        questions={questions}
        answers={answersMap}
        checkResults={checkResults}
        visited={visited}
        mode={detail.session.mode}
        allowKeepAlive={allowKeepAlive}
        onSelectQuestion={setActiveIndex}
        onConfirmSubmit={handleConfirmSubmit}
        unsavedFiles={unsavedFiles}
        onSaveFiles={async () => (await editorRef.current?.saveAll()) ?? false}
      />

      {state === 'paused' && (
        <BreakOverlay
          title={packTitle}
          breakRemainingSeconds={breakRemainingSeconds}
          totalBreakSeconds={detail.session.breakRemainingSeconds || 15 * 60}
          breaksUsed={breaksUsed}
          maxBreaks={maxBreaks}
          onResume={handleResume}
        />
      )}
    </div>
    </PicturesContext.Provider>
  );
}
