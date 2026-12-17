import type { ReactNode } from 'react';

export type BadgeTone = 'neutral' | 'accent' | 'pass' | 'fail' | 'warn' | 'navy';

const TONE_CLASSES: Record<BadgeTone, string> = {
  neutral: 'bg-[var(--well)] text-[var(--ink2)] border-[var(--line)]',
  accent: 'bg-[var(--tint)] text-[var(--accent)] border-[var(--fill)]/25',
  pass: 'bg-[var(--passt)] text-[var(--pass)] border-[var(--pass)]/25',
  fail: 'bg-[var(--failt)] text-[var(--fail)] border-[var(--fail)]/25',
  warn: 'bg-[var(--flagt)] text-[var(--flag)] border-[var(--flagf)]/45',
  navy: 'bg-[var(--term)] text-[var(--tink)] border-[var(--tline)]',
};

export interface BadgeProps {
  tone?: BadgeTone;
  children: ReactNode;
  className?: string;
}

export function Badge({ tone = 'neutral', children, className = '' }: BadgeProps) {
  return (
    <span
      className={`inline-flex items-center gap-1 rounded px-2 py-0.5 text-xs font-medium border ${TONE_CLASSES[tone]} ${className}`}
    >
      {children}
    </span>
  );
}
