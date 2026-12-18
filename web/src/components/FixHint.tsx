import { useState } from 'react';
import { Check, Copy, Terminal } from 'lucide-react';

/** Splits a hint into plain text and the commands it puts in backticks. */
export function splitHint(hint: string): { text: string; command: boolean }[] {
  const pieces = hint.split('`');
  // An unmatched backtick means the hint isn't marked up: show it as it is.
  if (pieces.length % 2 === 0) {
    return [{ text: hint, command: false }];
  }
  return pieces
    .map((text, i) => ({ text, command: i % 2 === 1 }))
    .filter((part) => part.text !== '');
}

function CommandChip({ command }: { command: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      title={`Copy ${command}`}
      aria-label={copied ? `Copied ${command}` : `Copy ${command}`}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(command);
          setCopied(true);
          window.setTimeout(() => setCopied(false), 1500);
        } catch {
          // Clipboard may be blocked outside secure contexts.
        }
      }}
      className="mx-0.5 inline-flex items-center gap-1 rounded border border-[var(--tline)] px-1.5 py-px align-baseline font-mono-tabular text-[var(--tmark)] transition-colors hover:border-[var(--tmark)] cursor-pointer"
    >
      <code>{command}</code>
      {copied ? (
        <Check className="w-3 h-3 shrink-0 text-[var(--pass)]" />
      ) : (
        <Copy className="w-3 h-3 shrink-0 text-[var(--tdim)]" />
      )}
    </button>
  );
}

/** How to fix a failed check, shown once, with a copy button on each command. */
export function FixHint({ hint }: { hint: string }) {
  return (
    <div className="flex items-start gap-2 rounded bg-[var(--term)] border border-[var(--tline)] px-3 py-2 text-xs leading-relaxed text-[var(--tink)]">
      <Terminal className="w-3.5 h-3.5 mt-0.5 text-[var(--tmark)] shrink-0" aria-hidden="true" />
      <p className="min-w-0 break-words">
        {splitHint(hint).map((part, i) =>
          part.command ? <CommandChip key={i} command={part.text} /> : <span key={i}>{part.text}</span>,
        )}
      </p>
    </div>
  );
}
