import { ArrowUpRight, ShieldAlert, ShieldCheck, ShieldOff, type LucideIcon } from 'lucide-react';
import type { HostReview, HostState } from '../api/types';

/** Where the docs say what the sandbox keeps out, and what it doesn't. */
export const SANDBOX_LIMITS_URL = 'https://ranjandas.github.io/urumi/take-exams/add-exams/#what-the-sandbox-doesnt-stop';

interface StateInfo {
  label: string;
  Icon: LucideIcon;
  /** On the page's own surfaces, such as a dialog. */
  surface: string;
  /** On the start panel's coloured background. */
  hero: string;
  /** In a library row. */
  row: string;
}

/** Each state's name, icon and colours, all from the theme, so that every palette and dark mode work. */
export const STATE: Record<HostState, StateInfo> = {
  contained: {
    label: 'Contained',
    Icon: ShieldCheck,
    surface: 'bg-[var(--passt)] text-[var(--pass)] border-[var(--pass)]/30',
    hero: 'bg-[var(--heropasst)] text-[var(--heropass)] border-[var(--heropass)]/40',
    row: 'text-[var(--pass)]',
  },
  more: {
    label: 'Asks for more',
    Icon: ShieldAlert,
    surface: 'bg-[var(--flagt)] text-[var(--flag)] border-[var(--flagf)]/45',
    hero: 'bg-[var(--heroflagt)] text-[var(--heroflag)] border-[var(--herowarn)]/60',
    row: 'bg-[var(--flagt)] text-[var(--flag)] border-[var(--flagf)]/45',
  },
  unsandboxed: {
    label: 'Unsandboxed',
    Icon: ShieldOff,
    surface: 'bg-[var(--failt)] text-[var(--fail)] border-[var(--fail)]/35',
    hero: 'bg-[var(--herofailt)] text-[var(--herofail)] border-[var(--herofail)]/50',
    row: 'bg-[var(--failt)] text-[var(--fail)] border-[var(--fail)]/35',
  },
};

/** Joins words as a sentence does: a, b and c. */
function joinAnd(words: string[]): string {
  if (words.length <= 1) return words.join('');
  return `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;
}

/** One sentence that says how contained the exam is, and why. */
export function stateSentence(review: HostReview): string {
  switch (review.state) {
    case 'unsandboxed':
      return review.why === 'pack'
        ? 'This exam turns Urumi’s sandbox off. Its commands can do anything you can.'
        : 'Urumi’s sandbox is off on this computer, so this exam’s commands can do anything you can.';
    case 'more':
      return review.asks && review.asks.length > 0
        ? `This exam can ${joinAnd(review.asks)}.`
        : 'Some of what this exam does can expose your computer.';
    default:
      return review.why === 'sandbox'
        ? 'Its commands run in Urumi’s sandbox, kept to the lab’s own files and to this computer.'
        : 'It runs only in containers or machines.';
  }
}

/** A pill with the state's icon and name. */
export function ContainmentBadge({ state, tone }: { state: HostState; tone: 'surface' | 'hero' }) {
  const { label, Icon } = STATE[state];
  return (
    <span
      className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-semibold ${STATE[state][tone]}`}
    >
      <Icon className="h-3.5 w-3.5" aria-hidden />
      {label}
    </span>
  );
}

/**
 * The state in a library row. Contained is a quiet shield, so that the rows that ask for more stand out. A selected
 * row is filled with the accent, so there the mark takes the row's own colour.
 */
export function ContainmentMark({ state, selected }: { state: HostState; selected: boolean }) {
  const { label, Icon } = STATE[state];
  if (state === 'contained') {
    return (
      <span title={label} className={`inline-flex ${selected ? 'text-[var(--onfill)]/85' : STATE.contained.row}`}>
        <Icon className="h-3.5 w-3.5" aria-hidden />
        <span className="sr-only">{label}</span>
      </span>
    );
  }
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-full border px-1.5 py-px text-[11px] font-semibold ${
        selected ? 'border-[var(--onfill)]/40 bg-[var(--onfill)]/15 text-[var(--onfill)]' : STATE[state].row
      }`}
    >
      <Icon className="h-3 w-3" aria-hidden />
      {label}
    </span>
  );
}

/** A link to what the sandbox doesn't stop, so that "Contained" is never read as "safe". */
export function SandboxLimitsLink({ className = '' }: { className?: string }) {
  return (
    <a
      href={SANDBOX_LIMITS_URL}
      target="_blank"
      rel="noreferrer"
      className={`inline-flex items-center gap-0.5 underline decoration-current/40 underline-offset-2 hover:decoration-current ${className}`}
    >
      What the sandbox doesn’t stop
      <ArrowUpRight className="h-3 w-3" aria-hidden />
    </a>
  );
}
