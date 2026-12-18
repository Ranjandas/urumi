import { Clock, Pause, Server } from 'lucide-react';
import type { SessionMode, SessionState, VersionInfo } from '../../api/types';
import { UrumiMark } from '../brand/UrumiMark';
import { Button } from '../ui/Button';
import { ThemeMenu } from '../../theme/ThemeMenu';

export interface WorkbenchHeaderProps {
  title: string;
  mode: SessionMode;
  profile: string;
  state: SessionState;
  durationSeconds: number;
  remainingSeconds: number;
  breaksUsed: number;
  maxBreaks: number;
  versionInfo: VersionInfo | null;
  onOpenEnvironment: () => void;
  onTakeBreak: () => void;
  onOpenSubmit: () => void;
  onOpenAbout?: () => void;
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
  versionInfo,
  onOpenEnvironment,
  onTakeBreak,
  onOpenSubmit,
  onOpenAbout,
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
        className={`flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 border-b ${
          isStrict
            ? 'bg-[var(--hero)] text-on-hero border-on-hero/20'
            : 'bg-[var(--surface)] text-[var(--ink)] border-[var(--line)]'
        }`}
      >
        <div className="flex items-center gap-3 min-w-0">
          <UrumiMark
            size={26}
            className={isStrict ? 'text-on-hero shrink-0' : 'text-[var(--ink)] shrink-0'}
          />
          <div className="min-w-0">
            <div className="font-display text-sm lg:text-base font-semibold truncate">
              {title}
            </div>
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
          </div>
        </div>

        <div className="flex items-center gap-2">
          <div
            aria-label="Remaining time"
            className={`inline-flex items-center gap-1.5 rounded-md border px-3 py-1 font-mono-tabular text-sm font-semibold transition-colors ${clockBadgeClass}`}
          >
            <Clock className="w-3.5 h-3.5" />
            <span>{formatClock(remainingSeconds)}</span>
          </div>

          <Button
            variant={isStrict ? 'hero-outline' : 'secondary'}
            size="sm"
            onClick={onOpenEnvironment}
          >
            <Server className="w-3.5 h-3.5" />
            <span className="hidden sm:inline">Environment</span>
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
              <span className="hidden sm:inline">
                Break ({maxBreaks - breaksUsed}/{maxBreaks})
              </span>
            </Button>
          )}

          {versionInfo && (
            <button
              type="button"
              onClick={onOpenAbout}
              className={`hidden md:inline-flex rounded px-2 py-1 text-[11px] font-mono-tabular border cursor-pointer ${
                isStrict
                  ? 'border-on-hero/25 bg-on-hero/10 text-on-hero hover:bg-on-hero/20'
                  : 'border-[var(--line)] bg-[var(--well)] text-[var(--ink2)] hover:text-[var(--ink)]'
              }`}
            >
              v{versionInfo.version.replace(/^v/, '')}
            </button>
          )}

          <ThemeMenu variant={isStrict ? 'hero-outline' : 'ghost'} />

          <Button
            variant={isStrict ? 'hero-invert' : 'primary'}
            size="sm"
            onClick={onOpenSubmit}
          >
            Submit
          </Button>
        </div>
      </div>

      {/* Hairline Time-Progress Rail */}
      <div className="h-[3px] w-full bg-[var(--well)] overflow-hidden">
        <div
          className="h-full transition-all duration-500 ease-linear"
          style={{ width: `${progressPct}%`, backgroundColor: progressColor }}
        />
      </div>
    </header>
  );
}
