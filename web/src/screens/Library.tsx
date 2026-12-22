import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  GitBranch,
  History,
  Lock,
  Play,
  RefreshCw,
  Search,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import { apiClient, APIError } from '../api/client';
import { keyOfScenario, keyOfSession, scenarioKey } from '../api/scenarioKey';
import { isSafeHttpHref } from '../components/workbench/MarkdownView';
import type {
  CatalogPackEntry,
  CatalogSummary,
  CollectionSummary,
  PackProblem,
  PackSummary,
  PreflightReport,
  SessionMode,
  SessionRecord,
  VersionInfo,
} from '../api/types';
import { UrumiMark } from '../components/brand/UrumiMark';
import { BladeGauge, type BladeLayer } from '../components/brand/BladeGauge';
import { InterruptedSessionsNotice, KeptLabsNotice, StopLabButton } from '../components/KeptLabs';
import { RunningSessionsNotice } from '../components/RunningSessions';
import { FoundPacksDialog, type FoundPacks } from '../components/FoundPacksDialog';
import { PackProblems } from '../components/PackProblems';
import { Collections } from '../components/Collections';
import { CatalogPacks } from '../components/CatalogPacks';
import { topTags } from './topTags';
import { ModeSwitch, defaultMode } from '../components/ModeSwitch';
import { Badge } from '../components/ui/Badge';
import { Button } from '../components/ui/Button';
import { Input } from '../components/ui/Input';
import { useConfirm } from '../components/ui/useConfirm';
import { ThemeMenu } from '../theme/ThemeMenu';
import { FullscreenButton } from '../components/ui/fullscreen';
import { ContainmentMark, SandboxStatusBanner, SandboxUnavailableNotice } from '../components/Containment';
import { HostAccessPanel } from '../components/HostAccessPanel';
import { FixHint } from '../components/FixHint';

const DOMAIN_LAYER_COLORS = [1, 2, 3, 4, 5, 6].map((n) => `var(--topic${n})`);

export interface LibraryProps {
  packs: PackSummary[];
  /** Packs Urumi knows about but could not load. */
  packProblems?: PackProblem[];
  /** Collections of scenarios, with the person's progress through them. */
  collections?: CollectionSummary[];
  sessions: SessionRecord[];
  versionInfo: VersionInfo | null;
  loading: boolean;
  onPacksChanged: (selectPackId?: string) => Promise<void>;
  onLaunch: (pack: PackSummary, profile: string, mode: SessionMode) => Promise<void>;
  onStopLab: (sessionId: string) => Promise<void>;
  onSubmitInterrupted: (sessionId: string) => Promise<void>;
  /** Go back to a session this run of Urumi is building or running. */
  onContinueSession?: (session: SessionRecord) => void;
  /** Ask first, then submit a running session. */
  onSubmitRunning?: (session: SessionRecord) => Promise<void>;
  /** Ask first, then stop a running session's lab without a score. */
  onStopRunning?: (session: SessionRecord) => Promise<void>;
  onViewReport: (sessionId: string) => void;
  onOpenAbout?: () => void;
  onOpenStory?: () => void;
}

/**
 * The key of the scenario at the top of the list: the first step of the first collection, as
 * collections come first, or else the first scenario.
 */
export function firstListedKey(packs: PackSummary[], collections: CollectionSummary[]): string {
  const visible = packs.filter((p) => !p.hidden);
  const pool = visible.length > 0 ? visible : packs;
  const installed = new Set(pool.map(keyOfScenario));
  for (const c of collections) {
    for (const step of c.steps) {
      const key = scenarioKey(c.packId, step.scenarioId);
      if (!step.missing && installed.has(key)) return key;
    }
  }
  return pool[0] ? keyOfScenario(pool[0]) : '';
}

export function Library({
  packs,
  packProblems = [],
  collections = [],
  sessions,
  versionInfo,
  loading,
  onPacksChanged,
  onLaunch,
  onStopLab,
  onSubmitInterrupted,
  onContinueSession,
  onSubmitRunning,
  onStopRunning,
  onViewReport,
  onOpenAbout,
  onOpenStory,
}: LibraryProps) {
  const [search, setSearch] = useState('');
  const [selectedTrack, setSelectedTrack] = useState<string>('All');
  const [selectedId, setSelectedId] = useState<string>(() => firstListedKey(packs, collections));
  // The selection is a scenario's key, or a pack's ID and a slash, for the first scenario in that pack.
  const isSelection = (p: PackSummary) => {
    const key = keyOfScenario(p);
    return key === selectedId || (selectedId.endsWith('/') && key.startsWith(selectedId));
  };
  const [chosenProfile, setChosenProfile] = useState<string>('');

  const [preflight, setPreflight] = useState<PreflightReport | null>(null);
  const [preflightLoading, setPreflightLoading] = useState(false);
  const [preflightError, setPreflightError] = useState<string | null>(null);

  const [gitSource, setGitSource] = useState('');
  const [installing, setInstalling] = useState(false);
  const [installError, setInstallError] = useState<string | null>(null);

  const [launchingMode, setLaunchingMode] = useState<SessionMode | null>(null);
  const [launchError, setLaunchError] = useState<string | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyError, setHistoryError] = useState<string | null>(null);
  const [confirm, confirmDialog] = useConfirm();
  const [foundPacks, setFoundPacks] = useState<FoundPacks | null>(null);

  const [libraryTab, setLibraryTab] = useState<'installed' | 'catalog'>('installed');
  const [catalogs, setCatalogs] = useState<CatalogSummary[]>([]);
  const [catalogEntries, setCatalogEntries] = useState<CatalogPackEntry[]>([]);
  const [catalogURL, setCatalogURL] = useState('');
  const [catalogBusy, setCatalogBusy] = useState(false);
  const [catalogError, setCatalogError] = useState<string | null>(null);
  const [installingCatalogId, setInstallingCatalogId] = useState<string | null>(null);
  const [packManageBusy, setPackManageBusy] = useState(false);
  const [packManageError, setPackManageError] = useState<string | null>(null);
  const [hiddenSectionOpen, setHiddenSectionOpen] = useState(false);

  const loadCatalogs = async () => {
    try {
      const res = await apiClient.listCatalogs();
      setCatalogs(res.catalogs ?? []);
      setCatalogEntries(res.entries ?? []);
    } catch {
      // Non-fatal; catalog list stays empty until subscribed.
    }
  };

  useEffect(() => {
    void loadCatalogs();
  }, []);

  useEffect(() => {
    if (packs.length > 0 && !packs.some(isSelection)) {
      setSelectedId(firstListedKey(packs, collections));
    }
  }, [packs, collections, selectedId]);

  const visiblePacks = useMemo(() => packs.filter((p) => !p.hidden), [packs]);
  const hiddenPacks = useMemo(() => packs.filter((p) => p.hidden), [packs]);
  const hiddenKeys = useMemo(() => new Set(hiddenPacks.map(keyOfScenario)), [hiddenPacks]);
  const hiddenByPack = useMemo(() => {
    const groups = new Map<string, { packId: string; packTitle: string; packHidden: boolean; scenarios: PackSummary[] }>();
    for (const p of hiddenPacks) {
      const packId = p.packId || p.id;
      const existing = groups.get(packId);
      if (existing) {
        existing.scenarios.push(p);
        if (p.packHidden) existing.packHidden = true;
      } else {
        groups.set(packId, {
          packId,
          packTitle: p.packTitle || p.title,
          packHidden: !!p.packHidden,
          scenarios: [p],
        });
      }
    }
    return Array.from(groups.values());
  }, [hiddenPacks]);

  // The filter shows the most used tags, so a library with many scenarios still has a short row of choices.
  const tracks = useMemo(() => topTags(visiblePacks), [visiblePacks]);

  const filteredPacks = useMemo(() => {
    const q = search.trim().toLowerCase();
    return visiblePacks.filter((p) => {
      if (selectedTrack !== 'All' && !(p.tags ?? []).includes(selectedTrack)) {
        return false;
      }
      if (!q) return true;
      const haystack = [
        p.title,
        p.id,
        p.packTitle ?? '',
        p.summary ?? '',
        ...(p.tags ?? []),
        ...Object.values(p.profiles).map((pr) => pr.driver),
      ]
        .join(' ')
        .toLowerCase();
      return haystack.includes(q);
    });
  }, [visiblePacks, search, selectedTrack]);

  // A scenario in a collection is listed in its collection only, so the list does not show it twice.
  const collectedKeys = useMemo(
    () => new Set(collections.flatMap((c) => c.steps.map((s) => scenarioKey(c.packId, s.scenarioId)))),
    [collections],
  );
  const looseScenarios = useMemo(
    () => filteredPacks.filter((p) => !collectedKeys.has(keyOfScenario(p))),
    [filteredPacks, collectedKeys],
  );
  const filtering = search.trim() !== '' || selectedTrack !== 'All';
  const matchKeys = useMemo(
    () => (filtering ? new Set(filteredPacks.map(keyOfScenario)) : null),
    [filtering, filteredPacks],
  );

  const selectedPack = useMemo(
    () => packs.find(isSelection) ?? filteredPacks[0] ?? packs[0] ?? null,
    [packs, filteredPacks, selectedId],
  );
  const selectedKey = selectedPack ? keyOfScenario(selectedPack) : '';
  const selectedPackGroupId = selectedPack ? selectedPack.packId || selectedPack.id : '';
  const packScenarios = useMemo(() => {
    if (!selectedPackGroupId) return [];
    return packs.filter((p) => (p.packId || p.id) === selectedPackGroupId);
  }, [packs, selectedPackGroupId]);
  const packHiddenCount = useMemo(
    () => packScenarios.filter((p) => p.hidden).length,
    [packScenarios],
  );

  // The chosen profile may belong to another scenario, so fall back to this scenario's default.
  const selectedProfile = !selectedPack
    ? ''
    : selectedPack.profiles[chosenProfile]
      ? chosenProfile
      : selectedPack.defaultProfile || Object.keys(selectedPack.profiles)[0] || '';

  const preflightSeq = useRef(0);

  const runPreflight = async (scenario: PackSummary, profile: string) => {
    // Only the newest check counts: an answer about another scenario may arrive late.
    const seq = ++preflightSeq.current;
    setPreflight(null);
    setPreflightLoading(true);
    setPreflightError(null);
    try {
      const report = await apiClient.preflightScenario(scenario.packId || scenario.id, scenario.id, profile);
      if (seq === preflightSeq.current) setPreflight(report);
    } catch (err) {
      if (seq === preflightSeq.current) {
        setPreflightError(err instanceof Error ? err.message : 'Pre-flight check failed');
      }
    } finally {
      if (seq === preflightSeq.current) setPreflightLoading(false);
    }
  };

  useEffect(() => {
    if (!selectedPack || !selectedProfile) return;
    setLaunchError(null);
    void runPreflight(selectedPack, selectedProfile);
  }, [selectedKey, selectedProfile]);

  const installPack = async (
    source: string,
    options: Parameters<typeof apiClient.installPack>[1] = {},
  ) => {
    try {
      return await apiClient.installPack(source, options);
    } catch (err) {
      if (err instanceof APIError && err.details.code === 'several_packs') {
        setFoundPacks({
          source: err.details.source ?? source,
          commit: err.details.commit ?? '',
          packs: err.details.packs ?? [],
          incomplete: err.details.incomplete ?? false,
        });
        return null;
      }
      if (!(err instanceof APIError) || err.details.code !== 'pack_exists') throw err;
      const agreed = await confirm({
        title: 'Replace the installed scenario?',
        body: <p className="break-words">{err.message}.</p>,
        confirmLabel: 'Replace',
      });
      return agreed ? apiClient.installPack(source, { ...options, replace: true }) : null;
    }
  };

  const handleDeleteAttempt = async (sess: SessionRecord) => {
    const agreed = await confirm({
      title: 'Delete this attempt?',
      body: <p>Its answers, score report and files are deleted. You cannot undo this.</p>,
      confirmLabel: 'Delete',
    });
    if (!agreed) return;
    setHistoryError(null);
    try {
      await apiClient.deleteSession(sess.id);
      await onPacksChanged();
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : 'Unable to delete the attempt');
    }
  };

  const handleInstall = async (e: FormEvent) => {
    e.preventDefault();
    const src = gitSource.trim();
    if (!src) return;
    setInstalling(true);
    setInstallError(null);
    try {
      const installed = await installPack(src);
      if (!installed) return;
      setGitSource('');
      await Promise.all([onPacksChanged(installed.id), loadCatalogs()]);
      setSelectedId(keyOfScenario(installed));
    } catch (err) {
      setInstallError(
        err instanceof APIError ? err.message : 'Unable to add from this source',
      );
    } finally {
      setInstalling(false);
    }
  };

  const handleSubscribeCatalog = async (e: FormEvent) => {
    e.preventDefault();
    const u = catalogURL.trim();
    if (!u) return;
    setCatalogBusy(true);
    setCatalogError(null);
    try {
      await apiClient.subscribeCatalog(u);
      setCatalogURL('');
      await loadCatalogs();
    } catch (err) {
      setCatalogError(err instanceof Error ? err.message : 'Unable to subscribe catalog');
    } finally {
      setCatalogBusy(false);
    }
  };

  const handleSyncCatalogs = async () => {
    setCatalogBusy(true);
    setCatalogError(null);
    try {
      const res = await apiClient.syncCatalogs();
      setCatalogs(res.catalogs ?? []);
      setCatalogEntries(res.entries ?? []);
    } catch (err) {
      setCatalogError(err instanceof Error ? err.message : 'Catalog sync failed');
    } finally {
      setCatalogBusy(false);
    }
  };

  const handleRemoveCatalog = async (url: string) => {
    setCatalogBusy(true);
    setCatalogError(null);
    try {
      await apiClient.removeCatalog(url);
      await loadCatalogs();
    } catch (err) {
      setCatalogError(err instanceof Error ? err.message : 'Unable to remove catalog');
    } finally {
      setCatalogBusy(false);
    }
  };

  const handleInstallCatalogPack = async (entry: CatalogPackEntry) => {
    setInstallingCatalogId(entry.id);
    setCatalogError(null);
    try {
      const installed = await installPack(entry.source, {
        ref: entry.ref,
        subpath: entry.subpath,
        commit: entry.commit,
      });
      if (!installed) return;
      await Promise.all([onPacksChanged(installed.id), loadCatalogs()]);
      setSelectedId(keyOfScenario(installed));
      setLibraryTab('installed');
    } catch (err) {
      setCatalogError(err instanceof Error ? err.message : 'Unable to install catalog pack');
    } finally {
      setInstallingCatalogId(null);
    }
  };

  // updatePackById updates a pack, asking first when the update changes files that can run commands. It returns
  // false when the person says no.
  const updatePackById = async (id: string): Promise<boolean> => {
    let updated: PackSummary;
    try {
      updated = await apiClient.updatePack(id);
    } catch (err) {
      if (!(err instanceof APIError) || err.details.code !== 'update_changes') throw err;
      const agreed = await confirm({
        title: 'Apply this update?',
        body: (
          <>
            <p>It changes files that can run commands on your computer:</p>
            <ul className="max-h-60 overflow-y-auto font-mono-tabular text-xs">
              {err.details.files?.map((name) => <li key={name}>{name}</li>)}
            </ul>
            <p className="break-all text-xs text-[var(--ink2)]">Commit {err.details.commit}</p>
          </>
        ),
        confirmLabel: 'Update',
      });
      if (!agreed) return false;
      updated = await apiClient.updatePack(id, err.details.commit);
    }
    await Promise.all([onPacksChanged(updated.id), loadCatalogs()]);
    return true;
  };

  const removePackById = async (id: string) => {
    await apiClient.removePack(id);
    await Promise.all([onPacksChanged(), loadCatalogs()]);
  };

  const handleUpdatePack = async () => {
    if (!selectedPack) return;
    setPackManageBusy(true);
    setPackManageError(null);
    try {
      await updatePackById(selectedPack.packId || selectedPack.id);
    } catch (err) {
      setPackManageError(err instanceof Error ? err.message : 'Pack update failed');
    } finally {
      setPackManageBusy(false);
    }
  };

  const handleRemovePack = async () => {
    if (!selectedPack) return;
    setPackManageBusy(true);
    setPackManageError(null);
    try {
      await removePackById(selectedPack.packId || selectedPack.id);
    } catch (err) {
      setPackManageError(err instanceof Error ? err.message : 'Pack removal failed');
    } finally {
      setPackManageBusy(false);
    }
  };

  const handleSetVisibility = async (packId: string, hidden: boolean, scenarioId?: string) => {
    setPackManageBusy(true);
    setPackManageError(null);
    try {
      await apiClient.setPackVisibility(packId, hidden, scenarioId);
      await onPacksChanged();
    } catch (err) {
      setPackManageError(err instanceof Error ? err.message : 'Unable to update visibility');
    } finally {
      setPackManageBusy(false);
    }
  };

  const handleStart = async (mode: SessionMode) => {
    if (!selectedPack || !selectedProfile) return;
    setLaunchingMode(mode);
    setLaunchError(null);
    try {
      await onLaunch(selectedPack, selectedProfile, mode);
    } catch (err) {
      setLaunchError(err instanceof Error ? err.message : 'Failed to launch session');
    } finally {
      setLaunchingMode(null);
    }
  };

  const domainLayers: BladeLayer[] = useMemo(() => {
    if (!selectedPack) return [];
    const totalWeights = selectedPack.domains.reduce(
      (sum, d) => sum + (selectedPack.domainWeights?.[d.id] ?? 0),
      0,
    );
    return selectedPack.domains.map((d, i) => ({
      id: d.id,
      label: d.title,
      value:
        totalWeights > 0
          ? selectedPack.domainWeights?.[d.id] ?? 0
          : 100 / Math.max(1, selectedPack.domains.length),
      color: DOMAIN_LAYER_COLORS[i % DOMAIN_LAYER_COLORS.length],
    }));
  }, [selectedPack]);

  const totalDomainPoints = useMemo(
    () => domainLayers.reduce((sum, l) => sum + l.value, 0) || 100,
    [domainLayers],
  );

  const packAttempts = useMemo(() => {
    if (!selectedPack) return [];
    return sessions
      .filter((s) => keyOfSession(s) === selectedKey)
      .slice(0, 10)
      .reverse();
  }, [sessions, selectedPack, selectedKey]);

  // A session's title is its scenario's, or its ID when the scenario is no longer in the Library.
  const titleOfSession = (sess: SessionRecord) =>
    packs.find((p) => keyOfScenario(p) === keyOfSession(sess))?.title ?? sess.scenarioId ?? sess.packId;

  const activeProfileBrief = selectedPack ? selectedPack.profiles[selectedProfile] : undefined;
  const strictEnabled = selectedPack?.settings.modes?.strict?.enabled ?? true;
  const practiceEnabled = selectedPack?.settings.modes?.practice?.enabled ?? true;
  // The chosen mode resets to the scenario's default when another scenario is selected.
  const [modeChoice, setModeChoice] = useState<{ key: string; mode: SessionMode } | null>(null);
  const chosenMode: SessionMode =
    modeChoice && modeChoice.key === selectedKey ? modeChoice.mode : defaultMode(practiceEnabled, strictEnabled);
  const chosenModeEnabled = chosenMode === 'strict' ? strictEnabled : practiceEnabled;
  const preflightReady = preflight?.ready ?? false;
  // A scenario whose commands need the sandbox can't start where the sandbox can't run. The server refuses it too.
  const sandboxBlocked =
    versionInfo?.sandbox?.state === 'unavailable' && activeProfileBrief?.review?.why === 'sandbox';

  return (
    <div className="min-h-screen grid grid-cols-1 lg:h-screen lg:overflow-hidden lg:grid-cols-[400px_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]">
      {/* Left Paper Column: Catalog + Git Add */}
      <aside className="flex min-h-0 flex-col border-b lg:border-b-0 lg:border-r border-[var(--line)] bg-[var(--surface)]">
        <header className="flex items-center justify-between gap-2 px-5 py-4 border-b border-[var(--line)]">
          <button
            type="button"
            onClick={onOpenStory}
            title="The story behind Urumi"
            aria-label="Urumi: read the story behind the name"
            className="rounded cursor-pointer"
          >
            <UrumiMark size={26} withWordmark className="text-[var(--ink)]" />
          </button>
          <div className="flex items-center gap-1.5">
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setHistoryOpen(true)}
              title="Attempt History"
              aria-label="Open Attempt History"
            >
              <History className="w-4 h-4" />
              <span className="hidden sm:inline">History</span>
            </Button>
            {versionInfo && (
              <button
                type="button"
                onClick={onOpenAbout}
                className="rounded px-2 py-0.5 text-xs font-mono-tabular border border-[var(--line)] bg-[var(--well)] text-[var(--ink2)] hover:text-[var(--ink)] hover:border-[var(--line2)] cursor-pointer"
                title="About Urumi"
              >
                v{versionInfo.version.replace(/^v/, '')}
              </button>
            )}
            <ThemeMenu />
            <FullscreenButton />
          </div>
        </header>

        <SandboxStatusBanner status={versionInfo?.sandbox} />

        <div className="px-4 pt-3 pb-2 border-b border-[var(--line)] flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setLibraryTab('installed')}
            className={`flex-1 rounded-md px-3 py-1.5 text-xs font-medium border transition-colors cursor-pointer ${
              libraryTab === 'installed'
                ? 'bg-[var(--fill)] text-[var(--onfill)] border-[var(--fill)]'
                : 'bg-[var(--well)] text-[var(--ink2)] border-[var(--line)] hover:text-[var(--ink)]'
            }`}
          >
            Installed ({visiblePacks.length})
          </button>
          <button
            type="button"
            onClick={() => setLibraryTab('catalog')}
            className={`flex-1 rounded-md px-3 py-1.5 text-xs font-medium border transition-colors cursor-pointer ${
              libraryTab === 'catalog'
                ? 'bg-[var(--fill)] text-[var(--onfill)] border-[var(--fill)]'
                : 'bg-[var(--well)] text-[var(--ink2)] border-[var(--line)] hover:text-[var(--ink)]'
            }`}
          >
            Catalog ({catalogEntries.length})
          </button>
        </div>

        {libraryTab === 'catalog' ? (
          <div className="flex-1 overflow-y-auto p-4 space-y-4">
            <form onSubmit={handleSubscribeCatalog} className="space-y-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-[var(--ink2)]">
                  Subscribe to a catalog
                </span>
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={catalogBusy || catalogs.length === 0}
                  onClick={() => void handleSyncCatalogs()}
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${catalogBusy ? 'animate-spin' : ''}`} />
                  Sync catalog
                </Button>
              </div>
              <div className="flex gap-2">
                <Input
                  value={catalogURL}
                  onChange={(e) => setCatalogURL(e.target.value)}
                  placeholder="https://example.org/catalog.json"
                  aria-label="Catalog index URL"
                />
                <Button type="submit" variant="primary" size="md" disabled={catalogBusy || !catalogURL.trim()}>
                  Add
                </Button>
              </div>
              {catalogError && (
                <p className="text-xs text-[var(--fail)]" role="alert">
                  {catalogError}
                </p>
              )}
            </form>

            {catalogs.length > 0 && (
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink3)]">
                  Subscribed catalogs
                </div>
                <div className="space-y-1.5">
                  {catalogs.map((cat) => (
                    <div
                      key={cat.url}
                      className="flex items-center justify-between gap-2 rounded border border-[var(--line)] bg-[var(--ground)] px-3 py-2 text-xs"
                    >
                      <div className="min-w-0">
                        <div className="font-medium text-[var(--ink)] truncate">{cat.name}</div>
                        <div className="font-mono-tabular text-[11px] text-[var(--ink3)] truncate">
                          {cat.pending ? 'Not downloaded yet' : `${cat.packCount} packs`} · {cat.url}
                        </div>
                        {cat.syncError && (
                          <div className="mt-1 flex items-center gap-2 text-[11px] text-[var(--flag)]">
                            <span className="truncate" title={cat.syncError}>
                              {cat.pending ? "Couldn't download it. Are you offline?" : "Couldn't update it. Showing the last download."}
                            </span>
                            <button
                              type="button"
                              onClick={() => void handleSyncCatalogs()}
                              disabled={catalogBusy}
                              className="shrink-0 font-medium underline underline-offset-2 hover:text-[var(--ink)] cursor-pointer disabled:cursor-default disabled:opacity-60"
                            >
                              Retry
                            </button>
                          </div>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => void handleRemoveCatalog(cat.url)}
                        title="Remove catalog subscription"
                        className="text-[var(--ink3)] hover:text-[var(--fail)] p-1 cursor-pointer"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            )}

            <div className="space-y-2">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink3)]">
                Available packs
              </div>
              {catalogEntries.length === 0 ? (
                <p className="text-xs text-[var(--ink2)]">
                  Add a catalog's address above, or add a pack from Git below.
                </p>
              ) : (
                <CatalogPacks
                  entries={catalogEntries}
                  platform={versionInfo?.platform}
                  installingId={installingCatalogId}
                  onInstall={(entry) => void handleInstallCatalogPack(entry)}
                />
              )}
            </div>
          </div>
        ) : (
          <>
        <div className="p-4 space-y-3 border-b border-[var(--line)]">
          <div className="relative">
            <Search className="w-4 h-4 text-[var(--ink3)] absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search by name, topic or driver"
              className="pl-9"
              aria-label="Search scenarios"
            />
          </div>
          {tracks.length > 1 && (
            <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto">
              {tracks.map((track) => {
                const active = track === selectedTrack;
                return (
                  <button
                    key={track}
                    type="button"
                    onClick={() => setSelectedTrack(track)}
                    className={`rounded-full px-2.5 py-0.5 text-xs font-medium border transition-colors cursor-pointer ${
                      active
                        ? 'bg-[var(--fill)] text-[var(--onfill)] border-[var(--fill)]'
                        : 'bg-[var(--well)] text-[var(--ink2)] border-[var(--line)] hover:text-[var(--ink)]'
                    }`}
                  >
                    {track}
                  </button>
                );
              })}
            </div>
          )}
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--line)] max-lg:max-h-[60vh]">
          {!loading && (
            <Collections
              collections={collections}
              selectedKey={selectedKey}
              onOpenStep={setSelectedId}
              matchKeys={matchKeys}
              hiddenKeys={hiddenKeys}
            />
          )}
          {loading ? (
            <div className="p-6 text-sm text-[var(--ink2)]">Finding scenarios...</div>
          ) : filteredPacks.length === 0 ? (
            <div className="p-6 text-sm text-[var(--ink2)]">
              {visiblePacks.length === 0 && hiddenPacks.length > 0 ? (
                <>All installed scenarios are hidden. Open Hidden below to show them again.</>
              ) : (
                <>
                  No scenarios match your filter. Add a pack below or place one inside{' '}
                  <code className="font-mono-tabular text-xs">packs/</code>.
                </>
              )}
            </div>
          ) : (
            looseScenarios.map((pack) => {
              const isSelected = selectedKey === keyOfScenario(pack);
              const defaultReview = pack.profiles[pack.defaultProfile]?.review;
              const drvName =
                pack.profiles[pack.defaultProfile]?.driver ??
                Object.values(pack.profiles)[0]?.driver ??
                'exec';
              return (
                <button
                  key={keyOfScenario(pack)}
                  type="button"
                  onClick={() => setSelectedId(keyOfScenario(pack))}
                  aria-pressed={isSelected}
                  className={`w-full text-left px-5 py-4 transition-colors cursor-pointer ${
                    isSelected
                      ? 'bg-[var(--fill)] text-[var(--onfill)]'
                      : 'bg-[var(--surface)] text-[var(--ink)] hover:bg-[var(--well)]'
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span
                      className={`text-xs font-medium uppercase tracking-wider ${
                        isSelected ? 'text-[var(--onfill)]/85' : 'text-[var(--ink3)]'
                      }`}
                    >
                      {pack.tags?.[0] || pack.difficulty || 'Scenario'}
                    </span>
                    <span
                      className={`text-xs font-mono-tabular ${
                        isSelected ? 'text-[var(--onfill)]/85' : 'text-[var(--ink3)]'
                      }`}
                    >
                      {pack.settings.duration} • {drvName}
                    </span>
                  </div>
                  <div className="mt-1 font-display text-base font-semibold leading-snug">
                    {pack.title}
                  </div>
                  <div
                    className={`mt-1 flex items-center justify-between text-xs ${
                      isSelected ? 'text-[var(--onfill)]/80' : 'text-[var(--ink2)]'
                    }`}
                  >
                    <span>
                      {pack.questionCount} questions • Pass {pack.settings.passingScore}%
                    </span>
                    <span className="flex items-center gap-2">
                      {pack.lockedReason && (
                        <span className="inline-flex items-center gap-1" title={pack.lockedReason}>
                          <Lock className="w-3 h-3" aria-hidden />
                          Locked
                        </span>
                      )}
                      {pack.difficulty && <span className="capitalize">{pack.difficulty}</span>}
                      {defaultReview && <ContainmentMark state={defaultReview.state} selected={isSelected} />}
                    </span>
                  </div>
                </button>
              );
            })
          )}
          {!loading && hiddenPacks.length > 0 && (
            <section aria-label="Hidden scenarios" className="bg-[var(--ground)]">
              <button
                type="button"
                onClick={() => setHiddenSectionOpen((v) => !v)}
                aria-expanded={hiddenSectionOpen}
                className="w-full flex items-center justify-between gap-2 px-4 py-3 text-xs font-medium text-[var(--ink2)] hover:text-[var(--ink)] hover:bg-[var(--well)] transition-colors cursor-pointer"
              >
                <span className="inline-flex items-center gap-1.5">
                  <EyeOff className="w-3.5 h-3.5 text-[var(--ink3)]" aria-hidden />
                  <span>Hidden ({hiddenPacks.length})</span>
                </span>
                <ChevronDown
                  className={`w-4 h-4 text-[var(--ink3)] transition-transform ${hiddenSectionOpen ? 'rotate-180' : ''}`}
                  aria-hidden
                />
              </button>
              {hiddenSectionOpen && (
                <div className="px-4 pb-3 space-y-2">
                  {hiddenByPack.map((group) => (
                    <div
                      key={group.packId}
                      className="rounded-lg border border-[var(--line)] bg-[var(--surface)] overflow-hidden"
                    >
                      <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-[var(--line)] bg-[var(--well)]/60">
                        <span className="text-xs font-medium text-[var(--ink)] truncate">
                          {group.packTitle}
                        </span>
                        {group.packHidden && (
                          <button
                            type="button"
                            disabled={packManageBusy}
                            onClick={() => void handleSetVisibility(group.packId, false)}
                            className="shrink-0 text-xs font-medium text-[var(--accent)] hover:underline cursor-pointer disabled:opacity-60"
                          >
                            Show pack
                          </button>
                        )}
                      </div>
                      <ul className="divide-y divide-[var(--line)]">
                        {group.scenarios.map((scenario) => {
                          const key = keyOfScenario(scenario);
                          const isSelected = selectedKey === key;
                          return (
                            <li
                              key={key}
                              className={`flex items-center justify-between gap-2 px-3 py-2 text-xs ${
                                isSelected ? 'bg-[var(--well)]' : ''
                              }`}
                            >
                              <button
                                type="button"
                                onClick={() => setSelectedId(key)}
                                className="min-w-0 flex-1 text-left text-[var(--ink)] hover:underline truncate cursor-pointer"
                              >
                                {scenario.title}
                              </button>
                              {!group.packHidden && (
                                <button
                                  type="button"
                                  disabled={packManageBusy}
                                  onClick={() => void handleSetVisibility(group.packId, false, scenario.id)}
                                  className="shrink-0 text-[var(--accent)] hover:underline cursor-pointer disabled:opacity-60"
                                >
                                  Show
                                </button>
                              )}
                            </li>
                          );
                        })}
                      </ul>
                    </div>
                  ))}
                </div>
              )}
            </section>
          )}
          {!loading && (
            <PackProblems
              problems={packProblems}
              onRemove={removePackById}
              onUpdate={async (id) => {
                await updatePackById(id);
              }}
            />
          )}
        </div>
          </>
        )}

        {/* Inline Add a Pack from Git Form */}
        <form onSubmit={handleInstall} className="p-4 border-t border-[var(--line)] bg-[var(--ground)] space-y-2">
          <div className="flex items-center gap-1.5 text-xs font-medium text-[var(--ink2)]">
            <GitBranch className="w-3.5 h-3.5" />
            <span>Add a pack from Git or local path</span>
          </div>
          <div className="flex gap-2">
            <Input
              value={gitSource}
              onChange={(e) => setGitSource(e.target.value)}
              placeholder="https://github.com/org/my-pack.git#v1.0.0"
              aria-label="Pack Git URL or directory path"
            />
            <Button type="submit" variant="primary" size="md" disabled={installing || !gitSource.trim()}>
              {installing ? 'Adding...' : 'Add'}
            </Button>
          </div>
          {installError && (
            <p className="text-xs text-[var(--fail)]" role="alert">
              {installError}
            </p>
          )}
        </form>
      </aside>

      {/* Right column: the scenario on a brand band, then its details on the page */}
      <main className="min-h-0 overflow-y-auto bg-[var(--ground)]">
        <section
          data-surface="hero"
          aria-label="Selected scenario"
          className="bg-[var(--hero)] text-on-hero px-6 py-8 lg:p-10"
        >
          <div className="empty:hidden mb-6 max-w-4xl mx-auto space-y-3">
            {onContinueSession && onSubmitRunning && onStopRunning && (
              <RunningSessionsNotice
                sessions={sessions}
                titleOf={titleOfSession}
                onContinue={onContinueSession}
                onSubmit={onSubmitRunning}
                onStop={onStopRunning}
              />
            )}
            <InterruptedSessionsNotice
              sessions={sessions}
              titleOf={titleOfSession}
              onSubmit={onSubmitInterrupted}
              onRemoveLab={onStopLab}
            />
          </div>
          {!selectedPack ? (
            <div className="max-w-xl mx-auto py-20 text-center space-y-3">
              <h1 className="font-display text-2xl font-semibold">No scenario selected</h1>
              <p className="text-sm text-on-hero/80">
                Select a scenario, or add a pack from Git or a folder on your computer.
              </p>
            </div>
          ) : (
            <div className="max-w-4xl mx-auto">
              {/* Hero Header + Points by Topic */}
              <div className="grid grid-cols-1 xl:grid-cols-[1fr_280px] gap-8 items-start">
                <div className="space-y-5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      {selectedPack.tags?.[0] && <Badge tone="navy">{selectedPack.tags[0]}</Badge>}
                      {selectedPack.hidden && <Badge tone="navy">Hidden</Badge>}
                      <span className="text-xs font-mono-tabular text-on-hero/75">
                        v{selectedPack.version}
                      </span>
                      {selectedPack.authors && selectedPack.authors.length > 0 && (
                        <span className="text-xs text-on-hero/80">
                          by {selectedPack.authors.map((a) => a.name).join(', ')}
                        </span>
                      )}
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      {selectedPack.packHidden ? (
                        <Button
                          variant="hero-outline"
                          size="sm"
                          disabled={packManageBusy}
                          onClick={() => void handleSetVisibility(selectedPackGroupId, false)}
                        >
                          <Eye className="w-3.5 h-3.5" />
                          Show pack
                        </Button>
                      ) : packScenarios.length > 1 ? (
                        <>
                          <Button
                            variant="hero-outline"
                            size="sm"
                            disabled={packManageBusy}
                            onClick={() =>
                              void handleSetVisibility(selectedPackGroupId, !selectedPack.hidden, selectedPack.id)
                            }
                          >
                            {selectedPack.hidden ? <Eye className="w-3.5 h-3.5" /> : <EyeOff className="w-3.5 h-3.5" />}
                            {selectedPack.hidden ? 'Show scenario' : 'Hide scenario'}
                          </Button>
                          <Button
                            variant="hero-outline"
                            size="sm"
                            disabled={packManageBusy}
                            onClick={() => void handleSetVisibility(selectedPackGroupId, true)}
                          >
                            <EyeOff className="w-3.5 h-3.5" />
                            Hide pack
                          </Button>
                        </>
                      ) : (
                        <Button
                          variant="hero-outline"
                          size="sm"
                          disabled={packManageBusy}
                          onClick={() => void handleSetVisibility(selectedPackGroupId, !selectedPack.hidden)}
                        >
                          {selectedPack.hidden ? <Eye className="w-3.5 h-3.5" /> : <EyeOff className="w-3.5 h-3.5" />}
                          {selectedPack.hidden ? 'Show in Library' : 'Hide'}
                        </Button>
                      )}
                      {selectedPack.sourceType === 'git' && (
                        <>
                          <Button
                            variant="hero-outline"
                            size="sm"
                            disabled={packManageBusy}
                            onClick={() => void handleUpdatePack()}
                          >
                            <RefreshCw className={`w-3.5 h-3.5 ${packManageBusy ? 'animate-spin' : ''}`} />
                            Update
                          </Button>
                          <Button
                            variant="hero-outline"
                            size="sm"
                            disabled={packManageBusy}
                            onClick={() => void handleRemovePack()}
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                            Remove
                          </Button>
                        </>
                      )}
                    </div>
                  </div>
                  {packManageError && (
                    <p className="text-xs text-[var(--herofail)]" role="alert">
                      {packManageError}
                    </p>
                  )}

                  <div>
                    <h1 className="font-display text-3xl lg:text-4xl font-semibold tracking-tight leading-tight">
                      {selectedPack.title}
                    </h1>
                    {selectedPack.summary && (
                      <p className="mt-3 text-sm lg:text-base text-on-hero/85 leading-relaxed max-w-2xl">
                        {selectedPack.summary}
                      </p>
                    )}
                  </div>

                  {/* Key metrics */}
                  <dl className="grid grid-cols-3 gap-4 border-y border-on-hero/20 py-4">
                    <div>
                      <dt className="text-xs uppercase tracking-wider text-on-hero/65">Time</dt>
                      <dd className="mt-1 font-mono-tabular text-lg font-semibold">
                        {selectedPack.settings.duration}
                      </dd>
                    </div>
                    <div>
                      <dt className="text-xs uppercase tracking-wider text-on-hero/65">To pass</dt>
                      <dd className="mt-1 font-mono-tabular text-lg font-semibold">
                        {selectedPack.settings.passingScore}%
                      </dd>
                    </div>
                    <div>
                      <dt className="text-xs uppercase tracking-wider text-on-hero/65">Cost</dt>
                      <dd className="mt-1 text-sm font-medium">
                        {activeProfileBrief?.driver === 'terraform'
                          ? 'Cloud billable'
                          : '$0 local'}
                      </dd>
                    </div>
                  </dl>

                  {/* Profile Selector */}
                  {Object.keys(selectedPack.profiles).length > 1 && (
                    <div className="space-y-2">
                      <div className="text-xs uppercase tracking-wider text-on-hero/70">
                        Infrastructure profile
                      </div>
                      <div className="flex flex-wrap gap-2">
                        {Object.entries(selectedPack.profiles).map(([name, brief]) => {
                          const active = name === selectedProfile;
                          return (
                            <button
                              key={name}
                              type="button"
                              onClick={() => setChosenProfile(name)}
                              className={`rounded-md px-3 py-1.5 text-xs font-mono-tabular border transition-colors cursor-pointer ${
                                active
                                  ? 'bg-on-hero text-[var(--hero)] border-on-hero font-semibold'
                                  : 'bg-on-hero/10 text-on-hero border-on-hero/25 hover:bg-on-hero/20'
                              }`}
                            >
                              {name} ({brief.driver})
                            </button>
                          );
                        })}
                      </div>
                    </div>
                  )}

                  {activeProfileBrief?.costWarning && (
                    <div className="flex items-start gap-2 rounded-md bg-[var(--heroflagt)] border border-[var(--herowarn)]/60 px-3.5 py-2.5 text-xs text-[var(--heroflag)]">
                      <AlertTriangle className="w-4 h-4 shrink-0 text-[var(--herowarn)] mt-0.5" />
                      <span>{activeProfileBrief.costWarning}</span>
                    </div>
                  )}

                  {activeProfileBrief?.review && <HostAccessPanel review={activeProfileBrief.review} />}

                  {sandboxBlocked && <SandboxUnavailableNotice reason={versionInfo?.sandbox?.reason} />}

                  <KeptLabsNotice
                    sessions={sessions}
                    titleOf={titleOfSession}
                    onStopLab={onStopLab}
                  />

                  {/* Mode and Start */}
                  <div className="space-y-3 pt-1">
                    <ModeSwitch
                      value={chosenMode}
                      onChange={(mode) => selectedPack && setModeChoice({ key: selectedKey, mode })}
                      practiceEnabled={practiceEnabled}
                      strictEnabled={strictEnabled}
                      disabled={launchingMode !== null}
                    />
                    <div>
                      <Button
                        variant="hero-invert"
                        size="lg"
                        disabled={
                          !chosenModeEnabled ||
                          !preflightReady ||
                          sandboxBlocked ||
                          !!selectedPack.lockedReason ||
                          launchingMode !== null
                        }
                        onClick={() => void handleStart(chosenMode)}
                      >
                        <Play className="w-4 h-4 fill-current" />
                        {launchingMode !== null ? 'Starting...' : 'Start'}
                      </Button>
                    </div>
                    {selectedPack.lockedReason && (
                      <p className="flex items-center gap-1.5 text-xs text-on-hero/85">
                        <Lock className="w-3.5 h-3.5 shrink-0" aria-hidden />
                        <span>Locked. {selectedPack.lockedReason}</span>
                      </p>
                    )}
                    {launchError && (
                      <p className="text-xs text-[var(--herofail2)]" role="alert">
                        {launchError}
                      </p>
                    )}
                  </div>
                </div>

                {/* Points by Topic + Legend */}
                <div className="flex flex-col items-center rounded-lg border border-on-hero/20 bg-on-hero/5 p-5">
                  <BladeGauge
                    className="w-52 h-auto"
                    layers={domainLayers}
                    maxTotal={totalDomainPoints}
                    passLine={(selectedPack.settings.passingScore / 100) * totalDomainPoints}
                    passLabel={`Pass ${selectedPack.settings.passingScore}%`}
                  />
                  <ul className="mt-4 w-full space-y-1.5 text-xs">
                    {domainLayers.map((layer) => (
                      <li key={layer.id} className="flex items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-2 truncate">
                          <span
                            className="w-2.5 h-2.5 rounded-xs shrink-0"
                            style={{ background: layer.color }}
                          />
                          <span className="truncate text-on-hero/90">{layer.label}</span>
                        </span>
                        <span className="font-mono-tabular text-on-hero/75 shrink-0">
                          {Math.round(layer.value)} pts
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              </div>
            </div>
          )}
        </section>

        {selectedPack && (
          <div className="box-content max-w-4xl mx-auto space-y-8 px-6 py-8 lg:px-10">
            {(packScenarios.length > 1 || packHiddenCount > 0) && (
              <section
                aria-label="In this pack"
                className="rounded-lg border border-[var(--line)] bg-[var(--surface)] p-5 space-y-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h2 className="font-display text-lg font-semibold">
                      In this pack{selectedPack.packTitle ? `: ${selectedPack.packTitle}` : ''}
                    </h2>
                    <p className="text-xs text-[var(--ink2)]">
                      {packScenarios.length} {packScenarios.length === 1 ? 'scenario' : 'scenarios'}
                      {packHiddenCount > 0 && ` • ${packHiddenCount} hidden from Library`}
                    </p>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={packManageBusy}
                    onClick={() => void handleSetVisibility(selectedPackGroupId, !selectedPack.packHidden)}
                  >
                    {selectedPack.packHidden ? <Eye className="w-3.5 h-3.5" /> : <EyeOff className="w-3.5 h-3.5" />}
                    {selectedPack.packHidden ? 'Show pack' : 'Hide pack'}
                  </Button>
                </div>
                <ul className="divide-y divide-[var(--line)] rounded-md border border-[var(--line)] overflow-hidden">
                  {packScenarios.map((scenario) => {
                    const key = keyOfScenario(scenario);
                    const isCurrent = key === selectedKey;
                    return (
                      <li
                        key={key}
                        className={`flex items-center justify-between gap-3 px-3.5 py-2.5 text-sm ${
                          isCurrent ? 'bg-[var(--well)]' : 'bg-[var(--surface)]'
                        }`}
                      >
                        <button
                          type="button"
                          onClick={() => setSelectedId(key)}
                          className="min-w-0 flex-1 text-left flex items-center gap-2 cursor-pointer"
                        >
                          <span className={`truncate ${isCurrent ? 'font-semibold text-[var(--ink)]' : 'text-[var(--ink)] hover:underline'}`}>
                            {scenario.title}
                          </span>
                          {scenario.hidden && (
                            <span className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium border border-[var(--line)] bg-[var(--ground)] text-[var(--ink2)]">
                              Hidden
                            </span>
                          )}
                        </button>
                        {!selectedPack.packHidden && (
                          <button
                            type="button"
                            disabled={packManageBusy}
                            onClick={() => void handleSetVisibility(selectedPackGroupId, !scenario.hidden, scenario.id)}
                            className="shrink-0 inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-medium text-[var(--ink2)] hover:text-[var(--ink)] hover:bg-[var(--ground)] transition-colors cursor-pointer disabled:opacity-60"
                          >
                            {scenario.hidden ? <Eye className="w-3.5 h-3.5" /> : <EyeOff className="w-3.5 h-3.5" />}
                            {scenario.hidden ? 'Show' : 'Hide'}
                          </button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              </section>
            )}
            {/* Your Machine Pre-Flight Panel */}
            <section className="rounded-lg border border-[var(--line)] bg-[var(--surface)] p-5 space-y-4">
              <div className="flex items-center justify-between gap-3">
                <div>
                  <h2 className="font-display text-lg font-semibold">Your machine</h2>
                  <p className="text-xs text-[var(--ink2)]">
                    Pre-flight checks for profile{' '}
                    <code className="font-mono-tabular">{selectedProfile || 'default'}</code>
                  </p>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={preflightLoading}
                  onClick={() => selectedPack && void runPreflight(selectedPack, selectedProfile)}
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${preflightLoading ? 'animate-spin' : ''}`} />
                  Re-check
                </Button>
              </div>

              {preflightError ? (
                <p className="text-xs text-[var(--fail)]">{preflightError}</p>
              ) : !preflight ? (
                <p className="text-xs text-[var(--ink2)]">Running pre-flight checks...</p>
              ) : (
                <ul className="space-y-3">
                  {preflight.checks.map((chk) => (
                    <li
                      key={chk.name}
                      className="rounded-md border border-[var(--line)] bg-[var(--ground)] px-3.5 py-2.5 space-y-2"
                    >
                      <div className="flex items-start justify-between gap-3">
                        <div className="flex items-start gap-2.5">
                          {chk.ok && chk.download ? (
                            <Download className="w-4 h-4 text-[var(--accent)] shrink-0 mt-0.5" />
                          ) : chk.ok && chk.warning ? (
                            <AlertTriangle className="w-4 h-4 text-[var(--flag)] shrink-0 mt-0.5" />
                          ) : chk.ok ? (
                            <CheckCircle2 className="w-4 h-4 text-[var(--pass)] shrink-0 mt-0.5" />
                          ) : (
                            <XCircle className="w-4 h-4 text-[var(--fail)] shrink-0 mt-0.5" />
                          )}
                          <div>
                            <div className="font-mono-tabular text-xs font-semibold">
                              {chk.name}
                            </div>
                            {chk.message && (
                              <div className="text-xs text-[var(--ink2)] mt-0.5">{chk.message}</div>
                            )}
                          </div>
                        </div>
                        <span
                          className={`text-[11px] font-medium px-2 py-0.5 rounded ${
                            !chk.ok
                              ? 'bg-[var(--failt)] text-[var(--fail)]'
                              : chk.download
                                ? 'bg-[var(--tint)] text-[var(--accent)]'
                                : chk.warning
                                ? 'bg-[var(--flagt)] text-[var(--flag)]'
                                : 'bg-[var(--passt)] text-[var(--pass)]'
                          }`}
                        >
                          {!chk.ok
                            ? 'Blocked'
                            : chk.download
                              ? 'Downloads at Start'
                              : chk.warning
                                ? 'Warning'
                                : 'Ready'}
                        </span>
                      </div>

                      {(!chk.ok || chk.warning) && chk.fixHint && <FixHint hint={chk.fixHint} />}
                    </li>
                  ))}
                </ul>
              )}
            </section>

            {/* Rules + Attempts Two-Column Footer */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-6">
              <section className="rounded-lg border border-[var(--line)] bg-[var(--surface)] p-5 space-y-3">
                <h2 className="font-display text-lg font-semibold">Rules</h2>
                {selectedPack.rules && selectedPack.rules.length > 0 ? (
                  <ul className="space-y-2 text-sm text-[var(--ink2)] list-disc pl-4">
                    {selectedPack.rules.map((rule, idx) => (
                      <li key={idx}>{rule}</li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-sm text-[var(--ink2)]">
                    Complete all practical tasks before submitting or letting the clock expire.
                  </p>
                )}

                {selectedPack.references && selectedPack.references.length > 0 && (
                  <div className="pt-2 border-t border-[var(--line)] space-y-1.5">
                    <div className="text-xs uppercase tracking-wider text-[var(--ink3)]">
                      References
                    </div>
                    {selectedPack.references.map((ref) =>
                      isSafeHttpHref(ref.url) ? (
                        <a
                          key={ref.url}
                          href={ref.url.trim()}
                          target="_blank"
                          rel="noreferrer"
                          className="flex items-center gap-1.5 text-xs text-[var(--accent)] hover:underline"
                        >
                          <ExternalLink className="w-3 h-3" />
                          {ref.title}
                        </a>
                      ) : (
                        <span
                          key={`${ref.title}:${ref.url}`}
                          className="flex items-center gap-1.5 text-xs text-[var(--ink2)]"
                        >
                          {ref.title} ({ref.url})
                        </span>
                      ),
                    )}
                  </div>
                )}
              </section>

              <section className="rounded-lg border border-[var(--line)] bg-[var(--surface)] p-5 space-y-3">
                <div className="flex items-center justify-between">
                  <h2 className="font-display text-lg font-semibold">Your attempts</h2>
                  <span className="text-xs font-mono-tabular text-[var(--ink2)]">
                    {packAttempts.length} recorded
                  </span>
                </div>

                {packAttempts.length === 0 ? (
                  <p className="text-sm text-[var(--ink2)]">
                    No prior attempts recorded on this machine yet.
                  </p>
                ) : (
                  <div className="space-y-3">
                    {/* Sparklines against passing threshold */}
                    <div className="relative h-24 rounded bg-[var(--well)] border border-[var(--line)] px-3 pt-3 pb-2 flex items-end gap-2">
                      <div
                        className="absolute inset-x-0 border-t border-dashed border-[var(--flag)]"
                        style={{
                          bottom: `${Math.min(100, Math.max(0, selectedPack.settings.passingScore))}%`,
                        }}
                      />
                      {packAttempts.map((sess) => {
                        const pct = sess.report?.percentage ?? (sess.state === 'completed' ? 100 : 15);
                        const passed = sess.report?.passed ?? sess.state === 'completed';
                        return (
                          <div
                            key={sess.id}
                            title={`${sess.mode} • ${sess.state} • ${Math.round(pct)}%`}
                            className="flex-1 flex flex-col items-center justify-end h-full relative z-10"
                          >
                            <div
                              className={`w-full max-w-6 rounded-t transition-all ${
                                sess.report
                                  ? sess.report.incomplete
                                    ? 'bg-[var(--flag)]'
                                    : passed
                                      ? 'bg-[var(--pass)]'
                                      : 'bg-[var(--fail)]'
                                  : 'bg-[var(--accent)]/70'
                              }`}
                              style={{ height: `${Math.max(10, Math.min(100, pct))}%` }}
                            />
                          </div>
                        );
                      })}
                    </div>
                    <div className="text-xs text-[var(--ink2)] font-mono-tabular flex justify-between">
                      <span>Latest: {packAttempts[packAttempts.length - 1]?.state}</span>
                      <span>Pass line: {selectedPack.settings.passingScore}%</span>
                    </div>
                    <ul className="divide-y divide-[var(--line)] border-t border-[var(--line)] pt-1">
                      {[...packAttempts]
                        .reverse()
                        .slice(0, 4)
                        .map((sess) => {
                          const hasReport = Boolean(sess.report);
                          const pct = sess.report ? Math.round(sess.report.percentage) : null;
                          return (
                            <li
                              key={sess.id}
                              className="py-2 flex items-center justify-between gap-2 text-xs"
                            >
                              <div className="min-w-0">
                                <span className="capitalize font-medium text-[var(--ink)]">
                                  {sess.mode}
                                </span>{' '}
                                <span className="text-[var(--ink3)] font-mono-tabular">
                                  · {new Date(sess.createdAt).toLocaleDateString()}
                                </span>
                              </div>
                              <div className="flex flex-wrap items-center justify-end gap-2">
                                {sess.state === 'kept' && (
                                  <StopLabButton
                                    sessionId={sess.id}
                                    onStopLab={onStopLab}
                                    variant="secondary"
                                  />
                                )}
                                {hasReport ? (
                                  <button
                                    type="button"
                                    onClick={() => onViewReport(sess.id)}
                                    className="inline-flex items-center gap-1.5 rounded bg-[var(--well)] hover:bg-[var(--line)] px-2 py-0.5 font-mono-tabular text-[var(--ink)] cursor-pointer"
                                  >
                                    <span
                                      className={
                                        sess.report?.incomplete
                                          ? 'text-[var(--flag)]'
                                          : sess.report?.passed
                                            ? 'text-[var(--pass)]'
                                            : 'text-[var(--fail)]'
                                      }
                                    >
                                      {pct}%
                                    </span>
                                    <span className="text-[var(--ink2)]">
                                      {sess.report?.incomplete ? 'Incomplete' : 'Report'}
                                    </span>
                                  </button>
                                ) : (
                                  <span className="font-mono-tabular text-[var(--ink3)] capitalize">
                                    {sess.state}
                                  </span>
                                )}
                              </div>
                            </li>
                          );
                        })}
                    </ul>
                  </div>
                )}
              </section>
            </div>
          </div>
        )}
      </main>

      {/* Attempt History Slide-over Drawer */}
      {historyOpen && (
        <div
          className="fixed inset-0 z-50 flex justify-end bg-[var(--shade)]/55"
          role="dialog"
          aria-modal="true"
          aria-label="Attempt History"
        >
          <div className="w-full max-w-md h-full bg-[var(--surface)] border-l border-[var(--line)] flex flex-col shadow-xl">
            <div className="flex items-center justify-between px-5 py-4 border-b border-[var(--line)]">
              <div className="flex items-center gap-2">
                <History className="w-4 h-4 text-[var(--accent)]" />
                <h2 className="font-display text-lg font-semibold text-[var(--ink)]">
                  Attempt History
                </h2>
              </div>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setHistoryOpen(false)}
                aria-label="Close Attempt History"
              >
                <X className="w-4 h-4" />
              </Button>
            </div>
            <div className="flex-1 overflow-y-auto divide-y divide-[var(--line)]">
              {historyError && (
                <p role="alert" className="px-5 py-2 text-xs text-[var(--fail)]">
                  {historyError}
                </p>
              )}
              {sessions.length === 0 ? (
                <div className="p-6 text-sm text-[var(--ink2)]">
                  No attempts yet. Start a scenario to begin.
                </div>
              ) : (
                [...sessions]
                  .sort((a, b) => (b.createdAt ?? '').localeCompare(a.createdAt ?? ''))
                  .map((sess) => {
                    const packTitle = titleOfSession(sess);
                    return (
                      <div key={sess.id} className="px-5 py-4 space-y-2">
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="font-medium text-sm text-[var(--ink)] truncate">
                              {packTitle}
                            </div>
                            <div className="text-xs font-mono-tabular text-[var(--ink3)]">
                              {sess.mode} · {sess.profile} ·{' '}
                              {new Date(sess.createdAt).toLocaleString()}
                            </div>
                          </div>
                          {sess.report ? (
                            <Badge
                              tone={
                                sess.report.incomplete
                                  ? 'warn'
                                  : sess.report.passed
                                    ? 'pass'
                                    : 'fail'
                              }
                            >
                              {sess.report.incomplete
                                ? 'Incomplete'
                                : sess.report.passed
                                  ? 'Pass'
                                  : 'Fail'}{' '}
                              · {Math.round(sess.report.percentage)}%
                            </Badge>
                          ) : (
                            <Badge tone="neutral">{sess.state}</Badge>
                          )}
                        </div>
                        {sess.report && (
                          <div className="flex items-center justify-between text-xs">
                            <span className="font-mono-tabular text-[var(--ink2)]">
                              {sess.report.score} / {sess.report.maxScore} pts
                            </span>
                            <Button
                              variant="secondary"
                              size="sm"
                              onClick={() => {
                                setHistoryOpen(false);
                                onViewReport(sess.id);
                              }}
                            >
                              View Score Report
                            </Button>
                          </div>
                        )}
                        {['completed', 'abandoned', 'failed'].includes(sess.state) && (
                          <button
                            type="button"
                            aria-label={`Delete attempt at ${packTitle}`}
                            onClick={() => void handleDeleteAttempt(sess)}
                            className="inline-flex items-center gap-1 text-xs text-[var(--ink3)] hover:text-[var(--fail)] cursor-pointer"
                          >
                            <Trash2 className="w-3 h-3" />
                            Delete
                          </button>
                        )}
                      </div>
                    );
                  })
              )}
            </div>
          </div>
        </div>
      )}
      {confirmDialog}
      {foundPacks && (
        <FoundPacksDialog
          found={foundPacks}
          onAdded={async (firstId) => {
            setGitSource('');
            await Promise.all([onPacksChanged(firstId), loadCatalogs()]);
            // The ID is the pack's: select its first scenario.
            setSelectedId(`${firstId}/`);
            setLibraryTab('installed');
          }}
          onClose={() => setFoundPacks(null)}
        />
      )}
    </div>
  );
}
