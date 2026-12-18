import { Container, FolderOpen, Globe, KeyRound, ShieldCheck, SquareTerminal, type LucideIcon } from 'lucide-react';
import type { HostArea, HostGrant, HostItem, HostLevel, HostReview } from '../api/types';
import { ContainmentBadge, SandboxLimitsLink, stateSentence } from './Containment';

interface AreaInfo {
  id: HostArea;
  title: string;
  /** What the area covers, in a few words. */
  blurb: string;
  Icon: LucideIcon;
}

/** The boundaries a scenario can cross on the computer, in the order they are shown. */
export const HOST_AREAS: AreaInfo[] = [
  { id: 'programs', title: 'Programs', blurb: 'Commands that run as you', Icon: SquareTerminal },
  { id: 'files', title: 'Files', blurb: 'Files and folders it can reach', Icon: FolderOpen },
  { id: 'env', title: 'Environment', blurb: 'Variables, which often hold tokens', Icon: KeyRound },
  { id: 'network', title: 'Network', blurb: 'Connections it can make', Icon: Globe },
  { id: 'system', title: 'Docker and system', blurb: 'Access beyond a normal container', Icon: Container },
];

const LEVEL_RANK: Record<HostLevel, number> = { high: 0, caution: 1, info: 2 };

export const LEVEL_LABEL: Record<HostLevel, string> = {
  high: 'High risk',
  caution: 'Caution',
  info: 'Note',
};

/** How much of an area the scenario's commands can reach, in a word. */
export const GRANT_LABEL: Record<HostGrant, string> = {
  allowed: 'Allowed',
  limited: 'Limited',
  blocked: 'Blocked',
};

/** Colours for each level, from the theme, so that every theme and dark mode work. */
const TONE: Record<HostLevel, { tile: string; badge: string; dot: string }> = {
  high: {
    tile: 'bg-[var(--failt)] text-[var(--fail)] ring-1 ring-[var(--fail)]/25',
    badge: 'bg-[var(--failt)] text-[var(--fail)] border-[var(--fail)]/30',
    dot: 'bg-[var(--fail)]',
  },
  caution: {
    tile: 'bg-[var(--flagt)] text-[var(--flag)] ring-1 ring-[var(--flagf)]/45',
    badge: 'bg-[var(--flagt)] text-[var(--flag)] border-[var(--flagf)]/45',
    dot: 'bg-[var(--flagf)]',
  },
  info: {
    tile: 'bg-[var(--tint)] text-[var(--accent)] ring-1 ring-[var(--fill)]/20',
    badge: 'bg-[var(--well)] text-[var(--ink2)] border-[var(--line)]',
    dot: 'bg-[var(--ink3)]',
  },
};

export interface HostAreaGroup extends AreaInfo {
  items: HostItem[];
  /** The riskiest level in the area. */
  level: HostLevel;
  /** How much of the area the scenario can reach. */
  grant?: HostGrant;
}

/** Groups a review's items by area, riskiest first within each, and drops areas the scenario doesn't touch. */
export function groupHostAccess(review: HostReview): HostAreaGroup[] {
  return HOST_AREAS.flatMap((area) => {
    const inArea = (review.items ?? [])
      .filter((it) => it.area === area.id)
      .sort((a, b) => LEVEL_RANK[a.level] - LEVEL_RANK[b.level]);
    if (inArea.length === 0) return [];
    const grant = review.areas?.find((a) => a.area === area.id)?.grant;
    return [{ ...area, items: inArea, level: inArea[0].level, grant }];
  });
}

/** The area's grant, coloured by how risky it is. */
function GrantBadge({ level, grant }: { level: HostLevel; grant?: HostGrant }) {
  return (
    <span
      title={LEVEL_LABEL[level]}
      className={`inline-flex shrink-0 items-center rounded-full border px-2 py-0.5 text-[11px] font-semibold uppercase tracking-wide ${TONE[level].badge}`}
    >
      {grant ? GRANT_LABEL[grant] : LEVEL_LABEL[level]}
      {grant && <span className="sr-only">, {LEVEL_LABEL[level]}</span>}
    </span>
  );
}

/** A row of chips, one per area the scenario touches, with how much of it the scenario can reach. */
export function HostAccessSummary({ review }: { review: HostReview }) {
  const groups = groupHostAccess(review);
  return (
    <ul className="flex flex-wrap gap-2" aria-label="Areas of your computer this scenario uses">
      {groups.map(({ id, title, Icon, level, grant }) => (
        <li
          key={id}
          title={LEVEL_LABEL[level]}
          className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium ${TONE[level].badge}`}
        >
          <Icon className="h-3.5 w-3.5" aria-hidden />
          {title}
          {grant && <span className="font-normal opacity-80">· {GRANT_LABEL[grant]}</span>}
          <span className="sr-only">, {LEVEL_LABEL[level]}</span>
        </li>
      ))}
    </ul>
  );
}

/** The state of the scenario, in a banner: its badge, one sentence, and for a contained scenario what that doesn't mean. */
export function ContainmentBanner({ review }: { review: HostReview }) {
  const tone = {
    contained: 'border-[var(--pass)]/30 bg-[var(--passt)]',
    more: 'border-[var(--flagf)]/45 bg-[var(--flagt)]',
    unsandboxed: 'border-[var(--fail)]/35 bg-[var(--failt)]',
  }[review.state];
  const ink = { contained: 'text-[var(--pass)]', more: 'text-[var(--flag)]', unsandboxed: 'text-[var(--fail)]' }[
    review.state
  ];
  return (
    <div className={`flex flex-wrap items-start gap-x-3 gap-y-1.5 rounded-lg border px-3.5 py-3 ${tone}`}>
      <ContainmentBadge state={review.state} tone="surface" />
      <div className={`min-w-0 flex-1 basis-60 text-sm ${ink}`}>
        <p className="font-medium">{stateSentence(review)}</p>
        {review.state === 'contained' && review.why === 'sandbox' && <SandboxLimitsLink className="mt-0.5 text-xs" />}
      </div>
    </div>
  );
}

/** Lists what a scenario does on this computer, grouped by area, so that each permission is easy to find. */
export function HostAccessList({ review }: { review: HostReview }) {
  const groups = groupHostAccess(review);
  if (groups.length === 0) {
    return (
      <div className="flex items-start gap-3 rounded-lg border border-[var(--line)] bg-[var(--well)] px-4 py-3">
        <ShieldCheck className="mt-0.5 h-5 w-5 shrink-0 text-[var(--pass)]" aria-hidden />
        <p className="text-[var(--ink2)]">
          It names nothing that it runs or reads on your computer. Its lab runs in containers or machines.
        </p>
      </div>
    );
  }
  return (
    <div className="space-y-3">
      <HostAccessSummary review={review} />
      <ul className="space-y-2.5" aria-label="What this scenario does on your computer">
        {groups.map(({ id, title, blurb, Icon, level, grant, items: areaItems }) => (
          <li key={id} className="rounded-lg border border-[var(--line)] bg-[var(--surface)]">
            <div className="flex items-center gap-3 px-3.5 pt-3 pb-2">
              <span className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-md ${TONE[level].tile}`}>
                <Icon className="h-4 w-4" aria-hidden />
              </span>
              <div className="min-w-0 flex-1">
                <h3 className="text-sm font-semibold leading-tight text-[var(--ink)]">{title}</h3>
                <p className="text-xs text-[var(--ink3)]">{blurb}</p>
              </div>
              <GrantBadge level={level} grant={grant} />
            </div>
            <ul className="space-y-2 px-3.5 pb-3 pl-[3.75rem]">
              {areaItems.map((it, i) => (
                <li key={i} className="text-sm text-[var(--ink2)]">
                  <div className="flex items-start gap-2">
                    <span className={`mt-[0.45rem] h-1.5 w-1.5 shrink-0 rounded-full ${TONE[it.level].dot}`} aria-hidden />
                    <p>
                      <span className="sr-only">{LEVEL_LABEL[it.level]}: </span>
                      {it.text}
                    </p>
                  </div>
                  {it.details && it.details.length > 0 && (
                    <ul className="mt-1.5 ml-3.5 space-y-0.5 rounded-md bg-[var(--well)] px-2.5 py-1.5 font-mono-tabular text-xs text-[var(--ink2)] break-all">
                      {it.details.map((d) => (
                        <li key={d}>{d}</li>
                      ))}
                    </ul>
                  )}
                </li>
              ))}
            </ul>
          </li>
        ))}
      </ul>
    </div>
  );
}
