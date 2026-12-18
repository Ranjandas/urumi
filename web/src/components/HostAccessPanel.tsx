import { useState } from 'react';
import type { HostItem, HostLevel } from '../api/types';
import { Button } from './ui/Button';
import { Dialog } from './ui/Dialog';
import { HostAccessList, LEVEL_LABEL, groupHostAccess } from './HostAccessList';

/**
 * On the start panel, chips look like the profile buttons beside them: a faint fill and a light border. Only the icon
 * carries the level, in the hero's own warning colours, which each palette sets.
 */
const HERO_ICON: Record<HostLevel, string> = {
  high: 'text-[var(--herofail)]',
  caution: 'text-[var(--herowarn)]',
  info: 'text-on-hero/60',
};

/**
 * Shows, on the start panel, which parts of the computer the exam uses, with a button that opens the full list.
 * People see it every time, not only when they first trust a source.
 */
export function HostAccessPanel({ items }: { items: HostItem[] }) {
  const [open, setOpen] = useState(false);
  const groups = groupHostAccess(items);
  if (groups.length === 0) return null;
  const high = groups.some((g) => g.level === 'high');
  return (
    <section
      aria-label="What this exam does on your computer"
      className="space-y-2.5 rounded-lg border border-on-hero/15 bg-on-hero/[0.04] px-4 py-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
        <div className="min-w-0 flex-1 space-y-2">
          <div>
            <div className="text-xs uppercase tracking-wider text-on-hero/70">On your computer</div>
            <p className="text-sm text-on-hero/90">
              {high
                ? 'Some of what this exam does can expose your computer. Review it before you start.'
                : 'This exam runs commands on your computer as you.'}
            </p>
          </div>
          <ul className="flex flex-wrap gap-2" aria-label="Areas of your computer this exam uses">
            {groups.map(({ id, title, Icon, level }) => (
              <li
                key={id}
                title={LEVEL_LABEL[level]}
                className="inline-flex items-center gap-1.5 rounded-md border border-on-hero/25 bg-on-hero/10 px-2.5 py-1 text-xs font-medium text-on-hero"
              >
                <Icon className={`h-3.5 w-3.5 ${HERO_ICON[level]}`} aria-hidden />
                {title}
                <span className="sr-only">: {LEVEL_LABEL[level]}</span>
              </li>
            ))}
          </ul>
        </div>
        <Button variant="hero-outline" size="sm" className="shrink-0" onClick={() => setOpen(true)}>
          Review permissions
        </Button>
      </div>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title="What this exam does on your computer"
        description="Urumi read this from the exam's files. Nothing has run yet."
        maxWidthClass="max-w-2xl"
      >
        <div className="max-h-[70vh] overflow-y-auto px-5 py-4 text-sm">
          <HostAccessList items={items} />
        </div>
      </Dialog>
    </section>
  );
}
