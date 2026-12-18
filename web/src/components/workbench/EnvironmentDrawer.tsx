import { ExternalLink, Globe, Plus, SquareTerminal } from 'lucide-react';
import type { TargetEndpoint } from '../../api/types';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { CopyChip } from '../ui/CopyChip';
import { Drawer } from '../ui/Drawer';
import { isSafeHttpHref, MarkdownView } from './MarkdownView';
import { hasTerminalCapability, hasWebTabCapability } from './targetSelection';

export interface EnvironmentDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  sessionId: string;
  profile: string;
  targets: TargetEndpoint[];
  outputs: Record<string, unknown>;
  topologyMarkdown?: string;
  /** The Lab Brief's folder in the pack, for its pictures. */
  topologyDir?: string;
  onNewTerminal: (targetId: string) => void;
  onFocusTerminal: (targetId: string) => void;
  onOpenWebTab?: (targetId: string, urlKey?: string, label?: string) => void;
}

export function EnvironmentDrawer({
  open,
  onOpenChange,
  sessionId,
  profile,
  targets,
  outputs,
  topologyMarkdown,
  topologyDir,
  onNewTerminal,
  onFocusTerminal,
  onOpenWebTab,
}: EnvironmentDrawerProps) {
  const outputEntries = Object.entries(outputs ?? {}).filter(
    ([, v]) => v !== null && v !== undefined,
  );

  return (
    <Drawer
      open={open}
      onOpenChange={onOpenChange}
      title="Lab Environment"
      subtitle={`Session ${sessionId} • profile ${profile}`}
    >
      <div className="space-y-6">
        {/* Targets */}
        <section className="space-y-3">
          <h3 className="text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]">
            Targets ({targets.length})
          </h3>
          {targets.length === 0 ? (
            <p className="text-sm text-[var(--ink2)]">No targets registered.</p>
          ) : (
            <div className="space-y-3">
              {targets.map((target) => {
                const portEntries = Object.entries(target.ports ?? {});
                const urlEntries = Object.entries(target.urls ?? {});
                return (
                  <div
                    key={target.id}
                    className="rounded-md border border-[var(--line)] bg-[var(--ground)] p-3.5 space-y-2.5"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div>
                        <div className="font-display text-sm font-semibold">{target.label}</div>
                        <div className="font-mono-tabular text-[11px] text-[var(--ink3)]">
                          id: {target.id} • {target.transport.type}
                        </div>
                      </div>
                      <Badge tone="pass">Ready</Badge>
                    </div>

                    <div className="flex flex-wrap gap-1.5">
                      <CopyChip label="host" value={target.host} />
                      {target.publicHost && (
                        <CopyChip label="public" value={target.publicHost} />
                      )}
                      {portEntries.map(([name, port]) => (
                        <CopyChip key={name} label={name} value={String(port)} />
                      ))}
                    </div>

                    {urlEntries.length > 0 && (
                      <div className="space-y-1 pt-1">
                        {urlEntries.map(([name, href]) => (
                          <div key={name} className="flex items-center justify-between gap-2 text-xs">
                            <span className="font-mono-tabular text-[var(--ink2)]">{name}</span>
                            {isSafeHttpHref(href) ? (
                              <a
                                href={href.trim()}
                                target="_blank"
                                rel="noreferrer"
                                className="inline-flex items-center gap-1 text-[var(--accent)] hover:underline font-mono-tabular truncate"
                              >
                                {href}
                                <ExternalLink className="w-3 h-3 shrink-0" />
                              </a>
                            ) : (
                              <span className="font-mono-tabular text-[var(--ink2)] truncate">
                                {href}
                              </span>
                            )}
                          </div>
                        ))}
                      </div>
                    )}

                    {(hasTerminalCapability(target) || hasWebTabCapability(target)) && (
                      <div className="flex flex-wrap items-center gap-2 pt-1">
                        {hasTerminalCapability(target) && (
                          <>
                            <Button
                              variant="secondary"
                              size="sm"
                              onClick={() => {
                                onFocusTerminal(target.id);
                                onOpenChange(false);
                              }}
                            >
                              <SquareTerminal className="w-3.5 h-3.5" />
                              Focus terminal
                            </Button>
                            <Button
                              variant="primary"
                              size="sm"
                              onClick={() => {
                                onNewTerminal(target.id);
                                onOpenChange(false);
                              }}
                            >
                              <Plus className="w-3.5 h-3.5" />
                              New terminal
                            </Button>
                          </>
                        )}
                        {onOpenWebTab && hasWebTabCapability(target) && (
                          <Button
                            variant="secondary"
                            size="sm"
                            onClick={() => {
                              const firstKey = urlEntries[0]?.[0];
                              onOpenWebTab(target.id, firstKey, `${target.label} UI`);
                              onOpenChange(false);
                            }}
                          >
                            <Globe className="w-3.5 h-3.5" />
                            Open web tab
                          </Button>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </section>

        {/* Non-Secret Outputs */}
        {outputEntries.length > 0 && (
          <section className="space-y-2.5">
            <h3 className="text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]">
              Topology Outputs
            </h3>
            <div className="space-y-2">
              {outputEntries.map(([k, v]) => (
                <div key={k} className="flex items-center justify-between gap-2">
                  <CopyChip
                    label={k}
                    value={typeof v === 'object' ? JSON.stringify(v) : String(v)}
                    className="w-full justify-between"
                  />
                </div>
              ))}
            </div>
          </section>
        )}

        {/* INFRA.md */}
        {topologyMarkdown && (
          <section className="space-y-2">
            <h3 className="text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]">
              Topology Brief
            </h3>
            <div className="rounded-md border border-[var(--line)] bg-[var(--ground)] p-3.5">
              <MarkdownView content={topologyMarkdown} pictureDir={topologyDir} />
            </div>
          </section>
        )}
      </div>
    </Drawer>
  );
}
