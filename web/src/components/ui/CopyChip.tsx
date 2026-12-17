import { useState } from 'react';
import { Check, Copy } from 'lucide-react';

export interface CopyChipProps {
  label?: string;
  value: string;
  darkSurface?: boolean;
  className?: string;
}

function useCopy(value: string) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard may be blocked outside secure contexts.
    }
  };

  return { copied, handleCopy };
}

/** Icon-only copy button, for a code block that already shows its text. */
export function CopyButton({ value, className = '' }: { value: string; className?: string }) {
  const { copied, handleCopy } = useCopy(value);
  return (
    <button
      type="button"
      onClick={handleCopy}
      title="Copy"
      aria-label={copied ? 'Copied' : 'Copy code'}
      className={`rounded p-1.5 text-[var(--tdim)] transition-colors hover:bg-[var(--tbar)] hover:text-[var(--tink)] cursor-pointer ${className}`}
    >
      {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
    </button>
  );
}

export function CopyChip({ label, value, darkSurface = false, className = '' }: CopyChipProps) {
  const { copied, handleCopy } = useCopy(value);

  return (
    <button
      type="button"
      onClick={handleCopy}
      title={`Copy ${value}`}
      className={`inline-flex items-center gap-2 rounded border px-2.5 py-1 text-left font-mono-tabular text-xs transition-colors cursor-pointer ${
        darkSurface
          ? 'bg-[var(--term)] border-[var(--tline)] text-[var(--tink)] hover:border-[var(--tmark)]'
          : 'bg-[var(--surface)] border-[var(--line)] text-[var(--ink)] hover:border-[var(--line2)]'
      } ${className}`}
    >
      {label && (
        <span className={darkSurface ? 'text-[var(--tdim)]' : 'text-[var(--ink3)]'}>{label}</span>
      )}
      <span className="truncate max-w-[260px]">{value}</span>
      {copied ? (
        <Check className="w-3.5 h-3.5 shrink-0 text-[var(--pass)]" />
      ) : (
        <Copy className={`w-3.5 h-3.5 shrink-0 ${darkSurface ? 'text-[var(--tdim)]' : 'text-[var(--ink3)]'}`} />
      )}
    </button>
  );
}
