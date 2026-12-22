import { useState } from 'react';
import { Check, ChevronDown, Circle, CircleDot, Layers, Lock } from 'lucide-react';
import type { CollectionStep, CollectionSummary } from '../api/types';
import { scenarioKey } from '../api/scenarioKey';

export interface CollectionsProps {
  collections: CollectionSummary[];
  /** The key of the scenario open in the Library. */
  selectedKey: string;
  onOpenStep: (key: string) => void;
  /**
   * The keys of the scenarios that match the Library's search and tag filter, or null when nothing
   * is filtered. While filtering, only collections with a match show, open, with only the matching steps.
   */
  matchKeys?: Set<string> | null;
  /** Keys of scenarios currently hidden in the Library. Progress still counts them, while the list hides them. */
  hiddenKeys?: Set<string>;
}

/** Lists collections, each a path through the scenarios of one pack, with the person's progress and the locks. */
export function Collections({
  collections,
  selectedKey,
  onOpenStep,
  matchKeys = null,
  hiddenKeys,
}: CollectionsProps) {
  const stepVisible = (packId: string, scenarioId: string) => {
    const key = scenarioKey(packId, scenarioId);
    if (hiddenKeys?.has(key)) return false;
    if (matchKeys && !matchKeys.has(key)) return false;
    return true;
  };
  const shown = collections.filter((c) => {
    if (matchKeys) {
      return c.steps.some((s) => stepVisible(c.packId, s.scenarioId));
    }
    if (hiddenKeys && hiddenKeys.size > 0) {
      return c.steps.some((s) => !hiddenKeys.has(scenarioKey(c.packId, s.scenarioId)));
    }
    return true;
  });
  if (shown.length === 0) return null;
  return (
    <section aria-label="Collections" className="px-4 py-3 space-y-2 bg-[var(--ground)]">
      <h3 className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ink3)]">Collections</h3>
      <ul className="space-y-2">
        {shown.map((c) => (
          <CollectionCard
            key={`${c.packId}/${c.id}`}
            collection={c}
            selectedKey={selectedKey}
            onOpenStep={onOpenStep}
            matchKeys={matchKeys}
            hiddenKeys={hiddenKeys}
          />
        ))}
      </ul>
    </section>
  );
}

function progressText(c: CollectionSummary): string {
  return `${c.passed} of ${c.total} passed`;
}

function CollectionCard({
  collection: c,
  selectedKey,
  onOpenStep,
  matchKeys,
  hiddenKeys,
}: {
  collection: CollectionSummary;
  selectedKey: string;
  onOpenStep: (key: string) => void;
  matchKeys: Set<string> | null;
  hiddenKeys?: Set<string>;
}) {
  const holdsSelected = c.steps.some((s) => scenarioKey(c.packId, s.scenarioId) === selectedKey);
  const [userOpen, setOpen] = useState(holdsSelected);
  // A filter opens every collection it matches, so the matching steps are in view.
  const filtering = matchKeys !== null;
  const open = filtering || userOpen;
  const listId = `collection-${c.packId}-${c.id}`;
  const pct = c.total > 0 ? Math.round((c.passed / c.total) * 100) : 0;
  return (
    <li className="rounded-lg border border-[var(--line)] bg-[var(--surface)] overflow-hidden">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        disabled={filtering}
        aria-expanded={open}
        aria-controls={listId}
        className="w-full text-left px-3.5 py-3 cursor-pointer enabled:hover:bg-[var(--well)] disabled:cursor-default transition-colors"
      >
        <div className="flex items-start gap-2.5">
          <Layers className="w-4 h-4 mt-0.5 shrink-0 text-[var(--accent)]" aria-hidden />
          <div className="min-w-0 flex-1">
            <div className="flex items-center justify-between gap-2">
              <span className="font-display text-sm font-semibold leading-snug text-[var(--ink)] truncate">
                {c.title}
              </span>
              <ChevronDown
                className={`w-4 h-4 shrink-0 text-[var(--ink3)] transition-transform ${open ? 'rotate-180' : ''}`}
                aria-hidden
              />
            </div>
            <div className="mt-0.5 flex items-center justify-between gap-2 text-xs text-[var(--ink2)]">
              <span className="truncate">
                {c.packTitle || c.packId}
                {c.progression.unlock === 'sequential' && ' • Unlocks in order'}
              </span>
              <span className="font-mono-tabular shrink-0">{progressText(c)}</span>
            </div>
            <div
              className="mt-2 h-1 rounded-full bg-[var(--well)] overflow-hidden"
              role="progressbar"
              aria-label={`${c.title}: ${progressText(c)}`}
              aria-valuemin={0}
              aria-valuemax={c.total}
              aria-valuenow={c.passed}
            >
              <div className="h-full rounded-full bg-[var(--pass)] transition-[width]" style={{ width: `${pct}%` }} />
            </div>
          </div>
        </div>
      </button>
      {open && (
        <div id={listId} className="border-t border-[var(--line)]">
          {c.summary && <p className="px-3.5 pt-2.5 pb-1 text-xs text-[var(--ink2)]">{c.summary}</p>}
          <ol aria-label={`Steps of ${c.title}`} className="divide-y divide-[var(--line)]">
          {c.steps.map((step, i) => {
            const key = scenarioKey(c.packId, step.scenarioId);
            if (hiddenKeys?.has(key)) return null;
            if (matchKeys && !matchKeys.has(key)) return null;
            return (
              <StepRow
                key={step.scenarioId}
                index={i + 1}
                step={step}
                selected={key === selectedKey}
                onOpen={() => onOpenStep(key)}
              />
            );
          })}
          </ol>
        </div>
      )}
    </li>
  );
}

const stateWords: Record<CollectionStep['state'], string> = {
  passed: 'Passed',
  done: 'Finished',
  open: 'Open',
  locked: 'Locked',
};

function StepIcon({ state }: { state: CollectionStep['state'] }) {
  switch (state) {
    case 'passed':
      return (
        <span className="grid place-items-center w-4 h-4 rounded-full bg-[var(--pass)] text-[var(--surface)]">
          <Check className="w-3 h-3" strokeWidth={3} aria-hidden />
        </span>
      );
    case 'done':
      return <CircleDot className="w-4 h-4 text-[var(--accent)]" aria-hidden />;
    case 'locked':
      return <Lock className="w-3.5 h-3.5 text-[var(--ink3)]" aria-hidden />;
    default:
      return <Circle className="w-4 h-4 text-[var(--ink3)]" aria-hidden />;
  }
}

function StepRow({
  index,
  step,
  selected,
  onOpen,
}: {
  index: number;
  step: CollectionStep;
  selected: boolean;
  onOpen: () => void;
}) {
  const locked = step.state === 'locked';
  const detail = step.missing ? 'Not in this pack' : locked ? step.reason : undefined;
  return (
    <li>
      <button
        type="button"
        onClick={onOpen}
        disabled={step.missing}
        aria-current={selected ? 'step' : undefined}
        aria-label={`Step ${index}: ${step.title}, ${step.missing ? 'not in this pack' : stateWords[step.state].toLowerCase()}`}
        className={`w-full text-left flex items-start gap-2.5 px-3.5 py-2 transition-colors ${
          step.missing ? 'cursor-not-allowed opacity-60' : 'cursor-pointer hover:bg-[var(--well)]'
        } ${selected ? 'bg-[var(--well)]' : ''}`}
      >
        <span className="w-4 text-right font-mono-tabular text-[11px] leading-5 text-[var(--ink3)] shrink-0">
          {index}
        </span>
        <span className="mt-0.5 shrink-0 grid place-items-center w-4 h-4">
          <StepIcon state={step.state} />
        </span>
        <span className="min-w-0 flex-1">
          <span className={`block text-sm leading-5 truncate ${locked ? 'text-[var(--ink2)]' : 'text-[var(--ink)]'}`}>
            {step.title}
          </span>
          {detail && <span className="block text-xs text-[var(--ink3)]">{detail}</span>}
        </span>
        {step.best && (
          <span
            className={`font-mono-tabular text-xs leading-5 shrink-0 ${
              step.best.passed ? 'text-[var(--pass)]' : 'text-[var(--ink3)]'
            }`}
            title="Best counted result"
          >
            {Math.round(step.best.percentage)}%
          </span>
        )}
      </button>
    </li>
  );
}
