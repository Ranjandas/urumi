import { useState } from 'react';
import { apiClient } from '../api/client';
import type { FoundPack } from '../api/types';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Dialog } from './ui/Dialog';

/** The packs, and the scenarios outside packs, in the subfolders of one repository or folder. */
export interface FoundPacks {
  source: string;
  commit: string;
  packs: FoundPack[];
  incomplete: boolean;
}

export interface FoundPacksDialogProps {
  found: FoundPacks;
  /** Called after packs or scenarios were added, with the first new pack's ID. */
  onAdded: (firstId: string) => Promise<void>;
  onClose: () => void;
}

export function FoundPacksDialog({ found, onAdded, onClose }: FoundPacksDialogProps) {
  const [packs, setPacks] = useState(found.packs);
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set());
  const [adding, setAdding] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const available = packs.filter((p) => !p.installed && !p.problem).map((p) => p.subpath);
  const allPicked = available.length > 0 && picked.size === available.length;

  const toggle = (subpath: string) => {
    const next = new Set(picked);
    if (!next.delete(subpath)) next.add(subpath);
    setPicked(next);
  };

  const add = async () => {
    setAdding(true);
    setError(null);
    try {
      const chosen = available.filter((subpath) => picked.has(subpath));
      const { results } = await apiClient.installSeveralPacks(found.source, found.commit, chosen);
      const firstId = results.find((r) => r.id)?.id;
      if (firstId) await onAdded(firstId);
      if (results.every((r) => !r.error)) {
        onClose();
        return;
      }
      setPacks(
        packs.map((p) => {
          const result = results.find((r) => r.subpath === p.subpath);
          return result ? { ...p, installed: !result.error, problem: result.error } : p;
        }),
      );
      setPicked(new Set());
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to add them');
    } finally {
      setAdding(false);
    }
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !adding && onClose()}
      title="Choose what to add"
      maxWidthClass="max-w-xl"
    >
      <div className="flex max-h-[70vh] flex-col text-sm">
        <div className="space-y-1 px-5 pt-4 pb-3">
          <p>
            {(() => {
              const what = countWords(packs);
              return packs.length === 1 ? `There is ${what} in this source.` : `There are ${what} in this source.`;
            })()}
          </p>
          <p className="break-all font-mono-tabular text-xs text-[var(--ink2)]">{found.source}</p>
          {found.incomplete && (
            <p className="text-xs text-[var(--ink2)]">
              This source is very large, so the list may be incomplete.
            </p>
          )}
        </div>
        {available.length > 1 && (
          <label className="flex cursor-pointer items-center gap-3 border-t border-[var(--line)] px-5 py-2.5 font-medium">
            <input
              type="checkbox"
              checked={allPicked}
              disabled={adding}
              onChange={() => setPicked(allPicked ? new Set() : new Set(available))}
              className="h-4 w-4 shrink-0 accent-[var(--fill)]"
            />
            Select all
          </label>
        )}
        <ul className="min-h-0 flex-1 divide-y divide-[var(--line)] overflow-y-auto border-y border-[var(--line)]">
          {packs.map((p) => {
            const disabled = adding || p.installed || Boolean(p.problem);
            return (
              <li key={p.subpath}>
                <label
                  className={`flex items-start gap-3 px-5 py-3 ${disabled ? '' : 'cursor-pointer hover:bg-[var(--well)]'}`}
                >
                  <input
                    type="checkbox"
                    checked={picked.has(p.subpath)}
                    disabled={disabled}
                    onChange={() => toggle(p.subpath)}
                    className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--fill)] disabled:opacity-40"
                  />
                  <span className="min-w-0 flex-1 space-y-0.5">
                    <span className={`block font-medium ${p.problem ? 'text-[var(--ink3)]' : ''}`}>
                      {p.title || p.id || p.subpath}
                    </span>
                    {p.kind === 'Pack' && (
                      <span className="block text-xs text-[var(--ink2)]">
                        Pack of {p.scenarios === 1 ? 'one scenario' : `${p.scenarios ?? 0} scenarios`}
                      </span>
                    )}
                    <span className="block break-all font-mono-tabular text-xs text-[var(--ink2)]">
                      {p.subpath}
                      {p.version && ` · v${p.version}`}
                    </span>
                    {p.problem && (
                      <span className="block break-words text-xs text-[var(--fail)]">{p.problem}</span>
                    )}
                  </span>
                  {p.installed && <Badge tone="pass">Installed</Badge>}
                </label>
              </li>
            );
          })}
        </ul>
        <div className="space-y-3 px-5 py-4">
          {error && (
            <p role="alert" className="text-xs text-[var(--fail)]">
              {error}
            </p>
          )}
          <div className="flex justify-end gap-2">
            <Button variant="secondary" size="sm" disabled={adding} onClick={onClose}>
              {available.length > 0 ? 'Cancel' : 'Close'}
            </Button>
            {available.length > 0 && (
              <Button
                variant="primary"
                size="sm"
                disabled={adding || picked.size === 0}
                onClick={() => void add()}
              >
                {adding
                  ? 'Adding...'
                  : picked.size === 0
                    ? 'Add'
                    : `Add ${countWords(packs.filter((p) => picked.has(p.subpath)))}`}
              </Button>
            )}
          </div>
        </div>
      </div>
    </Dialog>
  );
}

/** countWords says how many packs and scenarios there are, as in "2 packs and 1 scenario". */
export function countWords(items: FoundPack[]): string {
  const packs = items.filter((p) => p.kind === 'Pack').length;
  const scenarios = items.length - packs;
  const word = (n: number, one: string) => (n === 1 ? `1 ${one}` : `${n} ${one}s`);
  if (packs === 0) return word(scenarios, 'scenario');
  if (scenarios === 0) return word(packs, 'pack');
  return `${word(packs, 'pack')} and ${word(scenarios, 'scenario')}`;
}
