import { useCallback, useEffect, useState, type FormEvent } from 'react';
import {
  bootstrapAuthFromHash,
  clearAuthToken,
  extractTokenFromInput,
  onAuthRequired,
  setAuthToken,
  type AuthBootstrapStatus,
} from './api/auth';
import { APIError, apiClient } from './api/client';
import type { PackSummary, SessionMode, SessionRecord, VersionInfo } from './api/types';
import { AboutDialog } from './components/AboutDialog';
import { StoryDialog } from './components/StoryDialog';
import { UrumiMark } from './components/brand/UrumiMark';
import { useConfirm } from './components/ui/useConfirm';
import { Button } from './components/ui/Button';
import { TooltipProvider } from './components/ui/Tooltip';
import { BuildingLab } from './screens/BuildingLab';
import { ExamLibrary } from './screens/ExamLibrary';
import { ScoreReport } from './screens/ScoreReport';
import { Workbench } from './screens/Workbench';
import { ThemeProvider } from './theme/ThemeProvider';
import { HostAccessList } from './components/HostAccessList';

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
              : 'Urumi stores your sign-in token per browser tab and does not use cookies.'}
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

  const loadCatalog = useCallback(async () => {
    setLoading(true);
    try {
      const [packsRes, sessionsRes, verRes] = await Promise.all([
        apiClient.listPacks(),
        apiClient.listSessions(),
        apiClient.getVersion(),
      ]);
      setPacks(packsRes.packs ?? []);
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

  const handleSubmitInterrupted = useCallback(
    async (sessionId: string) => {
      await apiClient.submitSession(sessionId, false);
      handleCompleted(sessionId);
    },
    [handleCompleted],
  );

  const handlePacksChanged = async () => {
    await loadCatalog();
  };

  // The first start from a source asks, because a pack can run commands on this computer.
  const createSession = useCallback(
    async (payload: Parameters<typeof apiClient.createSession>[0]) => {
      try {
        return await apiClient.createSession(payload);
      } catch (err) {
        if (!(err instanceof APIError) || err.details.code !== 'trust_required') throw err;
        const agreed = await confirm({
          title: 'Do you trust this exam?',
          body: (
            <>
              <p className="text-[var(--ink2)]">
                Exams can run commands on your computer as you. Read what this one does, and start it only if you
                trust where it came from.
              </p>
              <div className="rounded-md border border-[var(--line)] bg-[var(--well)] px-3 py-2">
                <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink3)]">Source</div>
                <div className="break-all font-mono-tabular text-xs text-[var(--ink)]">{err.details.source}</div>
              </div>
              <HostAccessList items={err.details.access ?? []} />
            </>
          ),
          confirmLabel: 'Trust and start',
          maxWidthClass: 'max-w-2xl',
        });
        return agreed ? apiClient.createSession({ ...payload, trustSource: true }) : null;
      }
    },
    [confirm],
  );

  const handleLaunchExam = async (pack: PackSummary, profile: string, mode: SessionMode) => {
    const res = await createSession({
      packId: pack.id,
      profile,
      mode,
      async: true,
    });
    if (!res) return;
    setRoute({ view: 'building', session: res.session, packTitle: pack.title });
  };

  const handlePracticeQuestion = useCallback(
    async (packId: string, questionId: string) => {
      const targetPack = packs.find((p) => p.id === packId);
      const profile = targetPack?.defaultProfile ?? '';
      const res = await createSession({
        packId,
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
        packTitle: targetPack?.title ?? packId,
      });
    },
    [packs, createSession],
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
        <Workbench
          sessionId={route.sessionId}
          versionInfo={versionInfo}
          initialQuestionId={focusQuestionBySession[route.sessionId]}
          onCompleted={() => handleCompleted(route.sessionId)}
          onOpenAbout={() => setAboutOpen(true)}
        />
      )}

      {route.view === 'report' && (
        <ScoreReport
          sessionId={route.sessionId}
          versionInfo={versionInfo}
          onBackToLibrary={() => {
            writeHash('');
            setRoute({ view: 'library' });
            void loadCatalog();
          }}
          onPracticeQuestion={handlePracticeQuestion}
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
          <ExamLibrary
            packs={packs}
            sessions={sessions}
            versionInfo={versionInfo}
            loading={loading}
            onPacksChanged={handlePacksChanged}
            onLaunchExam={handleLaunchExam}
            onStopLab={handleStopLab}
            onSubmitInterrupted={handleSubmitInterrupted}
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
  return (
    <ThemeProvider>
      <TooltipProvider>
        <AppShell />
      </TooltipProvider>
    </ThemeProvider>
  );
}
