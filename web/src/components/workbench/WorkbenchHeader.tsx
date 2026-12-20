import { Clock, Pause, Server } from 'lucide-react';
import type { SessionMode, SessionState } from '../../api/types';
import { UrumiMark } from '../brand/UrumiMark';
import { Button } from '../ui/Button';
import { ThemeMenu } from '../../theme/ThemeMenu';
import { ZenIcon } from '../brand/ZenIcon';
import { FullscreenButton } from '../ui/fullscreen';

export interface WorkbenchHeaderProps {
  title: string;
  mode: SessionMode;
  profile: string;
  state: SessionState;
  durationSeconds: number;
  remainingSeconds: number;
  breaksUsed: number;
  maxBreaks: number;
  onOpenEnvironment: () => void;
  onTakeBreak: () => void;
  onOpenSubmit: () => void;
  /** Zen Mode is on: the header becomes a thin strip. */
  zen?: boolean;
  onToggleZen?: () => void;
}

export function formatClock(totalSeconds: number): string {
  const clamped = Math.max(0, Math.floor(totalSeconds));
  const hrs = Math.floor(clamped / 3600);
  const mins = Math.floor((clamped % 3600) / 60);
  const secs = clamped % 60;
  if (hrs > 0) {
    return `${hrs}:${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
  }
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
}

export function WorkbenchHeader({
  title,
  mode,
  profile,
  state,
  durationSeconds,
  remainingSeconds,
  breaksUsed,
  maxBreaks,
  onOpenEnvironment,
  onTakeBreak,
  onOpenSubmit,
  zen = false,
  onToggleZen,
}: WorkbenchHeaderProps) {
  const isStrict = mode === 'strict';

  // Shift clock hue at 15 min (<= 900s) and 5 min (<= 300s).
  const isCritical = remainingSeconds <= 300;
  const isWarning = !isCritical && remainingSeconds <= 900;

  const progressPct =
    durationSeconds > 0
      ? Math.max(0, Math.min(100, (remainingSeconds / durationSeconds) * 100))
      : 0;

  const canTakeBreak =
    isStrict && state === 'active' && maxBreaks > 0 && breaksUsed < maxBreaks;

  const clockBadgeClass = isCritical
    ? 'bg-[var(--urgent)] text-white border-[var(--herofail)]/50'
    : isWarning
      ? 'bg-[var(--flagf)] text-[var(--shade)] border-[var(--flagline)]/30'
      : isStrict
        ? 'bg-on-hero/10 text-on-hero border-on-hero/25'
        : 'bg-[var(--well)] text-[var(--ink)] border-[var(--line)]';

  const progressColor = isCritical
    ? 'var(--urgent)'
    : isWarning
      ? 'var(--flagf)'
      : isStrict
        ? 'var(--heropass)'
        : 'var(--fill)';

  return (
    <header data-surface={isStrict ? 'hero' : undefined} className="shrink-0">
      <div
        className={`flex items-center justify-between border-b ${
          zen ? 'gap-2 px-3 py-1' : 'flex-wrap gap-3 px-4 py-2.5'
        } ${
          isStrict
            ? 'bg-[var(--hero)] text-on-hero border-on-hero/20'
            : 'bg-[var(--surface)] text-[var(--ink)] border-[var(--line)]'
        }`}
      >
        <div className="flex items-center gap-3 min-w-0">
          <UrumiMark
            size={zen ? 18 : 26}
            className={isStrict ? 'text-on-hero shrink-0' : 'text-[var(--ink)] shrink-0'}
          />
          <div className="min-w-0">
            <div
              className={`font-display font-semibold truncate ${
                zen ? 'text-xs' : 'text-sm lg:text-base'
              }`}
            >
              {title}
            </div>
            {!zen && (
              <div
                className={`text-[11px] font-mono-tabular flex items-center gap-2 ${
                  isStrict ? 'text-on-hero/80' : 'text-[var(--ink2)]'
                }`}
              >
                <span className="uppercase tracking-wider font-semibold">
                  {isStrict ? 'Strict mode' : 'Practice mode'}
                </span>
                <span>•</span>
                <span>profile: {profile}</span>
              </div>
            )}
          </div>
        </div>

        <div className={`flex items-center ${zen ? 'gap-1.5' : 'gap-2'}`}>
          <div
            aria-label="Remaining time"
            className={`inline-flex items-center gap-1.5 rounded-md border font-mono-tabular font-semibold transition-colors ${
              zen ? 'px-2 py-0.5 text-xs' : 'px-3 py-1 text-sm'
            } ${clockBadgeClass}`}
          >
            <Clock className="w-3.5 h-3.5" />
            <span>{formatClock(remainingSeconds)}</span>
          </div>

          <Button
            variant={isStrict ? 'hero-outline' : 'secondary'}
            size="sm"
            onClick={onOpenEnvironment}
            aria-label={zen ? 'Environment' : undefined}
            title={zen ? 'Environment' : undefined}
          >
            <Server className="w-3.5 h-3.5" />
            {!zen && <span className="hidden sm:inline">Environment</span>}
          </Button>

          {isStrict && maxBreaks > 0 && (
            <Button
              variant="hero-outline"
              size="sm"
              disabled={!canTakeBreak}
              onClick={onTakeBreak}
              title={
                canTakeBreak
                  ? `Pause for break (${maxBreaks - breaksUsed} left)`
                  : 'No breaks remaining'
              }
            >
              <Pause className="w-3.5 h-3.5" />
              {!zen && (
                <span className="hidden sm:inline">
                  Break ({maxBreaks - breaksUsed}/{maxBreaks})
                </span>
              )}
            </Button>
          )}

          {onToggleZen && (
            <button
              type="button"
              onClick={onToggleZen}
              aria-pressed={zen}
              title={zen ? 'Leave Zen mode: show the full workbench' : 'Zen mode: hide the extras and keep the work'}
              className={`inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-xs font-medium cursor-pointer transition-colors ${
                zen
                  ? isStrict
                    ? 'border-on-hero/40 bg-on-hero/15 text-on-hero'
                    : 'border-[var(--accent)]/40 bg-[var(--tint)] text-[var(--accent)]'
                  : isStrict
                    ? 'border-on-hero/35 text-on-hero hover:bg-on-hero/10'
                    : 'border-transparent text-[var(--ink2)] hover:bg-[var(--well)] hover:text-[var(--ink)]'
              }`}
            >
              <ZenIcon className="w-4 h-4" />
              <span>Zen</span>
            </button>
          )}

          {!zen && <ThemeMenu variant={isStrict ? 'hero-outline' : 'ghost'} />}

          <Button
            variant={isStrict ? 'hero-invert' : 'primary'}
            size="sm"
            onClick={onOpenSubmit}
          >
            Submit
          </Button>

          <FullscreenButton variant={isStrict ? 'hero-outline' : 'ghost'} />
        </div>
      </div>

      {/* Hairline Time-Progress Rail */}
      <div className={`${zen ? 'h-[2px]' : 'h-[3px]'} w-full bg-[var(--well)] overflow-hidden`}>
        <div
          className="h-full transition-all duration-500 ease-linear"
          style={{ width: `${progressPct}%`, backgroundColor: progressColor }}
        />
      </div>
    </header>
  );
}
