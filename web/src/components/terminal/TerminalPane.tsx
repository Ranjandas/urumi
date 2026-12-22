import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { Plus, RefreshCw, SquareTerminal, X } from 'lucide-react';
import { APIError, apiClient } from '../../api/client';
import type { TargetEndpoint } from '../../api/types';
import {
  getTerminalTargets,
  selectDefaultTerminalTarget,
} from '../workbench/targetSelection';
import { useTheme } from '../../theme/ThemeProvider';
import { createTerminalEngine } from './createTerminalEngine';
import { PTY_CLOSE_BEHIND, shouldCatchUp } from './catchUp';
import { splitInput } from './splitInput';
import type { TerminalEngine } from './TerminalEngine';

/** Which shortcuts the browser keeps, such as Ctrl+W, and what to press instead. */
export const BROWSER_KEYS_URL = 'https://urumi.dev/take-scenarios/browser-keys/';

export interface TerminalTab {
  key: string;
  termId: string;
  targetId: string;
  label: string;
}

/** Adds a tab for each open terminal that has none, in the order they opened. Returns `tabs` when nothing is missing. */
export function withOpenTerminals(
  tabs: TerminalTab[],
  open: { targetId: string; termId: string }[],
  targets: { id: string; label?: string }[],
): TerminalTab[] {
  const missing: TerminalTab[] = [];
  for (const t of open) {
    if (tabs.some((tab) => tab.targetId === t.targetId && tab.termId === t.termId)) continue;
    const meta = targets.find((target) => target.id === t.targetId);
    if (!meta) continue;
    missing.push({ key: `${t.targetId}:${t.termId}`, termId: t.termId, targetId: t.targetId, label: meta.label || t.targetId });
  }
  return missing.length > 0 ? [...tabs, ...missing] : tabs;
}

export interface TerminalPaneProps {
  sessionId: string;
  targets: TargetEndpoint[];
  visible: boolean;
  focusTargetRequest?: { targetId: string; seq: number } | null;
  newTerminalRequest?: { targetId: string; seq: number } | null;
  /** Goes up by one each time the keyboard should move into the terminal. */
  focusRequest?: number;
}

function buildWSUrl(sessionId: string, targetId: string, termId: string, ticket: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${proto}//${window.location.host}/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/pty?termId=${encodeURIComponent(termId)}&ticket=${encodeURIComponent(ticket)}`;
}

function TerminalInstance({
  sessionId,
  tab,
  active,
  visible,
  fontSize,
  focusRequest,
  keysHintId,
  onEngineReady,
}: {
  sessionId: string;
  tab: TerminalTab;
  active: boolean;
  visible: boolean;
  fontSize: number;
  focusRequest: number;
  keysHintId: string;
  onEngineReady?: (name: 'ghostty-web' | 'xterm') => void;
}) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const engineRef = useRef<TerminalEngine | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const [connState, setConnState] = useState<'connecting' | 'open' | 'closed'>('connecting');
  const [reconnectSeq, setReconnectSeq] = useState(0);
  const catchUpsRef = useRef<number[]>([]);
  const { theme, palette } = useTheme();
  const look = `${palette}.${theme}`;
  const builtLookRef = useRef(look);
  const [openError, setOpenError] = useState<{ message: string; hostKey?: string } | null>(null);

  useEffect(() => {
    let cancelled = false;
    let unsubData: (() => void) | undefined;
    let unsubResize: (() => void) | undefined;
    let ws: WebSocket | null = null;
    const newLook = builtLookRef.current !== look;
    builtLookRef.current = look;

    const setup = async () => {
      const el = containerRef.current;
      if (!el) return;

      const engine = await createTerminalEngine(fontSize);
      if (cancelled) {
        engine.dispose();
        return;
      }
      engineRef.current = engine;
      onEngineReady?.(engine.engineName);
      // The terminal takes the keyboard when it opens. After a theme change, leave it in the theme menu.
      el.inert = newLook;
      engine.mount(el);
      window.setTimeout(() => {
        el.inert = false;
      }, 50);

      const sendResize = (rows: number, cols: number) => {
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', rows, cols }));
        }
      };

      unsubData = engine.onData((data) => {
        if (ws && ws.readyState === WebSocket.OPEN) {
          for (const chunk of splitInput(data)) {
            ws.send(chunk);
          }
        }
      });

      unsubResize = engine.onResize((sz) => {
        sendResize(sz.rows, sz.cols);
      });

      setConnState('connecting');
      setOpenError(null);
      let ticket = '';
      try {
        const created = await apiClient.createTerminal(sessionId, tab.targetId, {
          termId: tab.termId,
        });
        ticket = created.ticket ?? '';
      } catch (err) {
        if (!cancelled) {
          setConnState('closed');
          setOpenError({
            message: err instanceof Error ? err.message : 'Unable to open the terminal',
            hostKey: err instanceof APIError ? err.hostKeyFingerprint : undefined,
          });
        }
        return;
      }
      if (cancelled || !ticket) {
        if (!cancelled) {
          setConnState('closed');
        }
        return;
      }
      ws = new WebSocket(buildWSUrl(sessionId, tab.targetId, tab.termId, ticket));
      ws.binaryType = 'arraybuffer';
      wsRef.current = ws;

      ws.onopen = () => {
        if (cancelled) return;
        setConnState('open');
        const sz = engine.fit();
        if (sz) {
          sendResize(sz.rows, sz.cols);
        }
        if (active && !newLook) {
          engine.focus();
        }
      };

      ws.onmessage = (evt) => {
        if (evt.data instanceof ArrayBuffer) {
          engine.write(new Uint8Array(evt.data));
        } else if (typeof evt.data === 'string') {
          engine.write(evt.data);
        }
      };

      ws.onclose = (evt) => {
        if (cancelled) return;
        if (evt.code === PTY_CLOSE_BEHIND && shouldCatchUp(catchUpsRef.current, Date.now())) {
          // The page fell behind the terminal's output. Connect again: the server sends the
          // recent output, so the screen is whole again rather than missing pieces.
          setReconnectSeq((s) => s + 1);
          return;
        }
        setConnState('closed');
      };
    };

    void setup();

    return () => {
      cancelled = true;
      unsubData?.();
      unsubResize?.();
      if (ws) {
        ws.close();
      }
      wsRef.current = null;
      engineRef.current?.dispose();
      engineRef.current = null;
    };
    // Reconnect triggers rebuild cleanly via reconnectSeq; fontSize updates live below.
    // An open terminal can't change its colours, so a new theme rebuilds it too. The shell keeps
    // running, and the server sends its recent output again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, tab.targetId, tab.termId, reconnectSeq, look]);

  useEffect(() => {
    const engine = engineRef.current;
    if (!engine) return;
    engine.setFontSize(fontSize);
  }, [fontSize]);

  useEffect(() => {
    if (active && visible) {
      const id = window.setTimeout(() => {
        engineRef.current?.fit();
        engineRef.current?.focus();
      }, 30);
      return () => window.clearTimeout(id);
    }
    return undefined;
  }, [active, visible]);

  // Tell screen readers how to leave, since Tab goes to the shell. The engines make
  // their input when they need it, so label whatever takes the keyboard.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return undefined;
    const describe = (e: FocusEvent) => {
      (e.target as Element).setAttribute('aria-describedby', keysHintId);
    };
    el.addEventListener('focusin', describe);
    return () => el.removeEventListener('focusin', describe);
  }, [keysHintId]);

  useEffect(() => {
    // F6 puts the keyboard on the terminal's region first. Go on into the shell only if
    // it is still there, not if F6 was pressed again in the meantime.
    const region = containerRef.current?.closest('[role="region"]');
    if (focusRequest > 0 && active && region && region === document.activeElement) {
      engineRef.current?.focus();
    }
    // Only a new request moves the keyboard here.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focusRequest]);

  const trustHostKey = async (fingerprint: string) => {
    try {
      await apiClient.trustHostKey(sessionId, tab.targetId, fingerprint);
      setReconnectSeq((s) => s + 1);
    } catch (err) {
      setOpenError({ message: err instanceof Error ? err.message : 'Unable to trust the new key' });
    }
  };

  return (
    <div
      className={active ? 'relative h-full w-full flex flex-col' : 'hidden'}
      onKeyDown={(e) => {
        // Keeps Ctrl+C and Ctrl+W from reaching the app's own shortcuts. It can't stop the browser: Ctrl+W still
        // closes the tab, outside Chromium full screen (see LOCKED_KEYS in fullscreen.tsx). useLeaveWarning asks first.
        if (e.ctrlKey && (e.key === 'c' || e.key === 'C' || e.key === 'w' || e.key === 'W')) {
          e.stopPropagation();
        }
      }}
    >
      {connState === 'closed' && (
        <div className="absolute top-2 right-3 z-10 flex items-center gap-2 rounded bg-[var(--herofailt)] border border-[var(--herofail)]/40 px-2.5 py-1 text-[11px] font-mono-tabular text-[var(--herofail2)]">
          <span>Disconnected</span>
          <button
            type="button"
            onClick={() => setReconnectSeq((s) => s + 1)}
            className="inline-flex items-center gap-1 font-semibold underline cursor-pointer"
          >
            <RefreshCw className="w-3 h-3" />
            Reconnect
          </button>
        </div>
      )}
      {connState === 'closed' && openError && (
        <div
          role="alert"
          className="absolute top-12 inset-x-3 z-10 rounded bg-[var(--herofailt)] border border-[var(--herofail)]/40 px-3 py-2 text-xs text-[var(--herofail2)]"
        >
          <p>{openError.message}</p>
          {openError.hostKey && (
            <button
              type="button"
              onClick={() => void trustHostKey(openError.hostKey!)}
              className="mt-1 font-semibold underline cursor-pointer"
            >
              Trust the new key
            </button>
          )}
        </div>
      )}
      <div
        ref={containerRef}
        className="flex-1 min-h-0 w-full p-2 overflow-hidden bg-[var(--term)]"
        onClick={() => engineRef.current?.focus()}
      />
    </div>
  );
}

export function TerminalPane({
  sessionId,
  targets,
  visible,
  focusTargetRequest,
  newTerminalRequest,
  focusRequest = 0,
}: TerminalPaneProps) {
  const keysHintId = useId();
  const terminalTargets = useMemo(() => getTerminalTargets(targets), [targets]);
  const defaultTarget = useMemo(
    () => selectDefaultTerminalTarget(targets),
    [targets],
  );

  const [tabs, setTabs] = useState<TerminalTab[]>(() =>
    defaultTarget
      ? [
          {
            key: `${defaultTarget.id}:default`,
            termId: 'default',
            targetId: defaultTarget.id,
            label: defaultTarget.label || defaultTarget.id,
          },
        ]
      : [],
  );
  const [activeKey, setActiveKey] = useState<string>(
    () => (defaultTarget ? `${defaultTarget.id}:default` : ''),
  );
  const [fontSize, setFontSize] = useState(13);
  const [engineLabel, setEngineLabel] = useState<'ghostty-web' | 'xterm'>('ghostty-web');
  const [selectedNewTarget, setSelectedNewTarget] = useState<string>(
    () => defaultTarget?.id ?? '',
  );

  useEffect(() => {
    if (tabs.length === 0 && defaultTarget) {
      const initial: TerminalTab = {
        key: `${defaultTarget.id}:default`,
        termId: 'default',
        targetId: defaultTarget.id,
        label: defaultTarget.label || defaultTarget.id,
      };
      setTabs([initial]);
      setActiveKey(initial.key);
      setSelectedNewTarget(defaultTarget.id);
    }
  }, [defaultTarget, tabs.length]);

  useEffect(() => {
    if (terminalTargets.length === 0) {
      if (selectedNewTarget !== '') {
        setSelectedNewTarget('');
      }
      return;
    }
    if (!terminalTargets.some((t) => t.id === selectedNewTarget)) {
      setSelectedNewTarget(defaultTarget?.id ?? terminalTargets[0].id);
    }
  }, [terminalTargets, defaultTarget, selectedNewTarget]);

  // Terminals outlive the page. When the page comes back, for example after the tab was closed, reopen a tab for
  // each terminal that is still open, so none keeps running out of reach.
  useEffect(() => {
    if (terminalTargets.length === 0) return;
    let cancelled = false;
    apiClient
      .listTerminals(sessionId)
      .then(({ terminals }) => {
        if (cancelled) return;
        setTabs((prev) => withOpenTerminals(prev, terminals ?? [], terminalTargets));
      })
      .catch(() => {
        // Older servers have no list. The default terminal still reattaches.
      });
    return () => {
      cancelled = true;
    };
    // Only when the session or its targets change, not on every tab change.
  }, [sessionId, terminalTargets]);

  // Bring the open tab into view when there are more tabs than fit.
  const activeTabRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    activeTabRef.current?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }, [activeKey]);

  // The tab itself opens the terminal and shows any error.
  const spawnTerminal = (targetId: string) => {
    const targetMeta = terminalTargets.find((t) => t.id === targetId);
    if (!targetMeta) return;
    const termId = `term-${Array.from(crypto.getRandomValues(new Uint8Array(4)), (b) => b.toString(16).padStart(2, '0')).join('')}`;
    const key = `${targetId}:${termId}`;
    setTabs((prev) => [...prev, { key, termId, targetId, label: targetMeta.label || targetId }]);
    setActiveKey(key);
  };

  useEffect(() => {
    if (!focusTargetRequest?.targetId) return;
    const match = tabs.find((t) => t.targetId === focusTargetRequest.targetId);
    if (match) {
      setActiveKey(match.key);
    } else {
      spawnTerminal(focusTargetRequest.targetId);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focusTargetRequest?.seq]);

  useEffect(() => {
    if (!newTerminalRequest?.targetId) return;
    spawnTerminal(newTerminalRequest.targetId);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [newTerminalRequest?.seq]);

  const closeTab = async (tab: TerminalTab) => {
    setTabs((prev) => {
      const remaining = prev.filter((t) => t.key !== tab.key);
      if (activeKey === tab.key) {
        setActiveKey(remaining[remaining.length - 1]?.key ?? '');
      }
      return remaining;
    });
    try {
      await apiClient.deleteTerminal(sessionId, tab.targetId, tab.termId);
    } catch {
      // Tab may already be closed server-side.
    }
  };

  return (
    <div
      className={
        visible
          ? 'flex flex-col h-full w-full bg-[var(--term)] text-[var(--tink)]'
          : 'hidden'
      }
    >
      {/* Terminal Tab Strip */}
      <div className="flex items-center gap-2 px-2.5 py-1.5 bg-[var(--tbar)] border-b border-[var(--tline)]">
        {/* The tabs come first: when space is short the hint goes, then the tabs scroll. */}
        <div
          className="flex items-center gap-1 min-w-0 overflow-x-auto [scrollbar-width:none]"
          onWheel={(e) => {
            // The scrollbar is hidden, so an ordinary wheel has to scroll the tabs too.
            if (e.deltaX === 0) e.currentTarget.scrollLeft += e.deltaY;
          }}
        >
          {tabs.map((tab, idx) => {
            const isActive = tab.key === activeKey;
            return (
              <div
                key={tab.key}
                ref={isActive ? activeTabRef : undefined}
                className={`inline-flex shrink-0 whitespace-nowrap items-center gap-1.5 rounded px-2.5 py-1 text-xs font-mono-tabular border transition-colors ${
                  isActive
                    ? 'bg-[var(--term)] text-[var(--tink)] border-[var(--tmark)]/70'
                    : 'bg-transparent text-[var(--tdim)] border-transparent hover:bg-[var(--tink)]/5 hover:text-[var(--tink)]'
                }`}
              >
                <button
                  type="button"
                  onClick={() => setActiveKey(tab.key)}
                  className="inline-flex items-center gap-1.5 cursor-pointer"
                >
                  <SquareTerminal className="w-3.5 h-3.5 text-[var(--tmark)]" />
                  <span className="truncate max-w-[140px]">
                    {tab.label} #{idx + 1}
                  </span>
                </button>
                {tabs.length > 1 && (
                  <button
                    type="button"
                    aria-label={`Close ${tab.label} terminal`}
                    onClick={() => void closeTab(tab)}
                    className="rounded p-0.5 hover:bg-[var(--tink)]/10 cursor-pointer"
                  >
                    <X className="w-3 h-3" />
                  </button>
                )}
              </div>
            );
          })}
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {terminalTargets.length > 1 && (
            <select
              aria-label="Target host for new terminal"
              value={selectedNewTarget}
              onChange={(e) => setSelectedNewTarget(e.target.value)}
              className="max-w-[140px] rounded bg-[var(--term)] border border-[var(--tline)] px-1.5 py-0.5 text-[11px] font-mono-tabular text-[var(--tink)]"
            >
              {terminalTargets.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.label}
                </option>
              ))}
            </select>
          )}

          <button
            type="button"
            disabled={!defaultTarget}
            onClick={() => {
              if (defaultTarget) spawnTerminal(selectedNewTarget || defaultTarget.id);
            }}
            title="New terminal tab"
            aria-label="New terminal tab"
            className="inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-mono-tabular text-[var(--tdim)] hover:bg-[var(--tink)]/10 hover:text-[var(--tink)] disabled:opacity-40 cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" />
          </button>
        </div>

        {/* Shell shortcut hint. It is one line high, and a part that doesn't fit wraps out of sight. The empty first
            item lets the F6 part wrap too, and the reversed row drops the longer part first. */}
        <div
          id={keysHintId}
          className="flex h-5 min-w-0 flex-1 flex-row-reverse flex-wrap gap-x-2 overflow-hidden text-[11px] leading-5 font-mono-tabular text-[var(--tdim)] whitespace-nowrap"
        >
          <span aria-hidden="true" className="-ml-2 h-5 w-px" />
          <span className="h-5">
            <kbd className="rounded border border-[var(--tline)] px-1 font-mono-tabular">F6</kbd> leaves the terminal.
          </span>
          <span className="h-5">
            Ctrl C goes to the shell.{' '}
            <a
              href={BROWSER_KEYS_URL}
              target="_blank"
              rel="noreferrer"
              className="underline decoration-current/40 underline-offset-2 hover:text-[var(--tink)] hover:decoration-current"
            >
              Keys the browser keeps
            </a>
            .
          </span>
        </div>

        {/* Font controls */}
        <div className="flex items-center gap-2 shrink-0">
          <span className="rounded bg-[var(--term)] border border-[var(--tline)] px-1.5 py-0.5 text-[10px] font-mono-tabular text-[var(--tdim)]">
            {engineLabel}
          </span>
          <div className="inline-flex items-center rounded border border-[var(--tline)] overflow-hidden">
            <button
              type="button"
              onClick={() => setFontSize((s) => Math.max(11, s - 1))}
              aria-label="Decrease terminal font size"
              className="px-2 py-0.5 text-[11px] font-mono-tabular text-[var(--tdim)] hover:bg-[var(--tink)]/10 hover:text-[var(--tink)] cursor-pointer"
            >
              A-
            </button>
            <button
              type="button"
              onClick={() => setFontSize((s) => Math.min(20, s + 1))}
              aria-label="Increase terminal font size"
              className="px-2 py-0.5 text-[11px] font-mono-tabular border-l border-[var(--tline)] text-[var(--tdim)] hover:bg-[var(--tink)]/10 hover:text-[var(--tink)] cursor-pointer"
            >
              A+
            </button>
          </div>
        </div>
      </div>

      {/* Live Mounted Terminals */}
      <div className="flex-1 min-h-0 relative">
        {tabs.length === 0 ? (
          <div className="h-full flex items-center justify-center text-xs text-[var(--tdim)] font-mono-tabular">
            No terminal targets available in this profile.
          </div>
        ) : (
          tabs.map((tab) => (
            <TerminalInstance
              key={tab.key}
              sessionId={sessionId}
              tab={tab}
              active={tab.key === activeKey}
              visible={visible}
              fontSize={fontSize}
              focusRequest={focusRequest}
              keysHintId={keysHintId}
              onEngineReady={setEngineLabel}
            />
          ))
        )}
      </div>
    </div>
  );
}
