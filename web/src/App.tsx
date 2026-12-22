import { Suspense, lazy, useCallback, useEffect, useState, type FormEvent } from 'react';
import {
  bootstrapAuthFromHash,
  clearAuthToken,
  extractTokenFromInput,
  onAuthRequired,
  setAuthToken,
  type AuthBootstrapStatus,
} from './api/auth';
import { APIError, apiClient } from './api/client';
import { keyOfScenario, keyOfSession, scenarioKey } from './api/scenarioKey';
import type { CollectionSummary, PackProblem, PackSummary, SessionMode, SessionRecord, VersionInfo } from './api/types';
import { AboutDialog } from './components/AboutDialog';
import { StoryDialog } from './components/StoryDialog';
import { UrumiMark } from './components/brand/UrumiMark';
import { useChoose, useConfirm } from './components/ui/useConfirm';
import { secondSessionChoices, sessionClock, type SecondSessionAnswer } from './components/RunningSessions';
import { Button } from './components/ui/Button';
import { TooltipProvider } from './components/ui/Tooltip';
import { useFullscreenShortcut } from './components/ui/fullscreen';
import { BuildingLab } from './screens/BuildingLab';
import { Library } from './screens/Library';
import { ScoreReport } from './screens/ScoreReport';
import { ThemeProvider } from './theme/ThemeProvider';
import { ShieldOff } from 'lucide-react';
import { ContainmentBanner, HostAccessList } from './components/HostAccessList';

// Load the workbench (and its terminal + editor engines) only when a session opens.
const Workbench = lazy(() =>
  import('./screens/Workbench').then((m) => ({ default: m.Workbench })),
);

type ActiveRoute =
  | { view: 'library' }
  | { view: 'building'; session: SessionRecord; packTitle: string }
  | { view: 'active'; sessionId: string }
  | { view: 'report'; sessionId: string };

function readInitialRoute(): ActiveRoute {
  if (typeof window === 'undefined') return { view: 'library' };
  const rawHash = window.location.hash.startsWith('#')
    ? window.location.hash.slice(1)
    : window.location.hash;
  if (!rawHash) return { view: 'library' };
  const params = new URLSearchParams(rawHash);
  const sess = params.get('session');
  if (sess) return { view: 'active', sessionId: sess };
  const rep = params.get('report');
  if (rep) return { view: 'report', sessionId: rep };
  return { view: 'library' };
}

function writeHash(hash: string) {
  if (typeof window === 'undefined') return;
  if (window.location.hash !== hash) {
    window.history.replaceState(
      null,
      '',
      hash || window.location.pathname + window.location.search,
    );
  }
}

function AuthGate({
  status,
  onAuthenticated,
}: {
  status: Exclude<AuthBootstrapStatus, 'ready'>;
  onAuthenticated: () => void;
}) {
  const [rawInput, setRawInput] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const token = extractTokenFromInput(rawInput);
    if (!token) {
      setError('Paste the Open browser URL or token from your urumi ui terminal.');
      return;
    }
    setSubmitting(true);
    setError(null);
    setAuthToken(token);
    try {
      await apiClient.getVersion();
      onAuthenticated();
    } catch (err) {
      clearAuthToken();
      setError(err instanceof Error ? err.message : 'Invalid authentication token');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] text-[var(--ink)] p-6">
      <div className="w-full max-w-md rounded-lg border border-[var(--line)] bg-[var(--surface)] p-6 space-y-4 shadow-sm">
        <div className="space-y-1.5">
          <UrumiMark size={30} withWordmark className="mb-3 text-[var(--ink)]" />
          <h1 className="font-display text-xl font-semibold">Authentication required</h1>
          <p className="text-sm text-[var(--ink2)]">
            {status === 'expired'
              ? 'This one-time sign-in link has expired or already been used.'
              : 'This browser has no sign-in for this run of Urumi. Once you sign in, other tabs here stay signed in until Urumi stops.'}
          </p>
          <p className="text-sm text-[var(--ink2)]">
            Open the <span className="font-mono-tabular">Open browser:</span> link printed in
            your <span className="font-mono-tabular">urumi ui</span> terminal, or paste it
            below.
          </p>
        </div>

        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3">
          <input
            type="password"
            value={rawInput}
            onChange={(e) => setRawInput(e.target.value)}
            placeholder="http://127.0.0.1:.../#token=... or token"
            aria-label="Sign-in URL or token"
            className="w-full h-9 rounded-md border border-[var(--line)] bg-[var(--ground)] px-3 text-sm font-mono-tabular text-[var(--ink)] focus:outline-none focus:border-[var(--fill)]"
          />
          {error && (
            <p role="alert" className="text-xs text-[var(--fail)]">
              {error}
            </p>
          )}
          <Button type="submit" variant="primary" disabled={submitting} className="w-full">
            {submitting ? 'Signing in...' : 'Sign in'}
          </Button>
        </form>
      </div>
    </div>
  );
}

function AppShell() {
  const [authState, setAuthState] = useState<'checking' | AuthBootstrapStatus>('checking');
  const [packs, setPacks] = useState<PackSummary[]>([]);
  const [packProblems, setPackProblems] = useState<PackProblem[]>([]);
  const [collections, setCollections] = useState<CollectionSummary[]>([]);
  const [sessions, setSessions] = useState<SessionRecord[]>([]);
  const [versionInfo, setVersionInfo] = useState<VersionInfo | null>(null);
  const [loading, setLoading] = useState(true);
  const [banner, setBanner] = useState<string | null>(null);
  const [aboutOpen, setAboutOpen] = useState(false);
  const [storyOpen, setStoryOpen] = useState(false);
  const [focusQuestionBySession, setFocusQuestionBySession] = useState<Record<string, string>>({});
  const [route, setRoute] = useState<ActiveRoute>(readInitialRoute);

  useEffect(() => {
    let cancelled = false;
    void bootstrapAuthFromHash().then((status) => {
      if (cancelled) return;
      setAuthState(status);
      if (status === 'ready') {
        setRoute(readInitialRoute());
      }
    });
    const unsubscribe = onAuthRequired(() => {
      setAuthState('missing');
    });
    return () => {
      cancelled = true;
      unsubscribe();
    };
  }, []);

  const [confirm, confirmDialog] = useConfirm();
  const [choose, chooseDialog] = useChoose<SecondSessionAnswer>();

  const loadCatalog = useCallback(async () => {
    setLoading(true);
    try {
      const [packsRes, sessionsRes, verRes] = await Promise.all([
        apiClient.listPacks(),
        apiClient.listSessions(),
        apiClient.getVersion(),
      ]);
      setPacks(packsRes.packs ?? []);
      setPackProblems(packsRes.problems ?? []);
      setCollections(packsRes.collections ?? []);
      setSessions(sessionsRes.sessions ?? []);
      setVersionInfo(verRes);
    } catch (err) {
      setBanner(err instanceof Error ? err.message : 'Unable to reach the Urumi backend');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (authState === 'ready') {
      void loadCatalog();
    }
  }, [authState, loadCatalog]);

  const handleStopLab = useCallback(async (sessionId: string) => {
    try {
      const rec = await apiClient.cancelSession(sessionId);
      if (rec.state === 'orphaned') {
        throw new Error(
          `The lab could not be removed: ${rec.errorMessage || 'teardown failed'}. Run urumi cleanup to try again.`,
        );
      }
    } catch (err) {
      setBanner(err instanceof Error ? err.message : 'Unable to stop the lab');
      throw err;
    } finally {
      const res = await apiClient.listSessions().catch(() => null);
      if (res) setSessions(res.sessions ?? []);
    }
  }, []);

  const handleCompleted = useCallback(
    (sessionId: string) => {
      writeHash(`#report=${encodeURIComponent(sessionId)}`);
      setRoute({ view: 'report', sessionId });
      void loadCatalog();
    },
    [loadCatalog],
  );

  const backToLibrary = useCallback(() => {
    writeHash('');
    setRoute({ view: 'library' });
    void loadCatalog();
  }, [loadCatalog]);

  const handleSubmitInterrupted = useCallback(
    async (sessionId: string) => {
      await apiClient.submitSession(sessionId, false);
      handleCompleted(sessionId);
    },
    [handleCompleted],
  );

  const titleOfSession = useCallback(
    (s: SessionRecord) =>
      packs.find((p) => keyOfScenario(p) === keyOfSession(s))?.title ?? s.scenarioId ?? s.packId,
    [packs],
  );

  const handleContinueSession = useCallback(
    (s: SessionRecord) => {
      if (s.state === 'preflight' || s.state === 'provisioning') {
        setRoute({ view: 'building', session: s, packTitle: titleOfSession(s) });
        return;
      }
      writeHash(`#session=${encodeURIComponent(s.id)}`);
      setRoute({ view: 'active', sessionId: s.id });
    },
    [titleOfSession],
  );

  const handleSubmitRunning = useCallback(
    async (s: SessionRecord) => {
      const sure = await confirm({
        title: `Submit ${titleOfSession(s)}?`,
        body: (
          <p className="text-[var(--ink2)]">
            Urumi grades the lab as it is now and opens your score report. You can&apos;t change your answers after
            this.
          </p>
        ),
        confirmLabel: 'Submit and grade',
      });
      if (!sure) return;
      await apiClient.submitSession(s.id, false);
      handleCompleted(s.id);
    },
    [confirm, titleOfSession, handleCompleted],
  );

  const handleStopRunning = useCallback(
    async (s: SessionRecord) => {
      const sure = await confirm({
        title: `Stop ${titleOfSession(s)} without a score?`,
        body: (
          <p className="text-[var(--ink2)]">
            Urumi removes the lab and everything in it. This attempt is not graded and gets no score report. To keep
            a score, select <strong>Submit</strong> instead.
          </p>
        ),
        confirmLabel: 'Stop lab',
        danger: true,
      });
      if (!sure) return;
      await handleStopLab(s.id);
    },
    [confirm, titleOfSession, handleStopLab],
  );

  // A running session's clock may run out, or another tab may submit it, while the Library is open.
  const anyRunning = sessions.some((s) => s.running);
  useEffect(() => {
    if (route.view !== 'library' || !anyRunning) return;
    const id = window.setInterval(() => {
      void apiClient
        .listSessions()
        .then((res) => setSessions(res.sessions ?? []))
        .catch(() => {});
    }, 10_000);
    return () => window.clearInterval(id);
  }, [route.view, anyRunning]);

  const handlePacksChanged = async () => {
    await loadCatalog();
  };

  // A start asks first when the person hasn't trusted the source, or the scenario asks for more than they agreed to. A
  // scenario that turns the sandbox off is asked about a second time.
  const createSession = useCallback(
    async (payload: Parameters<typeof apiClient.createSession>[0]) => {
      try {
        return await apiClient.createSession(payload);
      } catch (err) {
        if (!(err instanceof APIError) || err.details.code !== 'trust_required') throw err;
        const { review, source, trusted, unsandboxed } = err.details;
        const state = review?.state ?? 'unsandboxed';
        const agreed = await confirm({
          title: trusted ? 'This scenario now asks for more' : 'Do you trust this pack?',
          body: (
            <>
              <p className="text-[var(--ink2)]">
                {trusted
                  ? 'You trust the pack this scenario comes from, but the scenario now asks for more than you agreed to. Read what it does, and start it only if that is what you expect.'
                  : 'The scenarios in a pack can run commands on your computer. Read what this one does, and start it only if you trust the pack it comes from. Trusting a pack covers its other scenarios too, unless one asks for more than the sandbox allows.'}
              </p>
              {review && <ContainmentBanner review={review} />}
              <div className="rounded-md border border-[var(--line)] bg-[var(--well)] px-3 py-2">
                <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink3)]">Source</div>
                <div className="break-all font-mono-tabular text-xs text-[var(--ink)]">{source}</div>
              </div>
              {review && <HostAccessList review={review} />}
            </>
          ),
          confirmLabel: unsandboxed ? 'Continue' : state === 'more' ? 'Allow and start' : 'Trust and start',
          maxWidthClass: 'max-w-2xl',
        });
        if (!agreed) return null;
        if (unsandboxed) {
          const sure = await confirm({
            title: 'Run this scenario without the sandbox?',
            body: (
              <>
                <div className="flex items-start gap-3 rounded-lg border border-[var(--fail)]/35 bg-[var(--failt)] px-3.5 py-3 text-[var(--fail)]">
                  <ShieldOff className="mt-0.5 h-5 w-5 shrink-0" aria-hidden />
                  <p className="font-medium">
                    This scenario turns Urumi’s sandbox off. Its commands will run as you, with nothing to stop them reading
                    or changing your files, using your keys and tokens, or sending them over the internet.
                  </p>
                </div>
                <p className="text-[var(--ink2)]">
                  Only continue if you wrote this scenario, or you know its author and why it needs this. Urumi won’t ask again
                  for this scenario unless it changes what it asks for.
                </p>
              </>
            ),
            confirmLabel: 'Run without the sandbox',
            danger: true,
          });
          if (!sure) return null;
        }
        return apiClient.createSession({ ...payload, trustSource: true, allowUnsandboxed: unsandboxed });
      }
    },
    [confirm],
  );

  // Starting a scenario while another runs leaves the other one out of sight, its clock still going. Ask first.
  // Returns true when the new scenario should start.
  const settleRunningSessions = useCallback(
    async (mode: SessionMode, newTitle: string): Promise<boolean> => {
      const fresh = await apiClient.listSessions().catch(() => null);
      const all = fresh?.sessions ?? sessions;
      if (fresh) setSessions(all);
      const running = all.filter((s) => s.running);
      if (running.length === 0) return true;
      const one = running.length === 1;
      const choices = secondSessionChoices(mode, running);
      const answer = await choose({
        title: one ? `${titleOfSession(running[0])} is still running` : `${running.length} scenarios are still running`,
        body: (
          <>
            <ul className="space-y-1.5">
              {running.map((s) => (
                <li
                  key={s.id}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-[var(--line)] bg-[var(--well)] px-3 py-2"
                >
                  <span className="font-medium text-[var(--ink)]">{titleOfSession(s)}</span>
                  <span className="text-xs font-mono-tabular text-[var(--ink2)]">
                    {s.mode === 'strict' ? 'Strict mode' : 'Practice mode'} · {sessionClock(s, 0).text}
                  </span>
                </li>
              ))}
            </ul>
            {choices.some((c) => c.value === 'start') ? (
              <p className="text-[var(--ink2)]">
                {one ? 'Its lab and its clock keep running' : 'Their labs and clocks keep running'} if you start{' '}
                <strong className="text-[var(--ink)]">{newTitle}</strong> beside{' '}
                {one ? 'it' : 'them'}, and the labs share this computer&apos;s memory and ports.
              </p>
            ) : (
              <p className="text-[var(--ink2)]">
                A strict run has to run on its own, so its clock can&apos;t run out while you look elsewhere.{' '}
                {one ? 'Continue it, or stop it' : 'Stop them'} without a score to start{' '}
                <strong className="text-[var(--ink)]">{newTitle}</strong>.
              </p>
            )}
          </>
        ),
        choices,
        maxWidthClass: 'max-w-lg',
      });
      if (answer === 'continue') {
        handleContinueSession(running[0]);
        return false;
      }
      if (answer === 'stop') {
        try {
          for (const s of running) await handleStopLab(s.id);
        } catch {
          return false;
        }
        return true;
      }
      return answer === 'start';
    },
    [choose, sessions, titleOfSession, handleContinueSession, handleStopLab],
  );

  const handleLaunch = async (pack: PackSummary, profile: string, mode: SessionMode) => {
    if (!(await settleRunningSessions(mode, pack.title))) return;
    const res = await createSession({
      packId: pack.packId || pack.id,
      scenarioId: pack.id,
      profile,
      mode,
      async: true,
    });
    if (!res) return;
    setRoute({ view: 'building', session: res.session, packTitle: pack.title });
  };

  const handlePracticeQuestion = useCallback(
    async (packId: string, scenarioId: string, questionId: string) => {
      const targetPack = packs.find((p) => keyOfScenario(p) === scenarioKey(packId, scenarioId));
      const profile = targetPack?.defaultProfile ?? '';
      if (!(await settleRunningSessions('practice', targetPack?.title ?? scenarioId))) return;
      const res = await createSession({
        packId,
        scenarioId,
        profile,
        mode: 'practice',
        async: true,
      });
      if (!res) return;
      setFocusQuestionBySession((prev) => ({
        ...prev,
        [res.session.id]: questionId,
      }));
      setRoute({
        view: 'building',
        session: res.session,
        packTitle: targetPack?.title ?? scenarioId,
      });
    },
    [packs, createSession, settleRunningSessions],
  );

  if (authState === 'checking') {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] text-[var(--ink2)] text-sm">
        Checking session...
      </div>
    );
  }

  if (authState !== 'ready') {
    return (
      <AuthGate
        status={authState}
        onAuthenticated={() => {
          setBanner(null);
          setRoute(readInitialRoute());
          setAuthState('ready');
        }}
      />
    );
  }

  return (
    <>
      {confirmDialog}
      {chooseDialog}
      {route.view === 'building' && (
        <BuildingLab
          session={route.session}
          packTitle={route.packTitle}
          onEnterSession={(sid) => {
            writeHash(`#session=${encodeURIComponent(sid)}`);
            setRoute({ view: 'active', sessionId: sid });
          }}
          onCancelled={() => {
            writeHash('');
            setRoute({ view: 'library' });
            void loadCatalog();
          }}
        />
      )}

      {route.view === 'active' && (
        <Suspense
          fallback={
            <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] text-[var(--ink2)] text-sm">
              Loading workbench...
            </div>
          }
        >
          <Workbench
            key={route.sessionId}
            sessionId={route.sessionId}
            initialQuestionId={focusQuestionBySession[route.sessionId]}
            onCompleted={() => handleCompleted(route.sessionId)}
            onBackToLibrary={backToLibrary}
          />
        </Suspense>
      )}

      {route.view === 'report' && (
        <ScoreReport
          sessionId={route.sessionId}
          versionInfo={versionInfo}
          onBackToLibrary={backToLibrary}
          onPracticeQuestion={handlePracticeQuestion}
          leftoverLab={sessions.find((s) => s.id === route.sessionId && s.report && (s.state === 'orphaned' || s.interrupted))}
          labKept={sessions.some((s) => s.id === route.sessionId && s.state === 'kept')}
          onStopLab={handleStopLab}
          onOpenAbout={() => setAboutOpen(true)}
        />
      )}

      {route.view === 'library' && (
        <>
          {banner && (
            <div
              role="status"
              className="bg-[var(--term)] text-[var(--tink)] border-b border-[var(--tline)] px-4 py-2 text-xs font-mono-tabular flex items-center justify-between"
            >
              <span>{banner}</span>
              <button
                type="button"
                onClick={() => setBanner(null)}
                className="text-[var(--tmark)] hover:underline cursor-pointer"
              >
                Dismiss
              </button>
            </div>
          )}
          <Library
            packs={packs}
            packProblems={packProblems}
            collections={collections}
            sessions={sessions}
            versionInfo={versionInfo}
            loading={loading}
            onPacksChanged={handlePacksChanged}
            onLaunch={handleLaunch}
            onStopLab={handleStopLab}
            onSubmitInterrupted={handleSubmitInterrupted}
            onContinueSession={handleContinueSession}
            onSubmitRunning={handleSubmitRunning}
            onStopRunning={handleStopRunning}
            onViewReport={(sessionId) => {
              writeHash(`#report=${encodeURIComponent(sessionId)}`);
              setRoute({ view: 'report', sessionId });
            }}
            onOpenAbout={() => setAboutOpen(true)}
            onOpenStory={() => setStoryOpen(true)}
          />
        </>
      )}

      <AboutDialog
        open={aboutOpen}
        onOpenChange={setAboutOpen}
        versionInfo={versionInfo}
        onOpenStory={() => {
          setAboutOpen(false);
          setStoryOpen(true);
        }}
      />
      <StoryDialog open={storyOpen} onOpenChange={setStoryOpen} />
    </>
  );
}

export function App() {
  // Ctrl+Shift+F makes Urumi full screen on every screen.
  useFullscreenShortcut();

  return (
    <ThemeProvider>
      <TooltipProvider>
        <AppShell />
      </TooltipProvider>
    </ThemeProvider>
  );
}
