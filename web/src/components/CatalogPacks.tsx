import { useMemo, useState } from 'react';
import { Clock, Download, Search } from 'lucide-react';
import type { CatalogItem, CatalogPackEntry, CatalogTool } from '../api/types';
import { topTags } from '../screens/topTags';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Input } from './ui/Input';

export interface CatalogPacksProps {
  entries: CatalogPackEntry[];
  /** The ID of the pack being installed, if any. */
  installingId: string | null;
  onInstall: (entry: CatalogPackEntry) => void;
  /** This computer, as os/arch, to show the size of each tool's download for it. */
  platform?: string;
}

/** formatSize is a download size for people to read, such as 30 MB. */
export function formatSize(n: number): string {
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(1)} GB`;
  if (n >= 10 << 20) return `${Math.round(n / (1 << 20))} MB`;
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MB`;
  if (n >= 1 << 10) return `${Math.round(n / (1 << 10))} KB`;
  return `${n} bytes`;
}

/** toolsLine says what a scenario may download, with the size for this computer when it has a file. */
function toolsLine(tools: CatalogTool[], platform?: string): string {
  const names = tools.map((t) => `${t.name} ${t.version}`).join(', ');
  const sizes = tools.map((t) => (platform ? t.files[platform]?.size : undefined));
  if (sizes.every((s) => s !== undefined)) {
    const total = sizes.reduce((a, b) => (a ?? 0) + (b ?? 0), 0) ?? 0;
    return `May download ${names} (${formatSize(total)})`;
  }
  return `May download ${names}`;
}

/** matches says whether a scenario or collection fits the search text and the chosen tag. */
function matches(item: CatalogItem, query: string, tag: string): boolean {
  if (tag !== 'All' && !(item.tags ?? []).includes(tag)) return false;
  if (!query) return true;
  return [item.title, item.id, item.summary ?? '', ...(item.tags ?? [])].join(' ').toLowerCase().includes(query);
}

/** The packs in the subscribed catalogs, with what is in each, so people can find a scenario before installing. */
export function CatalogPacks({ entries, installingId, onInstall, platform }: CatalogPacksProps) {
  const [search, setSearch] = useState('');
  const [tag, setTag] = useState('All');
  const tags = useMemo(() => topTags(entries.flatMap((e) => e.contents ?? [])), [entries]);

  const query = search.trim().toLowerCase();
  const filtering = query !== '' || tag !== 'All';
  const shown = entries
    .map((entry) => {
      const contents = entry.contents ?? [];
      const packMatches =
        tag === 'All' && query !== '' && [entry.title, entry.id, entry.summary ?? ''].join(' ').toLowerCase().includes(query);
      const items = packMatches || !filtering ? contents : contents.filter((item) => matches(item, query, tag));
      return { entry, items, visible: !filtering || packMatches || items.length > 0 };
    })
    .filter((row) => row.visible);

  return (
    <div className="space-y-3">
      <div className="relative">
        <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--ink3)]" />
        <Input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search packs and scenarios"
          className="pl-9"
          aria-label="Search the catalog"
        />
      </div>
      {tags.length > 1 && (
        <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto" role="group" aria-label="Filter by tag">
          {tags.map((t) => {
            const active = t === tag;
            return (
              <button
                key={t}
                type="button"
                aria-pressed={active}
                onClick={() => setTag(t)}
                className={`cursor-pointer rounded-full border px-2.5 py-0.5 text-xs font-medium transition-colors ${
                  active
                    ? 'border-[var(--fill)] bg-[var(--fill)] text-[var(--onfill)]'
                    : 'border-[var(--line)] bg-[var(--well)] text-[var(--ink2)] hover:text-[var(--ink)]'
                }`}
              >
                {t}
              </button>
            );
          })}
        </div>
      )}

      {shown.length === 0 ? (
        <p className="text-xs text-[var(--ink2)]">No pack in your catalogs has a scenario that matches.</p>
      ) : (
        <ul className="space-y-2">
          {shown.map(({ entry, items }) => {
            const total = entry.contents?.length ?? 0;
            return (
              <li
                key={`${entry.catalogUrl}:${entry.id}`}
                className="space-y-2 rounded-md border border-[var(--line)] bg-[var(--surface)] p-3"
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="truncate font-display text-sm font-semibold text-[var(--ink)]">{entry.title}</div>
                    <div className="font-mono-tabular text-[11px] text-[var(--ink3)]">
                      {entry.id} · v{entry.version} · {total === 1 ? '1 scenario' : `${total} scenarios`}
                    </div>
                  </div>
                  {entry.installed ? (
                    <Badge tone="pass">Installed</Badge>
                  ) : !entry.compatible ? (
                    <Badge tone="fail">Unavailable</Badge>
                  ) : (
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={installingId === entry.id}
                      onClick={() => onInstall(entry)}
                      aria-label={`Install ${entry.title}`}
                    >
                      <Download className="h-3.5 w-3.5" />
                      {installingId === entry.id ? 'Installing...' : 'Install'}
                    </Button>
                  )}
                </div>
                {entry.summary && <p className="line-clamp-2 text-xs text-[var(--ink2)]">{entry.summary}</p>}
                {!entry.compatible && entry.incompatibilityReason && (
                  <p className="text-[11px] text-[var(--fail)]">{entry.incompatibilityReason}</p>
                )}
                {items.length > 0 && (
                  <ul aria-label={`In ${entry.title}`} className="divide-y divide-[var(--line)] rounded border border-[var(--line)] bg-[var(--ground)]">
                    {items.map((item) => (
                      <li key={`${item.kind}:${item.id}`} className="space-y-1 px-2.5 py-2">
                        <div className="flex items-baseline justify-between gap-2">
                          <span className="min-w-0 truncate text-xs font-medium text-[var(--ink)]">{item.title}</span>
                          {item.duration && (
                            <span className="inline-flex shrink-0 items-center gap-1 font-mono-tabular text-[11px] text-[var(--ink3)]">
                              <Clock className="h-3 w-3" aria-hidden />
                              {item.duration}
                            </span>
                          )}
                        </div>
                        {((item.tags?.length ?? 0) > 0 || item.difficulty || item.kind === 'Collection') && (
                          <div className="flex flex-wrap gap-1">
                            {item.kind === 'Collection' && (
                              <span className="rounded bg-[var(--fill)]/10 px-1.5 py-px text-[10px] font-medium text-[var(--ink2)]">
                                Collection
                                {item.scenarioCount ? ` · ${item.scenarioCount} scenarios` : ''}
                              </span>
                            )}
                            {item.difficulty && (
                              <span className="rounded bg-[var(--well)] px-1.5 py-px text-[10px] text-[var(--ink2)]">
                                {item.difficulty}
                              </span>
                            )}
                            {(item.tags ?? []).map((t) => (
                              <span key={t} className="rounded bg-[var(--well)] px-1.5 py-px text-[10px] text-[var(--ink3)]">
                                {t}
                              </span>
                            ))}
                          </div>
                        )}
                        {(item.tools?.length ?? 0) > 0 && (
                          <p className="flex items-center gap-1 text-[11px] text-[var(--ink2)]">
                            <Download className="h-3 w-3 shrink-0 text-[var(--accent)]" aria-hidden />
                            {toolsLine(item.tools ?? [], platform)}
                          </p>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
                {filtering && items.length < total && items.length > 0 && (
                  <p className="text-[11px] text-[var(--ink3)]">
                    {items.length} of {total} match. Installing adds the whole pack.
                  </p>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
