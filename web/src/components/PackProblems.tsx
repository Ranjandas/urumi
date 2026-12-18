import { useState } from 'react';
import { AlertTriangle, RefreshCw, Trash2 } from 'lucide-react';
import type { PackProblem } from '../api/types';
import { Button } from './ui/Button';

export interface PackProblemsProps {
  problems: PackProblem[];
  onRemove: (id: string) => Promise<void>;
  onUpdate: (id: string) => Promise<void>;
}

/** Lists packs that Urumi knows about but could not load, with the reason and a way to fix or remove them. */
export function PackProblems({ problems, onRemove, onUpdate }: PackProblemsProps) {
  if (problems.length === 0) return null;
  return (
    <section aria-label="Packs that could not load" className="px-4 py-3 space-y-2 bg-[var(--ground)]">
      <h3 className="flex items-center gap-1.5 text-xs font-medium text-[var(--flag)]">
        <AlertTriangle className="w-3.5 h-3.5" aria-hidden />
        {problems.length === 1 ? '1 pack could not load' : `${problems.length} packs could not load`}
      </h3>
      <ul className="space-y-2">
        {problems.map((p) => (
          <PackProblemRow key={p.path} problem={p} onRemove={onRemove} onUpdate={onUpdate} />
        ))}
      </ul>
    </section>
  );
}

function PackProblemRow({
  problem,
  onRemove,
  onUpdate,
}: {
  problem: PackProblem;
  onRemove: (id: string) => Promise<void>;
  onUpdate: (id: string) => Promise<void>;
}) {
  const [busy, setBusy] = useState<'remove' | 'update' | null>(null);
  const [error, setError] = useState<string | null>(null);
  const name = problem.title || problem.id || problem.path.split(/[\\/]/).filter(Boolean).pop() || problem.path;
  const canUpdate = problem.installed && problem.id && problem.sourceType !== 'local';

  const run = async (kind: 'remove' | 'update') => {
    if (!problem.id) return;
    setBusy(kind);
    setError(null);
    try {
      await (kind === 'remove' ? onRemove(problem.id) : onUpdate(problem.id));
    } catch (err) {
      setError(err instanceof Error ? err.message : `Unable to ${kind} the pack`);
    } finally {
      setBusy(null);
    }
  };

  return (
    <li className="rounded-md border border-[var(--flagf)]/45 bg-[var(--flagt)] px-3 py-2.5 text-xs text-[var(--ink)] space-y-1.5">
      <div className="font-medium text-sm leading-snug break-words">{name}</div>
      <p className="text-[var(--ink2)] break-words">{problem.reason}</p>
      <p className="font-mono-tabular text-[11px] text-[var(--ink3)] break-all" title={problem.path}>
        {problem.path}
      </p>
      {problem.installed && problem.id ? (
        <div className="flex flex-wrap items-center gap-2 pt-0.5">
          {canUpdate && (
            <Button size="sm" variant="secondary" disabled={busy !== null} onClick={() => void run('update')}>
              <RefreshCw className="w-3 h-3" aria-hidden />
              {busy === 'update' ? 'Updating...' : 'Update'}
            </Button>
          )}
          <Button size="sm" variant="ghost" disabled={busy !== null} onClick={() => void run('remove')}>
            <Trash2 className="w-3 h-3" aria-hidden />
            {busy === 'remove' ? 'Removing...' : 'Remove'}
          </Button>
        </div>
      ) : (
        <p className="text-[var(--ink3)]">Fix the folder, or stop passing it with --pack-dir.</p>
      )}
      {error && (
        <p role="alert" className="text-[var(--fail)]">
          {error}
        </p>
      )}
    </li>
  );
}
