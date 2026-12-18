import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react';
import {
  BookOpen,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  FilePlus,
  Folder,
  FolderOpen,
  FolderPlus,
  Globe,
  PanelLeftClose,
  PanelLeftOpen,
  RefreshCw,
  RotateCw,
  Save,
  X,
} from 'lucide-react';
import { APIError, apiClient } from '../../api/client';
import type { FileEntry, TargetEndpoint } from '../../api/types';
import { MarkdownView } from '../workbench/MarkdownView';
import {
  getEditorTargets,
  selectDefaultEditorTarget,
} from '../workbench/targetSelection';
import { detectMonacoLanguage } from './languageDetect';
import { MonacoCodeEditor, type CursorPosition } from './MonacoCodeEditor';

/** What a lab page in a web tab may do. Everything a console needs, but not navigating the Urumi page. */
export const WEB_TAB_SANDBOX =
  'allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-modals allow-downloads';

interface OpenFileTab {
  key: string;
  targetId: string;
  path: string;
  name: string;
  content: string;
  savedContent: string;
  language: string;
  saving?: boolean;
  readOnly?: boolean;
}

interface OpenWebTab {
  key: string;
  targetId: string;
  urlKey?: string;
  label: string;
  iframeUrl: string;
  displayUrl: string;
  popOutUrl: string;
  reloadSeq: number;
  loading: boolean;
  error: string | null;
}

export interface EditorWorkspaceProps {
  sessionId: string;
  targets: TargetEndpoint[];
  topologyMarkdown?: string;
  /** The Lab Brief's folder in the pack, for its pictures. */
  topologyDir?: string;
  openFileRequest?: { targetId: string; path: string; seq: number } | null;
  openWebRequest?: { targetId: string; urlKey?: string; label?: string; seq: number } | null;
  layoutControls?: ReactNode;
}

function tabKey(targetId: string, path: string): string {
  return `${targetId}\0${path}`;
}

export function EditorWorkspace({
  sessionId,
  targets,
  topologyMarkdown,
  topologyDir,
  openFileRequest,
  openWebRequest,
  layoutControls,
}: EditorWorkspaceProps) {
  const editorTargets = useMemo(() => getEditorTargets(targets), [targets]);
  const defaultEditorTarget = useMemo(
    () => selectDefaultEditorTarget(targets),
    [targets],
  );

  const [selectedTargetId, setSelectedTargetId] = useState<string>(
    () => defaultEditorTarget?.id ?? '',
  );
  const [treeOpen, setTreeOpen] = useState(true);
  const [entriesByDir, setEntriesByDir] = useState<Record<string, FileEntry[]>>({});
  const [expandedDirs, setExpandedDirs] = useState<Record<string, boolean>>({});
  const [treeLoading, setTreeLoading] = useState(false);
  const [treeError, setTreeError] = useState<string | null>(null);
  const [changedHostKey, setChangedHostKey] = useState<string | null>(null);

  const [creatingKind, setCreatingKind] = useState<'file' | 'folder' | null>(null);
  const [newItemPath, setNewItemPath] = useState('');
  const [createConflictPath, setCreateConflictPath] = useState<string | null>(null);

  const [openTabs, setOpenTabs] = useState<OpenFileTab[]>([]);
  const [webTabs, setWebTabs] = useState<OpenWebTab[]>([]);
  const [activeTabKey, setActiveTabKey] = useState<string>('brief');
  const [cursor, setCursor] = useState<CursorPosition>({ line: 1, column: 1 });
  const [editorError, setEditorError] = useState<string | null>(null);

  useEffect(() => {
    if (editorTargets.length === 0) {
      if (selectedTargetId !== '') {
        setSelectedTargetId('');
      }
      return;
    }
    if (!editorTargets.some((t) => t.id === selectedTargetId)) {
      setSelectedTargetId(defaultEditorTarget?.id ?? editorTargets[0].id);
    }
  }, [editorTargets, defaultEditorTarget, selectedTargetId]);

  const loadDirectory = useCallback(
    async (targetId: string, dirPath: string) => {
      if (!targetId) return;
      setTreeLoading(true);
      setTreeError(null);
      setChangedHostKey(null);
      try {
        const res = await apiClient.fsList(sessionId, targetId, dirPath);
        const sorted = [...(res.entries ?? [])].sort((a, b) => {
          if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
          return a.name.localeCompare(b.name);
        });
        setEntriesByDir((prev) => ({ ...prev, [tabKey(targetId, dirPath)]: sorted }));
      } catch (err) {
        setTreeError(err instanceof Error ? err.message : 'Unable to list files');
        setChangedHostKey((err instanceof APIError && err.hostKeyFingerprint) || null);
      } finally {
        setTreeLoading(false);
      }
    },
    [sessionId],
  );

  useEffect(() => {
    if (selectedTargetId) {
      void loadDirectory(selectedTargetId, '.');
    }
  }, [selectedTargetId, loadDirectory]);

  const trustHostKey = async () => {
    if (!changedHostKey) return;
    try {
      await apiClient.trustHostKey(sessionId, selectedTargetId, changedHostKey);
      await loadDirectory(selectedTargetId, '.');
    } catch (err) {
      setTreeError(err instanceof Error ? err.message : 'Unable to trust the new key');
    }
  };

  const openFile = useCallback(
    async (targetId: string, rawPath: string) => {
      const cleanPath = rawPath.replace(/^\.\//, '');
      const key = tabKey(targetId, cleanPath);
      const existing = openTabs.find((t) => t.key === key);
      if (existing) {
        setActiveTabKey(key);
        setEditorError(null);
        return;
      }

      setEditorError(null);
      try {
        const res = await apiClient.fsRead(sessionId, targetId, cleanPath);
        const name = cleanPath.split('/').pop() || cleanPath;
        const tab: OpenFileTab = {
          key,
          targetId,
          path: cleanPath,
          name,
          content: res.content,
          savedContent: res.content,
          language: detectMonacoLanguage(cleanPath),
          readOnly: res.binary,
        };
        setOpenTabs((prev) => {
          if (prev.some((t) => t.key === key)) return prev;
          return [...prev, tab];
        });
        setActiveTabKey(key);
      } catch (err) {
        setEditorError(
          err instanceof Error ? `Open ${cleanPath}: ${err.message}` : `Unable to read ${cleanPath}`,
        );
      }
    },
    [openTabs, sessionId],
  );

  useEffect(() => {
    if (!openFileRequest?.path) return;
    const tid = openFileRequest.targetId || selectedTargetId;
    if (tid && editorTargets.some((t) => t.id === tid)) {
      setSelectedTargetId(tid);
      void openFile(tid, openFileRequest.path);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openFileRequest?.seq]);

  const webTabReqSeq = useRef<Record<string, number>>({});

  const fetchWebTabBootstrap = useCallback(
    async (wKey: string, tid: string, urlKey?: string) => {
      const reqId = (webTabReqSeq.current[wKey] ?? 0) + 1;
      webTabReqSeq.current[wKey] = reqId;

      setWebTabs((prev) =>
        prev.map((w) => (w.key === wKey ? { ...w, loading: true, error: null } : w)),
      );

      try {
        const res = await apiClient.openWebTab(sessionId, tid, urlKey);
        if (webTabReqSeq.current[wKey] !== reqId) return;
        setWebTabs((prev) =>
          prev.map((w) =>
            w.key === wKey
              ? {
                  ...w,
                  iframeUrl: res.url,
                  displayUrl: res.displayUrl,
                  popOutUrl: res.displayUrl,
                  loading: false,
                  error: null,
                  reloadSeq: w.reloadSeq + 1,
                }
              : w,
          ),
        );
      } catch (err) {
        if (webTabReqSeq.current[wKey] !== reqId) return;
        const msg = err instanceof Error ? err.message : 'Failed to start target web proxy';
        setWebTabs((prev) =>
          prev.map((w) =>
            w.key === wKey ? { ...w, loading: false, error: msg } : w,
          ),
        );
      }
    },
    [sessionId],
  );

  useEffect(() => {
    if (!openWebRequest?.targetId) return;
    const tid = openWebRequest.targetId;
    const keyPart = openWebRequest.urlKey ?? 'default';
    const wKey = `web\0${tid}\0${keyPart}`;
    const targetMeta = targets.find((t) => t.id === tid);
    const label = openWebRequest.label ?? `${targetMeta?.label ?? tid} Web`;

    const existing = webTabs.find((w) => w.key === wKey);
    if (!existing) {
      setWebTabs((prev) => {
        if (prev.some((w) => w.key === wKey)) return prev;
        return [
          ...prev,
          {
            key: wKey,
            targetId: tid,
            urlKey: openWebRequest.urlKey,
            label,
            iframeUrl: '',
            displayUrl: '',
            popOutUrl: '',
            reloadSeq: 0,
            loading: true,
            error: null,
          },
        ];
      });
      setActiveTabKey(wKey);
      void fetchWebTabBootstrap(wKey, tid, openWebRequest.urlKey);
      return;
    }

    setActiveTabKey(wKey);
    if (existing.error) {
      void fetchWebTabBootstrap(wKey, tid, openWebRequest.urlKey);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openWebRequest?.seq]);

  const saveActiveTab = useCallback(
    async (keyToSave?: string) => {
      const targetKey = keyToSave ?? activeTabKey;
      const tab = openTabs.find((t) => t.key === targetKey);
      if (!tab || tab.readOnly) return;

      setOpenTabs((prev) =>
        prev.map((t) => (t.key === tab.key ? { ...t, saving: true } : t)),
      );
      setEditorError(null);
      try {
        await apiClient.fsWrite(sessionId, tab.targetId, tab.path, tab.content);
        setOpenTabs((prev) =>
          prev.map((t) =>
            t.key === tab.key ? { ...t, savedContent: tab.content, saving: false } : t,
          ),
        );
        void loadDirectory(tab.targetId, '.');
      } catch (err) {
        setOpenTabs((prev) =>
          prev.map((t) => (t.key === tab.key ? { ...t, saving: false } : t)),
        );
        setEditorError(err instanceof Error ? err.message : 'Failed to save file');
      }
    },
    [activeTabKey, loadDirectory, openTabs, sessionId],
  );

  const handleToggleDir = (dirPath: string) => {
    const key = tabKey(selectedTargetId, dirPath);
    const nextExpanded = !expandedDirs[key];
    setExpandedDirs((prev) => ({ ...prev, [key]: nextExpanded }));
    if (nextExpanded && !entriesByDir[key]) {
      void loadDirectory(selectedTargetId, dirPath);
    }
  };

  const handleCreateItem = async (e: FormEvent) => {
    e.preventDefault();
    const clean = newItemPath.trim().replace(/^\/+/, '');
    if (!clean || !selectedTargetId) return;

    setCreateConflictPath(null);
    setTreeError(null);
    try {
      if (creatingKind === 'folder') {
        await apiClient.fsMkdir(sessionId, selectedTargetId, clean);
      } else {
        await apiClient.fsWrite(sessionId, selectedTargetId, clean, '', {
          createOnly: true,
        });
      }
      setCreatingKind(null);
      setNewItemPath('');
      await loadDirectory(selectedTargetId, '.');
      if (creatingKind === 'file') {
        void openFile(selectedTargetId, clean);
      }
    } catch (err) {
      if (
        creatingKind === 'file' &&
        err instanceof APIError &&
        err.status === 409
      ) {
        setCreateConflictPath(clean);
        return;
      }
      setTreeError(err instanceof Error ? err.message : 'Create failed');
    }
  };

  const handleOpenExistingConflict = () => {
    if (!createConflictPath || !selectedTargetId) return;
    const target = selectedTargetId;
    const existingPath = createConflictPath;
    setCreatingKind(null);
    setNewItemPath('');
    setCreateConflictPath(null);
    void openFile(target, existingPath);
  };

  const closeTab = (key: string) => {
    setOpenTabs((prev) => prev.filter((t) => t.key !== key));
    setWebTabs((prev) => prev.filter((w) => w.key !== key));
    if (activeTabKey === key) {
      const remainingFile = openTabs.filter((t) => t.key !== key);
      const remainingWeb = webTabs.filter((w) => w.key !== key);
      setActiveTabKey(
        remainingFile[remainingFile.length - 1]?.key ??
          remainingWeb[remainingWeb.length - 1]?.key ??
          'brief',
      );
    }
  };

  const activeTab = openTabs.find((t) => t.key === activeTabKey) ?? null;
  const activeWebTab = webTabs.find((w) => w.key === activeTabKey) ?? null;
  const dirtyPaths = useMemo(() => {
    const set = new Set<string>();
    for (const t of openTabs) {
      if (t.content !== t.savedContent) {
        set.add(t.key);
      }
    }
    return set;
  }, [openTabs]);

  const renderTreeEntries = (dirPath: string, depth: number): ReactNode => {
    const entries = entriesByDir[tabKey(selectedTargetId, dirPath)] ?? [];
    if (entries.length === 0 && depth === 0 && !treeLoading) {
      return (
        <div className="px-3 py-2 text-[11px] text-[var(--ink3)]">Directory empty</div>
      );
    }
    return entries.map((entry) => {
      const entryKey = tabKey(selectedTargetId, entry.path);
      const isExpanded = expandedDirs[entryKey] ?? false;
      const isSelected = activeTabKey === entryKey;
      const isDirty = dirtyPaths.has(entryKey);

      if (entry.isDir) {
        return (
          <div key={entry.path}>
            <button
              type="button"
              onClick={() => handleToggleDir(entry.path)}
              style={{ paddingLeft: `${10 + depth * 12}px` }}
              className="w-full flex items-center gap-1.5 pr-2 py-1 text-left text-xs text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] cursor-pointer"
            >
              {isExpanded ? (
                <ChevronDown className="w-3.5 h-3.5 shrink-0" />
              ) : (
                <ChevronRight className="w-3.5 h-3.5 shrink-0" />
              )}
              {isExpanded ? (
                <FolderOpen className="w-3.5 h-3.5 shrink-0 text-[var(--accent)]" />
              ) : (
                <Folder className="w-3.5 h-3.5 shrink-0 text-[var(--ink3)]" />
              )}
              <span className="truncate font-mono-tabular">{entry.name}</span>
            </button>
            {isExpanded && renderTreeEntries(entry.path, depth + 1)}
          </div>
        );
      }

      return (
        <button
          key={entry.path}
          type="button"
          onClick={() => void openFile(selectedTargetId, entry.path)}
          style={{ paddingLeft: `${26 + depth * 12}px` }}
          className={`w-full flex items-center justify-between gap-1.5 pr-2.5 py-1 text-left text-xs transition-colors cursor-pointer ${
            isSelected
              ? 'bg-[var(--tint)] text-[var(--accent)] font-medium'
              : 'text-[var(--ink)] hover:bg-[var(--well)]'
          }`}
        >
          <span className="inline-flex items-center gap-1.5 min-w-0">
            <FileCode2 className="w-3.5 h-3.5 shrink-0 text-[var(--ink3)]" />
            <span className="truncate font-mono-tabular">{entry.name}</span>
          </span>
          {isDirty && (
            <span
              aria-label="Unsaved changes"
              className="w-2 h-2 rounded-full bg-[var(--flagf)] shrink-0"
            />
          )}
        </button>
      );
    });
  };

  return (
    <div className="h-full flex flex-col overflow-hidden bg-[var(--surface)] text-[var(--ink)]">
      {/* Top Tab Strip + Tree Toggle + Workspace Layout Controls */}
      <div className="h-10 shrink-0 flex items-center justify-between gap-2 px-2 border-b border-[var(--line)] bg-[var(--ground)]">
        <div className="flex items-center gap-1 min-w-0 overflow-x-auto">
          <button
            type="button"
            onClick={() => setTreeOpen((o) => !o)}
            title={treeOpen ? 'Hide file explorer' : 'Show file explorer'}
            aria-label="Toggle file explorer"
            className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] cursor-pointer shrink-0"
          >
            {treeOpen ? (
              <PanelLeftClose className="w-4 h-4" />
            ) : (
              <PanelLeftOpen className="w-4 h-4" />
            )}
          </button>

          {/* Fixed Lab Brief Tab */}
          <button
            type="button"
            onClick={() => setActiveTabKey('brief')}
            className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium border shrink-0 cursor-pointer ${
              activeTabKey === 'brief'
                ? 'bg-[var(--surface)] text-[var(--ink)] border-[var(--line)]'
                : 'bg-transparent text-[var(--ink2)] border-transparent hover:bg-[var(--well)]'
            }`}
          >
            <BookOpen className="w-3.5 h-3.5 text-[var(--accent)]" />
            <span>Lab Brief</span>
          </button>

          {/* Open File Tabs */}
          {openTabs.map((tab) => {
            const isActive = tab.key === activeTabKey;
            const isDirty = tab.content !== tab.savedContent;
            return (
              <div
                key={tab.key}
                className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-mono-tabular border shrink-0 ${
                  isActive
                    ? 'bg-[var(--surface)] text-[var(--ink)] border-[var(--fill)]/50'
                    : 'bg-transparent text-[var(--ink2)] border-transparent hover:bg-[var(--well)]'
                }`}
              >
                <button
                  type="button"
                  onClick={() => setActiveTabKey(tab.key)}
                  className="inline-flex items-center gap-1.5 cursor-pointer"
                >
                  <FileCode2 className="w-3.5 h-3.5 text-[var(--ink3)]" />
                  <span className="max-w-[140px] truncate">{tab.name}</span>
                  {isDirty && (
                    <span
                      aria-label="Unsaved"
                      className="w-2 h-2 rounded-full bg-[var(--flagf)]"
                    />
                  )}
                </button>
                <button
                  type="button"
                  aria-label={`Close ${tab.name}`}
                  onClick={() => closeTab(tab.key)}
                  className="rounded p-0.5 hover:bg-[var(--well)] cursor-pointer"
                >
                  <X className="w-3 h-3" />
                </button>
              </div>
            );
          })}

          {/* Proxied Web Tabs */}
          {webTabs.map((wtab) => {
            const isActive = wtab.key === activeTabKey;
            return (
              <div
                key={wtab.key}
                className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium border shrink-0 ${
                  isActive
                    ? 'bg-[var(--surface)] text-[var(--ink)] border-[var(--fill)]/50'
                    : 'bg-transparent text-[var(--ink2)] border-transparent hover:bg-[var(--well)]'
                }`}
              >
                <button
                  type="button"
                  onClick={() => setActiveTabKey(wtab.key)}
                  className="inline-flex items-center gap-1.5 cursor-pointer"
                >
                  <Globe className="w-3.5 h-3.5 text-[var(--tmark)]" />
                  <span className="max-w-[160px] truncate">{wtab.label}</span>
                </button>
                <button
                  type="button"
                  aria-label={`Close ${wtab.label}`}
                  onClick={() => closeTab(wtab.key)}
                  className="rounded p-0.5 hover:bg-[var(--well)] cursor-pointer"
                >
                  <X className="w-3 h-3" />
                </button>
              </div>
            );
          })}
        </div>

        {layoutControls && <div className="shrink-0">{layoutControls}</div>}
      </div>

      {/* Main Editor Body: Optional Tree Sidebar + Active Surface */}
      <div className="flex-1 min-h-0 flex">
        {treeOpen && (
          <aside className="w-56 shrink-0 border-r border-[var(--line)] bg-[var(--ground)] flex flex-col overflow-hidden">
            <div className="flex items-center justify-between gap-1 px-2.5 py-2 border-b border-[var(--line)]">
              {editorTargets.length > 1 ? (
                <select
                  aria-label="Target filesystem host"
                  value={selectedTargetId}
                  onChange={(e) => {
                    setSelectedTargetId(e.target.value);
                    setCreateConflictPath(null);
                  }}
                  className="min-w-0 flex-1 rounded border border-[var(--line)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] font-mono-tabular"
                >
                  {editorTargets.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.label}
                    </option>
                  ))}
                </select>
              ) : (
                <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink2)] truncate">
                  {editorTargets[0] ? `Files (${editorTargets[0].label})` : 'Files'}
                </span>
              )}

              <div className="flex items-center gap-0.5 shrink-0">
                <button
                  type="button"
                  title="New file"
                  disabled={!selectedTargetId}
                  onClick={() => {
                    setCreatingKind('file');
                    setNewItemPath('');
                    setCreateConflictPath(null);
                  }}
                  className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] disabled:opacity-40 cursor-pointer"
                >
                  <FilePlus className="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="New folder"
                  disabled={!selectedTargetId}
                  onClick={() => {
                    setCreatingKind('folder');
                    setNewItemPath('');
                    setCreateConflictPath(null);
                  }}
                  className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] disabled:opacity-40 cursor-pointer"
                >
                  <FolderPlus className="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="Refresh files"
                  disabled={!selectedTargetId}
                  onClick={() => selectedTargetId && void loadDirectory(selectedTargetId, '.')}
                  className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] disabled:opacity-40 cursor-pointer"
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${treeLoading ? 'animate-spin' : ''}`} />
                </button>
              </div>
            </div>

            {creatingKind && (
              <form
                onSubmit={(e) => void handleCreateItem(e)}
                className="p-2 border-b border-[var(--line)] bg-[var(--surface)] space-y-1.5"
              >
                <input
                  autoFocus
                  value={newItemPath}
                  onChange={(e) => {
                    setNewItemPath(e.target.value);
                    setCreateConflictPath(null);
                  }}
                  placeholder={creatingKind === 'file' ? 'main.tf' : 'modules/vpc'}
                  className="w-full rounded border border-[var(--line)] bg-[var(--ground)] px-2 py-1 text-xs font-mono-tabular"
                />
                {createConflictPath && (
                  <div
                    role="alert"
                    className="rounded border border-[var(--fail)]/30 bg-[var(--failt)] px-2 py-1.5 text-[11px] text-[var(--fail)] space-y-1"
                  >
                    <div>File already exists</div>
                    <button
                      type="button"
                      onClick={handleOpenExistingConflict}
                      className="font-medium underline cursor-pointer"
                    >
                      Open existing file
                    </button>
                  </div>
                )}
                <div className="flex justify-end gap-1">
                  <button
                    type="button"
                    onClick={() => {
                      setCreatingKind(null);
                      setCreateConflictPath(null);
                    }}
                    className="px-2 py-0.5 text-[11px] text-[var(--ink2)] hover:underline cursor-pointer"
                  >
                    Cancel
                  </button>
                  <button
                    type="submit"
                    className="rounded bg-[var(--fill)] px-2 py-0.5 text-[11px] text-[var(--onfill)] cursor-pointer"
                  >
                    Create
                  </button>
                </div>
              </form>
            )}

            {treeError && (
              <div className="px-2.5 py-1.5 text-[11px] text-[var(--fail)] bg-[var(--failt)]">
                {treeError}
                {changedHostKey && (
                  <button
                    type="button"
                    onClick={() => void trustHostKey()}
                    className="block mt-1 font-medium underline cursor-pointer"
                  >
                    Trust the new key
                  </button>
                )}
              </div>
            )}

            <div className="flex-1 overflow-y-auto py-1">
              {selectedTargetId ? (
                renderTreeEntries('.', 0)
              ) : (
                <div className="px-3 py-2 text-[11px] text-[var(--ink3)]">
                  No editor target available
                </div>
              )}
            </div>
          </aside>
        )}

        <div className="flex-1 min-w-0 flex flex-col overflow-hidden">
          {editorError && (
            <div className="px-3 py-1.5 text-xs bg-[var(--failt)] text-[var(--fail)] border-b border-[var(--fail)]/30 flex items-center justify-between">
              <span>{editorError}</span>
              <button
                type="button"
                onClick={() => setEditorError(null)}
                className="underline cursor-pointer"
              >
                Dismiss
              </button>
            </div>
          )}

          {activeTab ? (
            <>
              {activeTab.readOnly && (
                <div
                  role="status"
                  className="px-3 py-1.5 text-xs bg-[var(--flagt)] text-[var(--flag)] border-b border-[var(--line)]"
                >
                  Read-only: this file is not UTF-8 text, so saving it here would damage it.
                </div>
              )}
              <div className="flex-1 min-h-0">
                <MonacoCodeEditor
                  path={activeTab.key}
                  value={activeTab.content}
                  language={activeTab.language}
                  readOnly={activeTab.readOnly}
                  onChange={(nextVal) =>
                    setOpenTabs((prev) =>
                      prev.map((t) =>
                        t.key === activeTab.key ? { ...t, content: nextVal } : t,
                      ),
                    )
                  }
                  onSave={() => void saveActiveTab(activeTab.key)}
                  onCursorChange={setCursor}
                />
              </div>
              <footer className="h-7 shrink-0 flex items-center justify-between px-3 border-t border-[var(--line)] bg-[var(--ground)] text-[11px] font-mono-tabular text-[var(--ink2)]">
                <div className="flex items-center gap-3 min-w-0">
                  <span className="truncate">{activeTab.path}</span>
                  <span className="shrink-0 whitespace-nowrap">
                    Ln {cursor.line}, Col {cursor.column}
                  </span>
                </div>
                <div className="flex items-center gap-3 shrink-0 whitespace-nowrap">
                  <span className="uppercase">{activeTab.language}</span>
                  <span>Spaces: 2</span>
                  <button
                    type="button"
                    onClick={() => void saveActiveTab(activeTab.key)}
                    disabled={activeTab.saving || activeTab.readOnly}
                    className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 cursor-pointer ${
                      activeTab.saving
                        ? 'text-[var(--accent)]'
                        : activeTab.content !== activeTab.savedContent
                          ? 'bg-[var(--flagt)] text-[var(--flag)] font-semibold'
                          : 'text-[var(--pass)]'
                    }`}
                  >
                    <Save className="w-3 h-3" />
                    {activeTab.readOnly
                      ? 'Read-only'
                      : activeTab.saving
                      ? 'Saving...'
                      : activeTab.content !== activeTab.savedContent
                        ? 'Unsaved (Ctrl+S)'
                        : 'Saved'}
                  </button>
                </div>
              </footer>
            </>
          ) : activeWebTab ? (
            <div className="flex-1 min-h-0 flex flex-col">
              <div className="h-9 shrink-0 flex items-center justify-between gap-2 px-3 border-b border-[var(--line)] bg-[var(--ground)] text-xs">
                <div className="flex items-center gap-2 min-w-0 font-mono-tabular text-[11px] text-[var(--ink2)]">
                  <Globe className="w-3.5 h-3.5 text-[var(--accent)] shrink-0" />
                  <span className="truncate">{activeWebTab.displayUrl || 'Starting local proxy...'}</span>
                </div>
                <div className="flex items-center gap-2 shrink-0">
                  <button
                    type="button"
                    disabled={activeWebTab.loading}
                    onClick={() =>
                      void fetchWebTabBootstrap(
                        activeWebTab.key,
                        activeWebTab.targetId,
                        activeWebTab.urlKey,
                      )
                    }
                    className="inline-flex items-center gap-1 rounded border border-[var(--line)] bg-[var(--surface)] px-2 py-0.5 text-[11px] text-[var(--ink)] hover:bg-[var(--well)] disabled:opacity-50 cursor-pointer"
                  >
                    <RotateCw className="w-3 h-3" />
                    Reload
                  </button>
                  {activeWebTab.popOutUrl ? (
                    <a
                      href={activeWebTab.popOutUrl}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 rounded border border-[var(--line)] bg-[var(--surface)] px-2 py-0.5 text-[11px] text-[var(--ink)] hover:bg-[var(--well)]"
                    >
                      Pop out
                      <ExternalLink className="w-3 h-3" />
                    </a>
                  ) : (
                    <span className="inline-flex items-center gap-1 rounded border border-[var(--line)] bg-[var(--surface)] px-2 py-0.5 text-[11px] text-[var(--ink2)] opacity-50">
                      Pop out
                      <ExternalLink className="w-3 h-3" />
                    </span>
                  )}
                </div>
              </div>
              {activeWebTab.error ? (
                <div className="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
                  <div role="alert" className="text-xs text-[var(--fail)] max-w-md">
                    {activeWebTab.error}
                  </div>
                  <button
                    type="button"
                    onClick={() =>
                      void fetchWebTabBootstrap(
                        activeWebTab.key,
                        activeWebTab.targetId,
                        activeWebTab.urlKey,
                      )
                    }
                    className="rounded border border-[var(--line)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--well)] cursor-pointer"
                  >
                    Retry
                  </button>
                </div>
              ) : activeWebTab.iframeUrl ? (
                <iframe
                  key={`${activeWebTab.key}:${activeWebTab.reloadSeq}`}
                  src={activeWebTab.iframeUrl}
                  title={activeWebTab.label}
                  referrerPolicy="no-referrer"
                  // Lab pages are untrusted. They keep their own origin (a different port), so consoles can sign
                  // in, but can't navigate this page: there is no allow-top-navigation.
                  sandbox={WEB_TAB_SANDBOX}
                  className="flex-1 w-full border-0 bg-white"
                />
              ) : (
                <div className="flex-1 flex items-center justify-center text-xs text-[var(--ink2)]">
                  Connecting to web target...
                </div>
              )}
            </div>
          ) : (
            <div
              role="region"
              aria-label="Lab Brief"
              tabIndex={0}
              className="flex-1 overflow-y-auto p-5 focus-visible:-outline-offset-2"
            >
              {topologyMarkdown ? (
                <MarkdownView content={topologyMarkdown} pictureDir={topologyDir} />
              ) : (
                <div className="text-sm text-[var(--ink2)] space-y-2">
                  <p>Select a file from the left TargetFS explorer or open a file link from a question.</p>
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
