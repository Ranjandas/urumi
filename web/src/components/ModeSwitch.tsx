import { useRef, type KeyboardEvent } from 'react';
import { GraduationCap, Timer } from 'lucide-react';
import type { SessionMode } from '../api/types';

export interface ModeSwitchProps {
  value: SessionMode;
  onChange: (mode: SessionMode) => void;
  practiceEnabled: boolean;
  strictEnabled: boolean;
  disabled?: boolean;
}

const MODES: { mode: SessionMode; label: string; summary: string; Icon: typeof Timer }[] = [
  {
    mode: 'practice',
    label: 'Practice',
    summary: 'Check your work as you go, open hints, and take as long as you need: nothing is submitted for you.',
    Icon: GraduationCap,
  },
  {
    mode: 'strict',
    label: 'Strict',
    summary: 'Like the real thing: the clock counts down and submits at zero, with no checks and no hints.',
    Icon: Timer,
  },
];

/** The default mode for a scenario: practice when it allows it, otherwise strict. */
export function defaultMode(practiceEnabled: boolean, strictEnabled: boolean): SessionMode {
  return practiceEnabled || !strictEnabled ? 'practice' : 'strict';
}

/**
 * Chooses how to run a scenario, on the hero band above the Start button. Each choice says in one line what it
 * changes, so nobody turns off hints and checks without knowing.
 */
export function ModeSwitch({ value, onChange, practiceEnabled, strictEnabled, disabled = false }: ModeSwitchProps) {
  const refs = useRef<Record<string, HTMLButtonElement | null>>({});
  const allowed = (mode: SessionMode) => (mode === 'practice' ? practiceEnabled : strictEnabled);
  const current = MODES.find((m) => m.mode === value) ?? MODES[0];

  // Arrow keys move between the choices, as in any radio group.
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    const next = MODES.find((m) => m.mode !== value && allowed(m.mode));
    if (!next || disabled) return;
    e.preventDefault();
    onChange(next.mode);
    refs.current[next.mode]?.focus();
  };

  return (
    <div className="space-y-1.5">
      <div
        role="radiogroup"
        aria-label="Mode"
        onKeyDown={onKeyDown}
        className="inline-flex rounded-md border border-on-hero/25 bg-on-hero/5 p-0.5"
      >
        {MODES.map(({ mode, label, Icon }) => {
          const checked = mode === value;
          const off = !allowed(mode);
          return (
            <button
              key={mode}
              ref={(el) => {
                refs.current[mode] = el;
              }}
              type="button"
              role="radio"
              aria-checked={checked}
              tabIndex={checked ? 0 : -1}
              disabled={disabled || off}
              title={off ? `This scenario doesn't allow ${label.toLowerCase()} mode` : undefined}
              onClick={() => onChange(mode)}
              className={`inline-flex items-center gap-1.5 rounded-[5px] px-3.5 py-1.5 text-sm font-medium transition-colors cursor-pointer disabled:cursor-not-allowed ${
                checked
                  ? 'bg-on-hero text-[var(--hero)] shadow-xs'
                  : 'text-on-hero/80 hover:bg-on-hero/10 disabled:opacity-45 disabled:hover:bg-transparent'
              }`}
            >
              <Icon className="w-3.5 h-3.5" aria-hidden />
              {label}
            </button>
          );
        })}
      </div>
      <p className="text-xs text-on-hero/75 max-w-md" aria-live="polite">
        {current.summary}
      </p>
    </div>
  );
}
