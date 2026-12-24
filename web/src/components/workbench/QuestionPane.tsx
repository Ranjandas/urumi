import { useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  FileCode2,
  Flag,
  Lightbulb,
  Loader2,
  Play,
  SquareTerminal,
  XCircle,
} from 'lucide-react';
import type {
  AnswerRecord,
  DomainInfo,
  QuestionCheckResult,
  RenderedQuestion,
  SessionMode,
  TargetEndpoint,
} from '../../api/types';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { CopyChip } from '../ui/CopyChip';
import { Input, Textarea } from '../ui/Input';
import type { SaveState } from './answerSaver';
import { InlineMarkdown } from './InlineMarkdown';
import { MarkdownView } from './MarkdownView';
import { UnsavedFilesNotice } from './UnsavedFilesNotice';
import { effectiveCheckStatus, isQuestionIncomplete } from './questionStatus';
import {
  hasEditorCapability,
  hasTerminalCapability,
  selectDefaultEditorTarget,
  selectDefaultTerminalTarget,
} from './targetSelection';

export interface QuestionPaneProps {
  question: RenderedQuestion;
  index: number;
  totalQuestions: number;
  domains: DomainInfo[];
  mode: SessionMode;
  allowHints: boolean;
  allowLiveCheck?: boolean;
  answer: AnswerRecord | undefined;
  outputs: Record<string, unknown>;
  targets: Record<string, TargetEndpoint>;
  targetList?: TargetEndpoint[];
  saveStatus: SaveState['status'];
  checkResult?: QuestionCheckResult | null;
  checking?: boolean;
  checkError?: string | null;
  onUpdateAnswer: (
    patch: Partial<Pick<AnswerRecord, 'selected' | 'textAnswer' | 'flagged' | 'notes' | 'steps'>>,
    immediate?: boolean,
  ) => void;
  onRunCheck?: () => void;
  /** Files open in the editor with edits that a check would not see. */
  unsavedFiles?: string[];
  /** Saves those files. False means at least one was not saved. */
  onSaveFiles?: () => Promise<boolean>;
  onPrevious: () => void;
  onNext: () => void;
  onOpenFile?: (targetId: string, filePath: string) => void;
  onFocusTerminal?: (targetId: string) => void;
}

function extractFilePaths(text: string): string[] {
  const matches = text.match(/`([^`\s]+\.(?:tf|tfvars|hcl|yaml|yml|json|sh|txt|md|conf|ini))`/g);
  if (!matches) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const m of matches) {
    const cleaned = m.slice(1, -1);
    if (!seen.has(cleaned)) {
      seen.add(cleaned);
      out.push(cleaned);
    }
  }
  // Skip a short name when the full path to the same file is there too.
  return out.filter((p) => !out.some((other) => other.endsWith(`/${p}`))).slice(0, 3);
}

export function QuestionPane({
  question,
  index,
  totalQuestions,
  domains,
  mode,
  allowHints,
  allowLiveCheck = true,
  answer,
  outputs,
  targets,
  targetList,
  saveStatus,
  checkResult,
  checking = false,
  checkError,
  onUpdateAnswer,
  onRunCheck,
  unsavedFiles = [],
  onSaveFiles,
  onPrevious,
  onNext,
  onOpenFile,
  onFocusTerminal,
}: QuestionPaneProps) {
  const [hintsOpen, setHintsOpen] = useState(false);

  const domainTitle =
    domains.find((d) => d.id === question.domain)?.title ?? question.domain;
  const flagged = answer?.flagged ?? false;
  const selected = answer?.selected ?? [];
  const textAnswer = answer?.textAnswer ?? '';
  const notes = answer?.notes ?? '';
  const stepsState = question.steps?.map((_, i) => answer?.steps?.[i] ?? false) ?? [];

  const fileRefs = extractFilePaths(
    `${question.connectionHint ?? ''}\n${question.promptMarkdown}`,
  );
  const resolvedTargetList = targetList ?? Object.values(targets);
  const explicitTarget = question.target ? targets[question.target] : undefined;
  const terminalCandidate = explicitTarget ?? selectDefaultTerminalTarget(resolvedTargetList);
  const terminalTargetId =
    terminalCandidate && hasTerminalCapability(terminalCandidate)
      ? terminalCandidate.id
      : '';
  const editorCandidate = explicitTarget ?? selectDefaultEditorTarget(resolvedTargetList);
  const editorTargetId =
    editorCandidate && hasEditorCapability(editorCandidate)
      ? editorCandidate.id
      : '';

  const toggleSingleChoice = (optId: string) => {
    onUpdateAnswer({ selected: [optId] }, true);
  };

  const toggleMultiChoice = (optId: string) => {
    const next = selected.includes(optId)
      ? selected.filter((id) => id !== optId)
      : [...selected, optId];
    onUpdateAnswer({ selected: next }, true);
  };

  const toggleStep = (stepIdx: number) => {
    const next = [...stepsState];
    next[stepIdx] = !next[stepIdx];
    onUpdateAnswer({ steps: next }, true);
  };

  const visibleOutputs = Object.entries(outputs ?? {}).filter(
    ([, v]) => typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean',
  );

  return (
    <div className="flex flex-col h-full bg-[var(--surface)]">
      {/* Header Bar */}
      <div className="flex items-center justify-between gap-3 px-5 py-3 border-b border-[var(--line)]">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <Badge tone="accent">
            Question {index + 1} / {totalQuestions}
          </Badge>
          <span className="text-xs font-medium text-[var(--ink2)] truncate">
            {domainTitle}
          </span>
          <span className="font-mono-tabular text-xs text-[var(--ink3)]">
            • {question.weight} pts
          </span>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <span
            className={`text-[11px] font-mono-tabular ${
              saveStatus === 'failed' ? 'font-semibold text-[var(--fail)]' : 'text-[var(--ink3)]'
            }`}
          >
            {{ saving: 'Saving...', saved: 'Saved', failed: 'Not saved' }[saveStatus]}
          </span>
          <Button
            variant={flagged ? 'secondary' : 'ghost'}
            size="sm"
            onClick={() => onUpdateAnswer({ flagged: !flagged }, true)}
            className={flagged ? 'border-[var(--flagf)] bg-[var(--flagt)] text-[var(--flag)]' : ''}
          >
            <Flag className={`w-3.5 h-3.5 ${flagged ? 'fill-[var(--flagf)] text-[var(--flagline)]' : ''}`} />
            {flagged ? 'Flagged' : 'Flag'}
          </Button>
        </div>
      </div>

      {/* Scrollable Prompt & Inputs */}
      <div className="flex-1 overflow-y-auto px-7 py-6 space-y-7 [&>*]:max-w-[72ch]">
        <div>
          <h1 className="font-display text-2xl font-semibold tracking-tight text-[var(--ink)]">
            {question.title}
          </h1>

          {/* Deep Links + Copyable Outputs */}
          {(terminalTargetId || (editorTargetId && fileRefs.length > 0)) && (
            <div className="mt-3 flex flex-wrap items-center gap-2">
              {terminalTargetId && onFocusTerminal && (
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => onFocusTerminal(terminalTargetId)}
                >
                  <SquareTerminal className="w-3.5 h-3.5" />
                  Go to {targets[terminalTargetId]?.label ?? terminalTargetId}
                </Button>
              )}
              {editorTargetId &&
                onOpenFile &&
                fileRefs.map((filePath) => (
                  <Button
                    key={filePath}
                    variant="secondary"
                    size="sm"
                    onClick={() => onOpenFile(editorTargetId, filePath)}
                  >
                    <FileCode2 className="w-3.5 h-3.5" />
                    Open {filePath}
                  </Button>
                ))}
            </div>
          )}
          {visibleOutputs.length > 0 && (
            <details className="mt-3 text-xs text-[var(--ink2)]">
              <summary className="w-fit cursor-pointer select-none rounded hover:text-[var(--ink)]">
                Lab values ({visibleOutputs.length})
              </summary>
              <div className="mt-2 flex flex-wrap gap-2">
                {visibleOutputs.map(([k, v]) => (
                  <CopyChip key={k} label={k} value={String(v)} />
                ))}
              </div>
            </details>
          )}

          {question.connectionHint && (
            <div className="mt-3 rounded-md border border-[var(--line)] bg-[var(--ground)] px-3.5 py-2.5 text-xs">
              <MarkdownView content={question.connectionHint} />
            </div>
          )}
        </div>

        <MarkdownView content={question.promptMarkdown} pictureDir={question.promptDir} />

        {/* Self-Tracking Tickable Lab Steps */}
        {question.steps && question.steps.length > 0 && (
          <section className="border-t border-[var(--line)] pt-5 space-y-3">
            <div className="flex items-center justify-between">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]">
                Checklist
              </h2>
              <span className="text-[11px] text-[var(--ink3)]">
                Ticks are just for you. They aren&apos;t graded.
              </span>
            </div>
            <ul className="space-y-2">
              {question.steps.map((step, stepIdx) => {
                const checked = stepsState[stepIdx] ?? false;
                return (
                  <li key={stepIdx}>
                    <label className="flex items-start gap-2.5 cursor-pointer select-none">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleStep(stepIdx)}
                        className="mt-0.5 h-4 w-4 shrink-0 rounded border-[var(--line2)] accent-[var(--fill)] cursor-pointer"
                      />
                      <span
                        className={`text-sm leading-snug ${
                          checked ? 'line-through text-[var(--ink3)]' : 'text-[var(--ink)]'
                        }`}
                      >
                        <InlineMarkdown content={step} />
                      </span>
                    </label>
                  </li>
                );
              })}
            </ul>
          </section>
        )}

        {/* Objective Options (MCQ / MSQ) */}
        {(question.type === 'single_choice' || question.type === 'multi_choice') &&
          question.options && (
            <section className="space-y-2">
              <div className="text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]">
                {question.type === 'single_choice'
                  ? 'Select one answer'
                  : 'Select all that apply'}
              </div>
              <div className="space-y-2">
                {question.options.map((opt, optIdx) => {
                  const isPicked = selected.includes(opt.id);
                  const letter = String.fromCharCode(65 + optIdx);
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      aria-pressed={isPicked}
                      onClick={() =>
                        question.type === 'single_choice'
                          ? toggleSingleChoice(opt.id)
                          : toggleMultiChoice(opt.id)
                      }
                      className={`w-full text-left flex items-start gap-3 rounded-md border px-3.5 py-3 transition-colors cursor-pointer ${
                        isPicked
                          ? 'bg-[var(--tint)] border-[var(--fill)] text-[var(--ink)]'
                          : 'bg-[var(--surface)] border-[var(--line)] hover:border-[var(--line2)] hover:bg-[var(--well)]/60'
                      }`}
                    >
                      <span
                        className={`inline-flex items-center justify-center w-6 h-6 rounded text-xs font-mono-tabular font-semibold shrink-0 border ${
                          isPicked
                            ? 'bg-[var(--fill)] text-[var(--onfill)] border-[var(--fill)]'
                            : 'bg-[var(--well)] text-[var(--ink2)] border-[var(--line)]'
                        }`}
                      >
                        {letter}
                      </span>
                      <span className="text-sm leading-snug pt-0.5">
                        <InlineMarkdown content={opt.text} />
                      </span>
                    </button>
                  );
                })}
              </div>
            </section>
          )}

        {/* Short Answer */}
        {question.type === 'short_answer' && (
          <section className="space-y-1.5">
            <label
              htmlFor={`short-${question.id}`}
              className="block text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]"
            >
              Your answer
            </label>
            <Input
              id={`short-${question.id}`}
              value={textAnswer}
              onChange={(e) => onUpdateAnswer({ textAnswer: e.target.value })}
              placeholder="Enter response..."
              className="font-mono-tabular"
            />
          </section>
        )}

        {/* Practice Mode Hints */}
        {mode === 'practice' && allowHints && question.hints && question.hints.length > 0 && (
          <section className="rounded-md border border-[var(--line)] overflow-hidden">
            <button
              type="button"
              onClick={() => setHintsOpen((o) => !o)}
              className="w-full flex items-center justify-between px-3.5 py-2.5 bg-[var(--flagt)]/50 text-left text-xs font-medium text-[var(--flag)] cursor-pointer"
            >
              <span className="inline-flex items-center gap-2">
                <Lightbulb className="w-4 h-4 text-[var(--flagf)]" />
                Practice Hints ({question.hints.length})
              </span>
              <ChevronDown
                className={`w-4 h-4 transition-transform ${hintsOpen ? 'rotate-180' : ''}`}
              />
            </button>
            {hintsOpen && (
              <div className="p-3.5 space-y-2 border-t border-[var(--line)] bg-[var(--surface)]">
                {question.hints.map((hint, idx) => (
                  <div key={idx} className="text-xs text-[var(--ink2)]">
                    <MarkdownView content={hint} />
                  </div>
                ))}
              </div>
            )}
          </section>
        )}

        {/* Practice Mode Live Check Dock */}
        {mode === 'practice' && allowLiveCheck && onRunCheck && (
          <section
            aria-label="Practice verification check"
            className="rounded-md border border-[var(--line)] bg-[var(--well)]/40 p-3.5 space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <span className="text-xs font-semibold uppercase tracking-wider text-[var(--ink2)]">
                  Practice Check
                </span>
                {checkResult && (
                  <Badge
                    tone={
                      isQuestionIncomplete(checkResult)
                        ? 'warn'
                        : checkResult.passed
                          ? 'pass'
                          : 'fail'
                    }
                  >
                    {isQuestionIncomplete(checkResult)
                      ? 'Error'
                      : checkResult.passed
                        ? 'Passed'
                        : 'Failed'}{' '}
                    ·{' '}
                    <span className="font-mono-tabular">
                      {checkResult.score}/{checkResult.maxScore}
                    </span>
                  </Badge>
                )}
              </div>
              <Button
                type="button"
                variant={checkResult ? 'secondary' : 'primary'}
                size="sm"
                disabled={checking}
                onClick={onRunCheck}
              >
                {checking ? (
                  <>
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                    Checking...
                  </>
                ) : (
                  <>
                    <Play className="w-3.5 h-3.5" />
                    Run check
                  </>
                )}
              </Button>
            </div>

            {onSaveFiles && (
              <UnsavedFilesNotice
                role="status"
                files={unsavedFiles}
                saveLabel="Save and check"
                disabled={checking}
                failedHint="The editor shows why."
                onSave={async () => {
                  const saved = await onSaveFiles();
                  if (saved) onRunCheck();
                  return saved;
                }}
              >
                The check only sees what is saved in the lab.
              </UnsavedFilesNotice>
            )}

            {checkError && (
              <div className="rounded border border-[var(--fail)]/40 bg-[var(--failt)] px-3 py-2 text-xs text-[var(--fail)]">
                {checkError}
              </div>
            )}

            {checkResult && checkResult.checks && checkResult.checks.length > 0 && (
              <div className="space-y-2">
                {checkResult.checks.map((chk) => {
                  const status = effectiveCheckStatus(chk);
                  return (
                    <div
                      key={chk.checkId}
                      className={`rounded border px-3 py-2 text-xs space-y-1.5 ${
                        status === 'passed'
                          ? 'border-[var(--pass)]/30 bg-[var(--passt)]/35'
                          : status === 'error'
                            ? 'border-[var(--flagf)]/45 bg-[var(--flagt)]/50'
                            : 'border-[var(--fail)]/30 bg-[var(--failt)]/40'
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="flex items-center gap-1.5 font-medium text-[var(--ink)]">
                          {status === 'passed' ? (
                            <CheckCircle2 className="w-3.5 h-3.5 text-[var(--pass)] shrink-0" />
                          ) : status === 'error' ? (
                            <AlertTriangle className="w-3.5 h-3.5 text-[var(--flag)] shrink-0" />
                          ) : (
                            <XCircle className="w-3.5 h-3.5 text-[var(--fail)] shrink-0" />
                          )}
                          <span>
                            {chk.description ? <InlineMarkdown content={chk.description} /> : chk.checkId}
                          </span>
                          {status === 'error' && (
                            <Badge tone="warn">Error</Badge>
                          )}
                        </span>
                        <span className="font-mono-tabular text-[11px] text-[var(--ink2)] shrink-0">
                          {chk.score}/{chk.maxScore}
                        </span>
                      </div>
                      <div className="grid gap-1 font-mono-tabular text-[11px] text-[var(--ink2)]">
                        {chk.ran && (
                          <div className="truncate" title={chk.ran}>
                            <span className="text-[var(--ink3)]">Ran: </span>
                            {chk.ran}
                          </div>
                        )}
                        {chk.expected && (
                          <div className="break-all">
                            <span className="text-[var(--ink3)]">Expected: </span>
                            {chk.expected}
                          </div>
                        )}
                        {chk.got && (
                          <div className="break-all whitespace-pre-wrap">
                            <span className="text-[var(--ink3)]">Got: </span>
                            {chk.got}
                          </div>
                        )}
                        {chk.error && (
                          <div className={`break-all ${status === 'error' ? 'text-[var(--flag)]' : 'text-[var(--fail)]'}`}>
                            <span className="font-semibold">Error: </span>
                            {chk.error}
                          </div>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        )}

        {/* Private Candidate Notes */}
        <section className="space-y-1.5">
          <label
            htmlFor={`notes-${question.id}`}
            className="block text-xs font-semibold uppercase tracking-wider text-[var(--ink3)]"
          >
            Private notes (never graded)
          </label>
          <Textarea
            id={`notes-${question.id}`}
            rows={3}
            value={notes}
            onChange={(e) => onUpdateAnswer({ notes: e.target.value })}
            placeholder="Scratchpad for IPs, commands, or reminders..."
          />
        </section>
      </div>

      {/* Previous / Next Footer */}
      <footer className="shrink-0 flex items-center justify-between px-5 py-3 border-t border-[var(--line)] bg-[var(--ground)]">
        <Button variant="secondary" size="sm" disabled={index === 0} onClick={onPrevious}>
          <ChevronLeft className="w-4 h-4" />
          Previous
        </Button>
        <span className="text-xs font-mono-tabular text-[var(--ink3)]">
          {index + 1} of {totalQuestions}
        </span>
        <Button
          variant="primary"
          size="sm"
          disabled={index >= totalQuestions - 1}
          onClick={onNext}
        >
          Next
          <ChevronRight className="w-4 h-4" />
        </Button>
      </footer>
    </div>
  );
}
