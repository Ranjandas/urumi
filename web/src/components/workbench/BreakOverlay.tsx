import { useState } from 'react';
import { Play } from 'lucide-react';
import { UrumiMark } from '../brand/UrumiMark';
import { BladeGauge } from '../brand/BladeGauge';
import { Button } from '../ui/Button';
import { formatClock } from './WorkbenchHeader';

export interface BreakOverlayProps {
  title: string;
  breakRemainingSeconds: number;
  totalBreakSeconds: number;
  breaksUsed: number;
  maxBreaks: number;
  onResume: () => Promise<void>;
}

export function BreakOverlay({
  title,
  breakRemainingSeconds,
  totalBreakSeconds,
  breaksUsed,
  maxBreaks,
  onResume,
}: BreakOverlayProps) {
  const [resuming, setResuming] = useState(false);

  const safeTotal = totalBreakSeconds > 0 ? totalBreakSeconds : 15 * 60;
  const pct = Math.max(0, Math.min(100, (breakRemainingSeconds / safeTotal) * 100));

  const handleResume = async () => {
    setResuming(true);
    try {
      await onResume();
    } finally {
      setResuming(false);
    }
  };

  return (
    <div
      data-surface="hero"
      role="dialog"
      aria-modal="true"
      aria-label="Scheduled exam break"
      className="fixed inset-0 z-50 flex flex-col items-center justify-center bg-[var(--hero)] text-on-hero p-8"
    >
      <div className="max-w-md w-full text-center space-y-6">
        <div className="flex justify-center">
          <UrumiMark size={32} withWordmark className="text-on-hero" />
        </div>

        <div>
          <p className="text-xs uppercase tracking-wider text-on-hero/70">{title}</p>
          <h1 className="mt-1 font-display text-3xl font-semibold">Exam clock paused</h1>
          <p className="mt-1.5 text-sm text-on-hero/80">
            Your workspace is hidden during the break ({breaksUsed} / {maxBreaks} breaks used).
          </p>
        </div>

        <div className="flex justify-center py-2">
          <BladeGauge
            className="w-44 h-auto"
            fillPercent={pct}
            fillColor="var(--topic1)"
          />
        </div>

        <div className="font-mono-tabular text-4xl font-semibold tracking-tight">
          {formatClock(breakRemainingSeconds)}
        </div>

        <Button
          variant="hero-invert"
          size="lg"
          disabled={resuming}
          onClick={() => void handleResume()}
        >
          <Play className="w-4 h-4 fill-current" />
          {resuming ? 'Resuming...' : 'Resume exam'}
        </Button>
      </div>
    </div>
  );
}
