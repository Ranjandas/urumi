import { ArrowUpRight, ShieldAlert, ShieldCheck, ShieldOff, ShieldX, type LucideIcon } from 'lucide-react';
import type { HostReview, HostState, SandboxStatus } from '../api/types';

/** Where the docs say what the sandbox keeps out, and what it doesn't. */
export const SANDBOX_LIMITS_URL = 'https://ranjandas.github.io/urumi/take-scenarios/add-packs/#what-the-sandbox-doesnt-stop';

/** Where the docs say what the sandbox needs, and how to turn it off. */
export const SANDBOX_NEEDS_URL = 'https://ranjandas.github.io/urumi/take-scenarios/add-packs/#what-the-sandbox-needs';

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

/** One sentence that says how contained the scenario is, and why. */
export function stateSentence(review: HostReview): string {
  switch (review.state) {
    case 'unsandboxed':
      return review.why === 'pack'
        ? 'This scenario turns Urumi’s sandbox off. Its commands can do anything you can.'
        : 'Urumi’s sandbox is off on this computer, so this scenario’s commands can do anything you can.';
    case 'more':
      return review.asks && review.asks.length > 0
        ? `This scenario can ${joinAnd(review.asks)}.`
        : 'Some of what this scenario does can expose your computer.';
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

function DocsLink({ href, children, className = '' }: { href: string; children: string; className?: string }) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noreferrer"
      className={`inline-flex items-center gap-0.5 font-medium underline decoration-current/40 underline-offset-2 hover:decoration-current ${className}`}
    >
      {children}
      <ArrowUpRight className="h-3 w-3" aria-hidden />
    </a>
  );
}

/**
 * A loud notice at the top of the library when the sandbox is off or can't run on this computer. It shows nothing
 * when the sandbox is on, so that people learn to notice it.
 */
export function SandboxStatusBanner({ status }: { status?: SandboxStatus }) {
  if (!status || status.state === 'on') return null;
  const off = status.state === 'off';
  const Icon = off ? ShieldOff : ShieldX;
  return (
    <div
      role="alert"
      className={`flex items-start gap-2.5 border-b px-5 py-3 text-xs ${
        off
          ? 'bg-[var(--failt)] text-[var(--ink)] border-[var(--fail)]/35'
          : 'bg-[var(--flagt)] text-[var(--ink)] border-[var(--flagf)]/45'
      }`}
    >
      <Icon className={`mt-px h-4 w-4 shrink-0 ${off ? 'text-[var(--fail)]' : 'text-[var(--flag)]'}`} aria-hidden />
      <div className="min-w-0 space-y-1">
        <p className={`font-semibold ${off ? 'text-[var(--fail)]' : 'text-[var(--flag)]'}`}>
          {off ? 'Urumi’s sandbox is off' : 'Urumi’s sandbox can’t run on this computer'}
        </p>
        {off ? (
          <p className="text-[var(--ink2)]">
            <code className="font-mono-tabular">URUMI_SANDBOX=off</code> is set, so scenarios’ commands can read and change
            any of your files and use the internet. Start Urumi without it to turn the sandbox back on.
          </p>
        ) : (
          <p className="text-[var(--ink2)]">
            {status.reason ? `${status.reason.replace(/\.$/, '')}. ` : ''}Scenarios that run commands on your computer
            won’t start. Scenarios that run only in containers or machines still work.
          </p>
        )}
        <DocsLink href={SANDBOX_NEEDS_URL} className={off ? 'text-[var(--fail)]' : 'text-[var(--flag)]'}>
          What the sandbox needs
        </DocsLink>
      </div>
    </div>
  );
}

/** On the start panel, why a scenario whose commands need the sandbox can't start on this computer. */
export function SandboxUnavailableNotice({ reason }: { reason?: string }) {
  return (
    <div
      role="alert"
      className="flex items-start gap-2 rounded-md border border-[var(--herofail)]/50 bg-[var(--herofailt)] px-3.5 py-2.5 text-xs text-[var(--herofail)]"
    >
      <ShieldX className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
      <div className="space-y-1">
        <p className="font-semibold">This scenario can’t start on this computer.</p>
        <p>
          Its commands run in Urumi’s sandbox, which can’t run here
          {reason ? `: ${reason.replace(/\.$/, '')}` : ''}. To run it without the sandbox, at your own risk, quit Urumi
          and start it again with <code className="font-mono-tabular">URUMI_SANDBOX=off</code>.{' '}
          <DocsLink href={SANDBOX_NEEDS_URL}>What the sandbox needs</DocsLink>
        </p>
      </div>
    </div>
  );
}
