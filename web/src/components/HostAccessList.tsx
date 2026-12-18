import type { HostItem } from '../api/types';

/** Lists what an exam does on this computer. Items that can expose files or secrets stand out. */
export function HostAccessList({ items }: { items: HostItem[] }) {
  if (items.length === 0) {
    return (
      <p className="text-[var(--ink2)]">It names nothing that it runs or reads on your computer.</p>
    );
  }
  return (
    <div className="space-y-2">
      <p className="font-medium text-[var(--ink)]">On your computer, it:</p>
      <ul className="space-y-1.5" aria-label="What this exam does on your computer">
        {items.map((it, i) => (
          <li
            key={i}
            className={
              it.warning
                ? 'rounded-md border border-[var(--fail)]/40 bg-[var(--failt)] px-3 py-2 text-[var(--fail)]'
                : 'rounded-md border border-[var(--line)] bg-[var(--well)] px-3 py-2 text-[var(--ink2)]'
            }
          >
            <p>
              {it.warning && <span className="sr-only">Warning: </span>}
              {it.text}
            </p>
            {it.details && it.details.length > 0 && (
              <ul className="mt-1 space-y-0.5 font-mono-tabular text-xs break-all">
                {it.details.map((d) => (
                  <li key={d}>{d}</li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
