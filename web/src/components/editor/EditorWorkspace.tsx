import { Suspense, lazy, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type DragEvent, type FormEvent, type KeyboardEvent, type ReactNode, type Ref } from 'react';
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
  Pencil,
  RefreshCw,
  RotateCw,
  Save,
  Trash2,
  X,
} from 'lucide-react';
import { APIError, apiClient } from '../../api/client';
import type { FileEntry, TargetEndpoint } from '../../api/types';
import { Button } from '../ui/Button';
import { Tooltip } from '../ui/Tooltip';
import { useChoose } from '../ui/useConfirm';
import { MarkdownView } from '../workbench/MarkdownView';
import {
  getEditorTargets,
  selectDefaultEditorTarget,
} from '../workbench/targetSelection';
import { detectMonacoLanguage } from './languageDetect';
import type { CursorPosition } from './MonacoCodeEditor';

// Load Monaco only when a file tab is opened.
const MonacoCodeEditor = lazy(() =>
  import('./MonacoCodeEditor').then((m) => ({ default: m.MonacoCodeEditor })),
);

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
  /** The version of the file that savedContent came from. */
  version?: string;
  /** Set when the file changed outside the editor while the tab has edits, or was deleted. */
  conflict?: 'changed' | 'deleted';
}

/** What the workbench can ask of the editor. */
export interface EditorHandle {
  /** Saves every file with edits. Returns false if one of them couldn't be saved. */
  saveAll: () => Promise<boolean>;
}

/** A tab whose text isn't what is in the lab. */
function isUnsaved(tab: OpenFileTab): boolean {
  return tab.content !== tab.savedContent;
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
  handle?: Ref<EditorHandle>;
  /** Called with the paths of the files that have unsaved edits, when they change. */
  onUnsavedChange?: (paths: string[]) => void;
}

// How long a dragged item hovers over a closed folder before the folder opens.
const DRAG_EXPAND_MS = 600;
// The folder a dragged item would move into.
const DROP_TARGET_CLASS = 'bg-[var(--tint)] outline outline-1 -outline-offset-1 outline-[var(--accent)]';

function tabKey(targetId: string, path: string): string {
  return `${targetId}\0${path}`;
}

/** How often the file tree checks for files changed outside the editor, such as in the terminal. */
export const TREE_POLL_MS = 2500;
/** Longest delay between background checks when nothing changes. */
export const TREE_POLL_MAX_MS = 30000;

function sortEntries(entries: FileEntry[]): FileEntry[] {
  return [...entries].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}

function sameEntries(a: FileEntry[] | undefined, b: FileEntry[]): boolean {
  if (!a || a.length !== b.length) return false;
  return a.every((e, i) => e.path === b[i].path && e.name === b[i].name && e.isDir === b[i].isDir);
}

function parentDir(path: string): string {
  const i = path.lastIndexOf('/');
  if (i < 0) return '';
  return i === 0 ? '/' : path.slice(0, i);
}

function joinPath(dir: string, name: string): string {
  if (!dir) return name;
  return dir.endsWith('/') ? `${dir}${name}` : `${dir}/${name}`;
}

function isSameOrInside(path: string, base: string): boolean {
  return path === base || path.startsWith(base.endsWith('/') ? base : `${base}/`);
}

/** The path as it reads from the top of the file tree, or the path as it is when it is outside the tree. */
function pathInTree(path: string, rootEntries: FileEntry[] | undefined): string {
  const topEntry = rootEntries?.find((e) => e.path.startsWith('/'));
  if (!topEntry) return path;
  const prefix = joinPath(parentDir(topEntry.path), '');
  return path.startsWith(prefix) ? path.slice(prefix.length) : path;
}

function errorText(err: unknown, fallback: string): string {
  return err instanceof Error ? err.message : fallback;
}

export function EditorWorkspace({
  sessionId,
  targets,
  topologyMarkdown,
  topologyDir,
  openFileRequest,
  openWebRequest,
  layoutControls,
  handle,
  onUnsavedChange,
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
  // The folder the new item goes into, or null for the top folder.
  const [creatingIn, setCreatingIn] = useState<string | null>(null);
  const [newItemPath, setNewItemPath] = useState('');
  const [createConflictPath, setCreateConflictPath] = useState<string | null>(null);

  const [renamingPath, setRenamingPath] = useState<string | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [renameError, setRenameError] = useState<string | null>(null);
  const [deletingPath, setDeletingPath] = useState<string | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [refreshSeq, setRefreshSeq] = useState(0);

  // Drag and drop moves a file or folder into another folder.
  const draggingRef = useRef<FileEntry | null>(null);
  const [dropDir, setDropDir] = useState<string | null>(null);
  const dragExpandTimer = useRef<{ dir: string; timer: number } | null>(null);

  const [openTabs, setTabsState] = useState<OpenFileTab[]>([]);
  // The tabs as they are now, for code that waited for the lab and can't use the ones it started with.
  const tabsRef = useRef<OpenFileTab[]>([]);
  const setOpenTabs = useCallback((next: OpenFileTab[] | ((prev: OpenFileTab[]) => OpenFileTab[])) => {
    tabsRef.current = typeof next === 'function' ? next(tabsRef.current) : next;
    setTabsState(tabsRef.current);
  }, []);
  const [chooseClose, closeDialog] = useChoose<'save' | 'discard'>();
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
        const sorted = sortEntries(res.entries ?? []);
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

  const expandedRef = useRef(expandedDirs);
  expandedRef.current = expandedDirs;
  const entriesRef = useRef(entriesByDir);
  entriesRef.current = entriesByDir;
  const pollInFlight = useRef(false);
  const resetTreePollRef = useRef<(() => void) | null>(null);

  // refreshTree lists the top folder and every open folder again. Files can change outside the
  // editor at any time, for example when the user runs mv or rm in the terminal. A silent refresh
  // is a background check: it shows no spinner and leaves error messages alone.
  const refreshTree = useCallback(
    async (targetId: string, silent = false): Promise<'changed' | 'unchanged' | 'skipped'> => {
      if (!targetId) return 'skipped';
      if (silent && pollInFlight.current) return 'skipped';
      if (silent) pollInFlight.current = true;
      if (!silent) {
        setTreeLoading(true);
        setTreeError(null);
        setChangedHostKey(null);
      }
      const prefix = `${targetId}\0`;
      const dirs = [
        '.',
        ...Object.keys(expandedRef.current)
          .filter((k) => k.startsWith(prefix) && expandedRef.current[k])
          .map((k) => k.slice(prefix.length))
          .filter((d) => d !== '.'),
      ];
      try {
        const results = await Promise.all(
          dirs.map(async (dir) => {
            try {
              const res = await apiClient.fsList(sessionId, targetId, dir);
              return { dir, entries: sortEntries(res.entries ?? []), err: null as unknown };
            } catch (err) {
              return { dir, entries: null, err };
            }
          }),
        );
        const gone = results
          .filter((r) => r.dir !== '.' && r.err instanceof APIError && r.err.status === 404)
          .map((r) => tabKey(targetId, r.dir));
        const changed =
          gone.length > 0 ||
          results.some((r) => r.entries && !sameEntries(entriesRef.current[tabKey(targetId, r.dir)], r.entries));
        setEntriesByDir((prev) => {
          let next = prev;
          for (const r of results) {
            const key = tabKey(targetId, r.dir);
            if (r.entries && !sameEntries(prev[key], r.entries)) {
              next = { ...next, [key]: r.entries };
            }
          }
          if (gone.length > 0) {
            next = { ...next };
            for (const key of gone) delete next[key];
          }
          return next;
        });
        if (gone.length > 0) {
          setExpandedDirs((prev) => {
            const next = { ...prev };
            for (const key of gone) delete next[key];
            return next;
          });
        }
        const rootErr = results[0].err;
        const subErr = results.find(
          (r) => r.dir !== '.' && r.err && !(r.err instanceof APIError && r.err.status === 404),
        )?.err;
        const shownErr = rootErr ?? subErr;
        if (!silent && shownErr) {
          setTreeError(errorText(shownErr, 'Unable to list files'));
          setChangedHostKey((rootErr instanceof APIError && rootErr.hostKeyFingerprint) || null);
        }
        return changed ? 'changed' : 'unchanged';
      } finally {
        if (silent) pollInFlight.current = false;
        else setTreeLoading(false);
      }
    },
    [sessionId],
  );

  // Keep the tree in step with the disk while it is on screen, slowing down when nothing changes
  // and stopping while the browser tab is hidden.
  useEffect(() => {
    if (!selectedTargetId || !treeOpen) return;
    let cancelled = false;
    let timer: number | undefined;
    let delay = TREE_POLL_MS;
    let inFlight = false;
    let resetPending = false;

    const clearTimer = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
    };

    const schedule = (ms: number) => {
      clearTimer();
      if (cancelled || document.visibilityState !== 'visible') return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void run();
      }, ms);
    };

    const run = async () => {
      if (cancelled || document.visibilityState !== 'visible') return;
      if (inFlight) {
        resetPending = true;
        return;
      }
      inFlight = true;
      resetPending = false;
      try {
        const outcome = await refreshTree(selectedTargetId, true);
        if (cancelled || document.visibilityState !== 'visible') return;
        if (outcome === 'skipped') {
          schedule(TREE_POLL_MS);
          return;
        }
        if (outcome === 'changed' || resetPending) {
          delay = TREE_POLL_MS;
          resetPending = false;
        } else {
          delay = Math.min(delay * 2, TREE_POLL_MAX_MS);
        }
        schedule(delay);
      } finally {
        inFlight = false;
      }
    };

    const wake = () => {
      clearTimer();
      if (document.visibilityState !== 'visible') return;
      delay = TREE_POLL_MS;
      void run();
    };

    resetTreePollRef.current = () => {
      delay = TREE_POLL_MS;
      if (inFlight) {
        resetPending = true;
        return;
      }
      schedule(TREE_POLL_MS);
    };

    if (document.visibilityState === 'visible') {
      schedule(TREE_POLL_MS);
    }
    window.addEventListener('focus', wake);
    document.addEventListener('visibilitychange', wake);
    return () => {
      cancelled = true;
      clearTimer();
      resetTreePollRef.current = null;
      window.removeEventListener('focus', wake);
      document.removeEventListener('visibilitychange', wake);
    };
  }, [selectedTargetId, treeOpen, refreshTree]);

  // A refresh asked for while handling an action runs after the state from that action is in place.
  useEffect(() => {
    if (refreshSeq > 0 && selectedTargetId) {
      resetTreePollRef.current?.();
      void refreshTree(selectedTargetId, true);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshSeq]);

  const trustHostKey = async () => {
    if (!changedHostKey) return;
    try {
      await apiClient.trustHostKey(sessionId, selectedTargetId, changedHostKey);
      await loadDirectory(selectedTargetId, '.');
    } catch (err) {
      setTreeError(err instanceof Error ? err.message : 'Unable to trust the new key');
    }
  };

  // treeRootOf returns the folder at the top of a target's tree, as an absolute path.
  const treeRootOf = useCallback(
    (targetId: string): string | null => {
      const rootEntries = entriesRef.current[tabKey(targetId, '.')];
      const absolute = rootEntries?.find((e) => e.path.startsWith('/'));
      if (absolute) return parentDir(absolute.path);
      const rootPath = editorTargets.find((t) => t.id === targetId)?.capabilities?.editor?.rootPath;
      return rootPath?.startsWith('/') ? rootPath : null;
    },
    [editorTargets],
  );

  // absolutePath makes paths comparable. Question links and New file open tabs by a path from the top
  // folder, but tree entries have absolute paths.
  const absolutePath = useCallback(
    (targetId: string, path: string): string => {
      const root = path.startsWith('/') ? null : treeRootOf(targetId);
      return root ? joinPath(root, path) : path;
    },
    [treeRootOf],
  );

  const openFile = useCallback(
    async (targetId: string, rawPath: string) => {
      const cleanPath = rawPath.replace(/^\.\//, '');
      const key = tabKey(targetId, cleanPath);
      // The file may be open already under the other form of its path.
      const findTab = () =>
        tabsRef.current.find(
          (t) =>
            t.targetId === targetId &&
            absolutePath(targetId, t.path) === absolutePath(targetId, cleanPath),
        );
      const existing = findTab();
      if (existing) {
        setActiveTabKey(existing.key); // which also checks whether the file changed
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
          version: res.version,
        };
        const openedMeanwhile = findTab();
        if (!openedMeanwhile) setOpenTabs((prev) => [...prev, tab]);
        setActiveTabKey(openedMeanwhile?.key ?? key);
      } catch (err) {
        setEditorError(
          err instanceof Error ? `Open ${cleanPath}: ${err.message}` : `Unable to read ${cleanPath}`,
        );
      }
    },
    [absolutePath, sessionId, setOpenTabs],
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

  // checkOpenFile looks whether something else, such as a command in the terminal, changed an open file. A tab without
  // edits then shows the new text. With edits, or if the file is gone, the person decides.
  const checkOpenFile = useCallback(
    async (key: string): Promise<boolean> => {
      const tab = tabsRef.current.find((t) => t.key === key);
      if (!tab?.version || tab.saving) return false;
      let conflict: OpenFileTab['conflict'];
      let fresh: { content: string; version?: string; readOnly?: boolean } | null = null;
      try {
        const res = await apiClient.fsRead(sessionId, tab.targetId, tab.path, tab.version);
        if (!res.unchanged && res.version !== tab.version) {
          fresh = { content: res.content, version: res.version, readOnly: res.binary };
        }
      } catch (err) {
        if (!(err instanceof APIError && err.status === 404)) return false;
        conflict = 'deleted';
      }
      setOpenTabs((prev) =>
        prev.map((t) => {
          // A save in the meantime makes this answer out of date.
          if (t.key !== key || t.saving || t.version !== tab.version) return t;
          if (fresh && (!isUnsaved(t) || t.content === fresh.content)) {
            return { ...t, ...fresh, savedContent: fresh.content, conflict: undefined };
          }
          const next = fresh ? 'changed' : conflict;
          return t.conflict === next ? t : { ...t, conflict: next };
        }),
      );
      return fresh !== null || conflict !== undefined;
    },
    [sessionId, setOpenTabs],
  );

  const isActiveFileTab = openTabs.some((t) => t.key === activeTabKey);

  useEffect(() => {
    if (!isActiveFileTab) return;
    let cancelled = false;
    let timer: number | undefined;
    let delay = TREE_POLL_MS;
    let inFlight = false;
    let resetPending = false;

    const clearTimer = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
    };

    const schedule = (ms: number) => {
      clearTimer();
      if (cancelled || document.visibilityState !== 'visible') return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void run();
      }, ms);
    };

    const run = async () => {
      if (cancelled || document.visibilityState !== 'visible') return;
      if (inFlight) {
        resetPending = true;
        return;
      }
      inFlight = true;
      resetPending = false;
      try {
        const changed = await checkOpenFile(activeTabKey);
        if (cancelled || document.visibilityState !== 'visible') return;
        if (changed || resetPending) {
          delay = TREE_POLL_MS;
          resetPending = false;
        } else {
          delay = Math.min(delay * 2, TREE_POLL_MAX_MS);
        }
        schedule(delay);
      } finally {
        inFlight = false;
      }
    };

    const wake = () => {
      clearTimer();
      if (document.visibilityState !== 'visible') return;
      delay = TREE_POLL_MS;
      void run();
    };

    if (document.visibilityState === 'visible') {
      void run();
    }
    window.addEventListener('focus', wake);
    document.addEventListener('visibilitychange', wake);
    return () => {
      cancelled = true;
      clearTimer();
      window.removeEventListener('focus', wake);
      document.removeEventListener('visibilitychange', wake);
    };
  }, [activeTabKey, isActiveFileTab, checkOpenFile]);

  const savesInProgress = useRef(new Map<string, Promise<boolean>>());

  // saveTab writes a tab to the lab, and returns whether that worked. It doesn't replace a change made outside the
  // editor, unless overwrite is set.
  const saveTab = useCallback(
    (key: string, overwrite = false): Promise<boolean> => {
      const write = async (): Promise<boolean> => {
        const tab = tabsRef.current.find((t) => t.key === key);
        if (!tab || tab.readOnly) return false;
        const update = (change: Partial<OpenFileTab>) =>
          setOpenTabs((prev) => prev.map((t) => (t.key === key ? { ...t, ...change } : t)));
        update({ saving: true });
        setEditorError(null);
        try {
          const res = await apiClient.fsWrite(
            sessionId,
            tab.targetId,
            tab.path,
            tab.content,
            overwrite ? undefined : { ifVersion: tab.version },
          );
          update({ savedContent: tab.content, version: res.version, saving: false, conflict: undefined });
          setRefreshSeq((n) => n + 1);
          return true;
        } catch (err) {
          update({ saving: false });
          if (err instanceof APIError && err.details.code === 'file_changed') {
            update({ conflict: 'changed' });
            await checkOpenFile(key); // it may be deleted, or have the same text
            const now = tabsRef.current.find((t) => t.key === key);
            return now !== undefined && !now.conflict && !isUnsaved(now);
          }
          setEditorError(`Save ${tab.path}: ${errorText(err, 'failed')}`);
          return false;
        }
      };
      // One save at a time for each file, so that a second one knows the version that the first one wrote.
      const previous = savesInProgress.current.get(key) ?? Promise.resolve(true);
      const save = previous.then(write);
      savesInProgress.current.set(key, save);
      return save;
    },
    [checkOpenFile, sessionId, setOpenTabs],
  );

  // reloadTab drops the edits and shows what is in the lab.
  const reloadTab = async (key: string) => {
    setOpenTabs((prev) => prev.map((t) => (t.key === key ? { ...t, content: t.savedContent } : t)));
    await checkOpenFile(key);
  };

  useImperativeHandle(
    handle,
    () => ({
      saveAll: async () => {
        const saved = await Promise.all(tabsRef.current.filter(isUnsaved).map((t) => saveTab(t.key)));
        const failed = tabsRef.current.find(isUnsaved);
        if (failed) setActiveTabKey(failed.key);
        return saved.every(Boolean);
      },
    }),
    [saveTab],
  );

  const unsavedPaths = openTabs.filter(isUnsaved).map((t) => t.path).join('\0');
  useEffect(() => {
    onUnsavedChange?.(unsavedPaths ? unsavedPaths.split('\0') : []);
  }, [unsavedPaths, onUnsavedChange]);

  const startCreate = (kind: 'file' | 'folder', dir: string | null = null) => {
    cancelRename();
    setDeletingPath(null);
    setCreatingKind(kind);
    setCreatingIn(dir);
    setNewItemPath('');
    setCreateConflictPath(null);
    // Open the folder, to show the form and then the new item in it.
    if (dir !== null && !expandedDirs[tabKey(selectedTargetId, dir)]) handleToggleDir(dir);
  };

  const cancelCreate = () => {
    setCreatingKind(null);
    setCreatingIn(null);
    setNewItemPath('');
    setCreateConflictPath(null);
  };

  // cancelCreateInside closes the form when its folder is closed, renamed or deleted.
  const cancelCreateInside = (base: string) => {
    if (creatingIn !== null && isSameOrInside(creatingIn, base)) cancelCreate();
  };

  const handleToggleDir = (dirPath: string) => {
    const key = tabKey(selectedTargetId, dirPath);
    const nextExpanded = !expandedDirs[key];
    setExpandedDirs((prev) => ({ ...prev, [key]: nextExpanded }));
    if (!nextExpanded) cancelCreateInside(dirPath);
    // Load the folder every time it opens: what is cached may be out of date.
    if (nextExpanded) {
      resetTreePollRef.current?.();
      void loadDirectory(selectedTargetId, dirPath);
    }
  };

  const treeRoot = treeRootOf(selectedTargetId);

  const tabIsUnder = (tab: OpenFileTab, base: string): string | null => {
    if (tab.targetId !== selectedTargetId) return null;
    const abs = absolutePath(tab.targetId, tab.path);
    return isSameOrInside(abs, base) ? abs : null;
  };

  // forgetTreeState drops what the tree knows about a folder that was renamed or deleted.
  const forgetTreeState = (base: string, movedTo?: string) => {
    cancelCreateInside(base);
    const prefix = `${selectedTargetId}\0`;
    const inside = (key: string) =>
      key.startsWith(prefix) && isSameOrInside(key.slice(prefix.length), base);
    setEntriesByDir((prev) =>
      Object.fromEntries(Object.entries(prev).filter(([k]) => !inside(k))),
    );
    setExpandedDirs((prev) => {
      const next: Record<string, boolean> = {};
      for (const [k, v] of Object.entries(prev)) {
        if (!inside(k)) {
          next[k] = v;
        } else if (movedTo !== undefined && v) {
          next[tabKey(selectedTargetId, movedTo + k.slice(prefix.length + base.length))] = true;
        }
      }
      return next;
    });
  };

  const startRename = (entry: FileEntry) => {
    cancelCreateInside(entry.path);
    setDeletingPath(null);
    setRenamingPath(entry.path);
    setRenameValue(entry.name);
    setRenameError(null);
  };

  const cancelRename = () => {
    setRenamingPath(null);
    setRenameError(null);
  };

  const submitRename = async (entry: FileEntry) => {
    const name = renameValue.trim();
    if (!name || name === entry.name) {
      cancelRename();
      return;
    }
    const to = joinPath(parentDir(entry.path), name);
    const err = await moveEntry(entry, to);
    if (err) {
      setRenameError(err === 'exists' ? `${name} already exists` : err);
      return;
    }
    cancelRename();
  };

  // moveTabs gives the open tabs as they are after a move: they follow the file, or the files in the
  // folder, to the new path. A tab that already had a new path is replaced, because its file is gone.
  const moveTabs = (entry: FileEntry, to: string) => {
    const moved = new Map<string, OpenFileTab>();
    const taken = new Set<string>();
    for (const tab of tabsRef.current) {
      const abs = tabIsUnder(tab, entry.path);
      if (abs === null) continue;
      const path = to + abs.slice(entry.path.length);
      taken.add(path);
      moved.set(tab.key, {
        ...tab,
        key: tabKey(tab.targetId, path),
        path,
        name: path.split('/').pop() || path,
        language: detectMonacoLanguage(path),
      });
    }
    const replaced = tabsRef.current.filter(
      (t) =>
        !moved.has(t.key) &&
        t.targetId === selectedTargetId &&
        taken.has(absolutePath(t.targetId, t.path)),
    );
    const tabs = tabsRef.current
      .filter((t) => !replaced.includes(t))
      .map((t) => moved.get(t.key) ?? t);
    return { tabs, moved, replaced };
  };

  // moveEntry renames or moves a file or folder, and open tabs follow it. It returns 'exists' when
  // something already has the new path, or an error message, or null when the move worked.
  const moveEntry = async (entry: FileEntry, to: string): Promise<string | null> => {
    const unsaved = moveTabs(entry, to).replaced.find(isUnsaved);
    if (unsaved) return `${unsaved.name} is open with unsaved edits. Save or close it first.`;
    try {
      await apiClient.fsRename(sessionId, selectedTargetId, entry.path, to);
    } catch (err) {
      return err instanceof APIError && err.status === 409
        ? 'exists'
        : errorText(err, entry.path === to ? 'Rename failed' : 'Move failed');
    }

    const { tabs, moved, replaced } = moveTabs(entry, to);
    if (moved.size > 0) {
      setOpenTabs(tabs);
      const oldPath = replaced.find((t) => t.key === activeTabKey);
      const next = oldPath
        ? tabKey(oldPath.targetId, absolutePath(oldPath.targetId, oldPath.path))
        : moved.get(activeTabKey)?.key;
      if (next) setActiveTabKey(next);
    }
    if (entry.isDir) forgetTreeState(entry.path, to);
    setRefreshSeq((n) => n + 1);
    return null;
  };

  // The folder at the top of the tree, as the path that a dropped entry is joined to.
  const rootDropDir = treeRoot ?? '';

  // canDropInto says whether the dragged entry can move into dir: not where it already is, and a
  // folder not into itself or a folder inside it.
  const canDropInto = (entry: FileEntry | null, dir: string): boolean => {
    if (!entry) return false;
    if (parentDir(entry.path) === dir) return false;
    if (entry.isDir && dir !== '' && isSameOrInside(dir, entry.path)) return false;
    return true;
  };

  const clearDragExpand = () => {
    if (dragExpandTimer.current) {
      window.clearTimeout(dragExpandTimer.current.timer);
      dragExpandTimer.current = null;
    }
  };

  const endDrag = () => {
    draggingRef.current = null;
    setDropDir(null);
    clearDragExpand();
  };

  // dropHandlers makes a row or the tree's empty space a place to drop into dir. Hovering over a
  // closed folder opens it, so that the user can reach folders inside it.
  const dropHandlers = (dir: string, closedFolder?: string) => ({
    onDragOver: (e: DragEvent) => {
      if (!canDropInto(draggingRef.current, dir)) return;
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = 'move';
      if (dropDir !== dir) setDropDir(dir);
      if (closedFolder && dragExpandTimer.current?.dir !== closedFolder) {
        clearDragExpand();
        dragExpandTimer.current = {
          dir: closedFolder,
          timer: window.setTimeout(() => {
            dragExpandTimer.current = null;
            const key = tabKey(selectedTargetId, closedFolder);
            if (!expandedRef.current[key]) handleToggleDir(closedFolder);
          }, DRAG_EXPAND_MS),
        };
      } else if (!closedFolder) {
        clearDragExpand();
      }
    },
    onDragLeave: (e: DragEvent) => {
      const next = e.relatedTarget as Node | null;
      if (next && e.currentTarget.contains(next)) return;
      if (dropDir === dir) setDropDir(null);
      if (closedFolder && dragExpandTimer.current?.dir === closedFolder) clearDragExpand();
    },
    onDrop: (e: DragEvent) => {
      const entry = draggingRef.current;
      endDrag();
      if (!entry || !canDropInto(entry, dir)) return;
      e.preventDefault();
      e.stopPropagation();
      void dropEntry(entry, dir);
    },
  });

  const dropEntry = async (entry: FileEntry, dir: string) => {
    setTreeError(null);
    const err = await moveEntry(entry, joinPath(dir, entry.name));
    if (err) {
      const where = dir === rootDropDir ? 'the top folder' : (dir.split('/').pop() || dir);
      setTreeError(
        err === 'exists'
          ? `Move ${entry.name}: ${where} already has an item named ${entry.name}`
          : `Move ${entry.name}: ${err}`,
      );
      return;
    }
    // Show where it went.
    if (dir !== rootDropDir) {
      const key = tabKey(selectedTargetId, dir);
      if (!expandedRef.current[key]) setExpandedDirs((prev) => ({ ...prev, [key]: true }));
    }
  };

  const dragSource = (entry: FileEntry) => ({
    draggable: true,
    onDragStart: (e: DragEvent) => {
      cancelRename();
      setDeletingPath(null);
      draggingRef.current = entry;
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('text/plain', entry.name);
    },
    onDragEnd: endDrag,
  });

  const confirmDelete = async (entry: FileEntry) => {
    setDeleteBusy(true);
    try {
      await apiClient.fsDelete(sessionId, selectedTargetId, entry.path);
    } catch (err) {
      // Something else, such as the terminal, may have deleted it first. That is what the user wanted.
      if (!(err instanceof APIError && err.status === 404)) {
        setTreeError(`Delete ${entry.name}: ${errorText(err, 'failed')}`);
        setDeleteBusy(false);
        setDeletingPath(null);
        return;
      }
    }
    setDeleteBusy(false);
    setDeletingPath(null);

    const closing = new Set(
      openTabs.filter((tab) => tabIsUnder(tab, entry.path) !== null).map((t) => t.key),
    );
    if (closing.size > 0) {
      const remaining = openTabs.filter((t) => !closing.has(t.key));
      setOpenTabs(remaining);
      if (closing.has(activeTabKey)) {
        setActiveTabKey(
          remaining[remaining.length - 1]?.key ?? webTabs[webTabs.length - 1]?.key ?? 'brief',
        );
      }
    }
    if (entry.isDir) forgetTreeState(entry.path);
    setRefreshSeq((n) => n + 1);
  };

  const handleCreateItem = async (e: FormEvent) => {
    e.preventDefault();
    const typed = newItemPath.trim().replace(/^\/+/, '');
    if (!typed || !selectedTargetId) return;
    const clean = creatingIn === null ? typed : joinPath(creatingIn, typed);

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
      cancelCreate();
      setRefreshSeq((n) => n + 1);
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
    cancelCreate();
    void openFile(target, existingPath);
  };

  const closeTab = async (key: string) => {
    const tab = tabsRef.current.find((t) => t.key === key);
    if (tab && isUnsaved(tab)) {
      const answer = await chooseClose({
        title: `Save ${tab.name} before closing it?`,
        body: <p>It has changes that aren't saved to the lab. If you don't save them, they are lost.</p>,
        choices: [
          { value: 'discard', label: "Don't save", variant: 'danger' },
          { value: 'save', label: 'Save and close', variant: 'primary' },
        ],
      });
      if (answer === null) return;
      if (answer === 'save' && !(await saveTab(key))) {
        setActiveTabKey(key); // where it says what is wrong
        return;
      }
    }
    setOpenTabs((prev) => prev.filter((t) => t.key !== key));
    setWebTabs((prev) => prev.filter((w) => w.key !== key));
    if (activeTabKey === key) {
      const remainingFile = tabsRef.current;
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
      if (isUnsaved(t)) set.add(tabKey(t.targetId, absolutePath(t.targetId, t.path)));
    }
    return set;
    // entriesByDir: the tree's top folder may only be known once it is listed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openTabs, entriesByDir, absolutePath]);
  const activeEntryKey =
    activeTab && tabKey(activeTab.targetId, absolutePath(activeTab.targetId, activeTab.path));

  // renderCreateForm asks for the name of a new item. Above the tree it is a small form. In a folder,
  // where indent is set, it is a row that looks like the item it will become.
  const renderCreateForm = (indent?: number): ReactNode => {
    const inTree = indent !== undefined;
    const label = `New ${creatingKind}${creatingIn === null ? '' : ` in ${creatingIn.split('/').pop()}`}`;
    const Icon = creatingKind === 'file' ? FileCode2 : Folder;
    const nameInput = (
      <input
        autoFocus
        aria-label={label}
        value={newItemPath}
        onChange={(e) => {
          setNewItemPath(e.target.value);
          setCreateConflictPath(null);
        }}
        placeholder={creatingKind === 'file' ? 'main.tf' : 'modules/vpc'}
        className={
          inTree
            ? `flex-1 min-w-0 rounded border bg-[var(--surface)] px-1.5 py-0.5 text-xs font-mono-tabular outline-none ${
                createConflictPath ? 'border-[var(--fail)]' : 'border-[var(--accent)]'
              }`
            : 'w-full rounded border border-[var(--line)] bg-[var(--ground)] px-2 py-1 text-xs font-mono-tabular'
        }
      />
    );
    return (
      <form
        key={`${creatingKind}\0${creatingIn ?? ''}`}
        onSubmit={(e) => void handleCreateItem(e)}
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            e.preventDefault();
            cancelCreate();
          }
        }}
        style={inTree ? { paddingLeft: `${indent}px` } : undefined}
        className={
          inTree
            ? 'pr-2 py-0.5'
            : 'p-2 border-b border-[var(--line)] bg-[var(--surface)] space-y-1.5'
        }
      >
        {inTree ? (
          <div className="flex items-center gap-1.5">
            <Icon className="w-3.5 h-3.5 shrink-0 text-[var(--ink3)]" />
            {nameInput}
            <button
              type="button"
              title="Cancel (Esc)"
              aria-label="Cancel"
              onClick={cancelCreate}
              className="shrink-0 rounded p-0.5 text-[var(--ink3)] hover:bg-[var(--well)] hover:text-[var(--ink)] cursor-pointer"
            >
              <X className="w-3 h-3" />
            </button>
          </div>
        ) : (
          nameInput
        )}
        {createConflictPath && (
          <div
            role="alert"
            className={`text-[11px] text-[var(--fail)] ${
              inTree
                ? 'mt-1'
                : 'rounded border border-[var(--fail)]/30 bg-[var(--failt)] px-2 py-1.5 space-y-1'
            }`}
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
        {!inTree && (
          <div className="flex justify-end gap-1">
            <button
              type="button"
              onClick={cancelCreate}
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
        )}
      </form>
    );
  };

  const renderTreeEntries = (dirPath: string, depth: number): ReactNode => {
    const entries = entriesByDir[tabKey(selectedTargetId, dirPath)] ?? [];
    if (entries.length === 0 && depth === 0 && !treeLoading && !treeError) {
      return (
        <div className="px-3 py-2 text-[11px] text-[var(--ink3)]">Directory empty</div>
      );
    }
    return entries.map((entry) => {
      const entryKey = tabKey(selectedTargetId, entry.path);
      const isExpanded = expandedDirs[entryKey] ?? false;
      const isSelected = activeEntryKey === entryKey;
      const isDirty = dirtyPaths.has(entryKey);
      const indent = entry.isDir ? 10 + depth * 12 : 26 + depth * 12;

      if (renamingPath === entry.path) {
        return (
          <div key={entry.path}>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void submitRename(entry);
              }}
              style={{ paddingLeft: `${indent}px` }}
              className="pr-2 py-0.5"
            >
              <input
                autoFocus
                aria-label={`New name for ${entry.name}`}
                value={renameValue}
                onChange={(e) => {
                  setRenameValue(e.target.value);
                  setRenameError(null);
                }}
                onFocus={(e) => {
                  // Select the name without its extension, as most editors do.
                  const dot = entry.isDir ? -1 : e.target.value.lastIndexOf('.');
                  e.target.setSelectionRange(0, dot > 0 ? dot : e.target.value.length);
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Escape') {
                    e.preventDefault();
                    cancelRename();
                  }
                }}
                onBlur={() => {
                  if (!renameError) cancelRename();
                }}
                className={`w-full rounded border bg-[var(--surface)] px-1.5 py-0.5 text-xs font-mono-tabular outline-none ${
                  renameError ? 'border-[var(--fail)]' : 'border-[var(--accent)]'
                }`}
              />
              {renameError && (
                <div role="alert" className="mt-1 text-[11px] text-[var(--fail)]">
                  {renameError}
                </div>
              )}
            </form>
            {entry.isDir && isExpanded && renderTreeEntries(entry.path, depth + 1)}
          </div>
        );
      }

      const rowActions = (
        // Zero width until needed, so that names can use the space. Tab still reaches the buttons.
        <span className="flex items-center gap-0.5 shrink-0 w-0 overflow-hidden group-hover:w-auto group-hover:overflow-visible group-focus-within:w-auto group-focus-within:overflow-visible">
          {entry.isDir &&
            (['file', 'folder'] as const).map((kind) => {
              const Icon = kind === 'file' ? FilePlus : FolderPlus;
              return (
                <button
                  key={kind}
                  type="button"
                  title={`New ${kind} in ${entry.name}`}
                  aria-label={`New ${kind} in ${entry.name}`}
                  onClick={() => startCreate(kind, entry.path)}
                  className="rounded p-0.5 text-[var(--ink3)] hover:bg-[var(--surface)] hover:text-[var(--ink)] cursor-pointer"
                >
                  <Icon className="w-3 h-3" />
                </button>
              );
            })}
          <button
            type="button"
            title={`Rename ${entry.name}`}
            aria-label={`Rename ${entry.name}`}
            onClick={() => startRename(entry)}
            className="rounded p-0.5 text-[var(--ink3)] hover:bg-[var(--surface)] hover:text-[var(--ink)] cursor-pointer"
          >
            <Pencil className="w-3 h-3" />
          </button>
          <button
            type="button"
            title={`Delete ${entry.name}`}
            aria-label={`Delete ${entry.name}`}
            onClick={() => {
              cancelRename();
              setDeletingPath(entry.path);
            }}
            className="rounded p-0.5 text-[var(--ink3)] hover:bg-[var(--surface)] hover:text-[var(--fail)] cursor-pointer"
          >
            <Trash2 className="w-3 h-3" />
          </button>
        </span>
      );

      const onRowKeyDown = (e: KeyboardEvent) => {
        if (e.key === 'F2') {
          e.preventDefault();
          startRename(entry);
        } else if (e.key === 'Delete' || (e.key === 'Backspace' && e.metaKey)) {
          e.preventDefault();
          cancelRename();
          setDeletingPath(entry.path);
        }
      };

      const hasUnsavedInside =
        deletingPath === entry.path &&
        openTabs.some(
          (t) => tabIsUnder(t, entry.path) !== null && t.content !== t.savedContent,
        );
      const deleteConfirm = deletingPath === entry.path && (
        <div
          role="alertdialog"
          aria-label={`Delete ${entry.name}?`}
          style={{ marginLeft: `${indent}px` }}
          className="mr-2 my-1 rounded border border-[var(--fail)]/30 bg-[var(--failt)] px-2 py-1.5 text-[11px] text-[var(--fail)] space-y-1.5"
        >
          <div>
            Delete <span className="font-mono-tabular font-semibold">{entry.name}</span>
            {entry.isDir ? ' and everything in it' : ''}? This cannot be undone.
            {hasUnsavedInside && ' Unsaved changes will be lost.'}
          </div>
          <div className="flex justify-end gap-1">
            <button
              type="button"
              autoFocus
              onClick={() => setDeletingPath(null)}
              className="px-2 py-0.5 text-[var(--ink2)] hover:underline cursor-pointer"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={deleteBusy}
              onClick={() => void confirmDelete(entry)}
              className="rounded bg-[var(--fail)] px-2 py-0.5 font-medium text-[var(--surface)] disabled:opacity-50 cursor-pointer"
            >
              {deleteBusy ? 'Deleting...' : 'Delete'}
            </button>
          </div>
        </div>
      );

      if (entry.isDir) {
        return (
          <div
            key={entry.path}
            data-drop-target={dropDir === entry.path || undefined}
            className={dropDir === entry.path ? DROP_TARGET_CLASS : undefined}
            {...dropHandlers(entry.path, isExpanded ? undefined : entry.path)}
          >
            <div
              {...dragSource(entry)}
              className="group flex items-center pr-2 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)]"
            >
              <button
                type="button"
                onClick={() => handleToggleDir(entry.path)}
                onKeyDown={onRowKeyDown}
                style={{ paddingLeft: `${indent}px` }}
                className="flex-1 min-w-0 flex items-center gap-1.5 py-1 text-left text-xs cursor-pointer"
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
              {rowActions}
            </div>
            {deleteConfirm}
            {isExpanded && creatingKind && creatingIn === entry.path && renderCreateForm(indent + 28)}
            {isExpanded && renderTreeEntries(entry.path, depth + 1)}
          </div>
        );
      }

      return (
        <div key={entry.path} {...dropHandlers(parentDir(entry.path))}>
          <div
            {...dragSource(entry)}
            className={`group flex items-center gap-1.5 pr-2.5 text-xs transition-colors ${
              isSelected
                ? 'bg-[var(--tint)] text-[var(--accent)] font-medium'
                : 'text-[var(--ink)] hover:bg-[var(--well)]'
            }`}
          >
            <button
              type="button"
              onClick={() => void openFile(selectedTargetId, entry.path)}
              onKeyDown={onRowKeyDown}
              style={{ paddingLeft: `${indent}px` }}
              className="flex-1 min-w-0 inline-flex items-center gap-1.5 py-1 text-left cursor-pointer"
            >
              <FileCode2 className="w-3.5 h-3.5 shrink-0 text-[var(--ink3)]" />
              <span className="truncate font-mono-tabular">{entry.name}</span>
            </button>
            {rowActions}
            {isDirty && (
              <span
                aria-label="Unsaved changes"
                className="w-2 h-2 rounded-full bg-[var(--flagf)] shrink-0"
              />
            )}
          </div>
          {deleteConfirm}
        </div>
      );
    });
  };

  return (
    <div className="h-full flex flex-col overflow-hidden bg-[var(--surface)] text-[var(--ink)]">
      {closeDialog}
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
            const treePath = pathInTree(tab.path, entriesByDir[tabKey(tab.targetId, '.')]);
            const target = editorTargets.find((t) => t.id === tab.targetId);
            // The same path can be open from two machines.
            const location =
              editorTargets.length > 1 ? `${target?.label ?? tab.targetId}: ${treePath}` : treePath;
            return (
              <Tooltip
                key={tab.key}
                content={<span className="font-mono-tabular break-all">{location}</span>}
              >
                <div
                  className={`inline-flex items-center gap-1.5 rounded px-2.5 py-1 text-xs font-mono-tabular border shrink-0 ${
                    isActive
                      ? 'bg-[var(--surface)] text-[var(--ink)] border-[var(--fill)]/50'
                      : 'bg-transparent text-[var(--ink2)] border-transparent hover:bg-[var(--well)]'
                  }`}
                >
                  <button
                    type="button"
                    aria-description={location}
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
                    onClick={() => void closeTab(tab.key)}
                    className="rounded p-0.5 hover:bg-[var(--well)] cursor-pointer"
                  >
                    <X className="w-3 h-3" />
                  </button>
                </div>
              </Tooltip>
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
                  onClick={() => void closeTab(wtab.key)}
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
                    if (creatingIn !== null) cancelCreate();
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
                  onClick={() => startCreate('file')}
                  className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] disabled:opacity-40 cursor-pointer"
                >
                  <FilePlus className="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="New folder"
                  disabled={!selectedTargetId}
                  onClick={() => startCreate('folder')}
                  className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] disabled:opacity-40 cursor-pointer"
                >
                  <FolderPlus className="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  title="Refresh files"
                  disabled={!selectedTargetId}
                  onClick={() => {
                    if (selectedTargetId) {
                      resetTreePollRef.current?.();
                      void refreshTree(selectedTargetId);
                    }
                  }}
                  className="rounded p-1 text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)] disabled:opacity-40 cursor-pointer"
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${treeLoading ? 'animate-spin' : ''}`} />
                </button>
              </div>
            </div>

            {creatingKind && creatingIn === null && renderCreateForm()}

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

            <div
              data-testid="file-tree"
              data-drop-target={dropDir === rootDropDir || undefined}
              className={`flex-1 overflow-y-auto py-1 ${dropDir === rootDropDir ? DROP_TARGET_CLASS : ''}`}
              {...dropHandlers(rootDropDir)}
            >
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
              {activeTab.conflict && (
                <div
                  role="alert"
                  className="flex items-center justify-between gap-3 px-3 py-1.5 text-xs bg-[var(--flagt)] text-[var(--flag)] border-b border-[var(--line)]"
                >
                  <span>
                    {activeTab.conflict === 'deleted'
                      ? 'This file was deleted or moved outside the editor.'
                      : 'This file changed outside the editor, and your edits here are not saved.'}
                  </span>
                  <span className="flex shrink-0 gap-2">
                    {activeTab.conflict === 'changed' && (
                      <Button variant="secondary" size="sm" onClick={() => void reloadTab(activeTab.key)}>
                        Discard my edits
                      </Button>
                    )}
                    <Button variant="secondary" size="sm" onClick={() => void saveTab(activeTab.key, true)}>
                      {activeTab.conflict === 'deleted' ? 'Save it again' : 'Overwrite with mine'}
                    </Button>
                  </span>
                </div>
              )}
              <div className="flex-1 min-h-0">
                <Suspense
                  fallback={
                    <div className="h-full w-full flex items-center justify-center text-xs text-[var(--ink3)]">
                      Loading editor...
                    </div>
                  }
                >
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
                    onSave={() => void saveTab(activeTab.key)}
                    onCursorChange={setCursor}
                  />
                </Suspense>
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
                    onClick={() => void saveTab(activeTab.key)}
                    disabled={activeTab.saving || activeTab.readOnly}
                    className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 cursor-pointer ${
                      activeTab.saving
                        ? 'text-[var(--accent)]'
                        : isUnsaved(activeTab) || activeTab.conflict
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
                        : activeTab.conflict === 'deleted'
                          ? 'Not in the lab'
                          : 'Saved'}
                  </button>
                </div>
              </footer>
            </>
          ) : activeWebTab ? null : (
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

          {/* Web tabs stay mounted while hidden, like browser tabs: their page keeps its state, and the
              one-time bootstrap URL is never loaded twice. */}
          {webTabs.map((wtab) => (
            <div
              key={wtab.key}
              hidden={wtab.key !== activeTabKey}
              className={wtab.key === activeTabKey ? 'flex-1 min-h-0 flex flex-col' : 'hidden'}
            >
              <div className="h-9 shrink-0 flex items-center justify-between gap-2 px-3 border-b border-[var(--line)] bg-[var(--ground)] text-xs">
                <div className="flex items-center gap-2 min-w-0 font-mono-tabular text-[11px] text-[var(--ink2)]">
                  <Globe className="w-3.5 h-3.5 text-[var(--accent)] shrink-0" />
                  <span className="truncate">{wtab.displayUrl || 'Starting local proxy...'}</span>
                </div>
                <div className="flex items-center gap-2 shrink-0">
                  <button
                    type="button"
                    disabled={wtab.loading}
                    onClick={() =>
                      void fetchWebTabBootstrap(
                        wtab.key,
                        wtab.targetId,
                        wtab.urlKey,
                      )
                    }
                    className="inline-flex items-center gap-1 rounded border border-[var(--line)] bg-[var(--surface)] px-2 py-0.5 text-[11px] text-[var(--ink)] hover:bg-[var(--well)] disabled:opacity-50 cursor-pointer"
                  >
                    <RotateCw className="w-3 h-3" />
                    Reload
                  </button>
                  {wtab.popOutUrl ? (
                    <a
                      href={wtab.popOutUrl}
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
              {wtab.error ? (
                <div className="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
                  <div role="alert" className="text-xs text-[var(--fail)] max-w-md">
                    {wtab.error}
                  </div>
                  <button
                    type="button"
                    onClick={() =>
                      void fetchWebTabBootstrap(
                        wtab.key,
                        wtab.targetId,
                        wtab.urlKey,
                      )
                    }
                    className="rounded border border-[var(--line)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--well)] cursor-pointer"
                  >
                    Retry
                  </button>
                </div>
              ) : wtab.iframeUrl ? (
                <iframe
                  key={wtab.reloadSeq}
                  src={wtab.iframeUrl}
                  title={wtab.label}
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
          ))}
        </div>
      </div>
    </div>
  );
}
