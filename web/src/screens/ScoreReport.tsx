import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Download,
  FileText,
  Play,
  XCircle,
} from 'lucide-react';
import { apiClient } from '../api/client';
import type { Report, QuestionCheckResult, SessionRecord, VersionInfo } from '../api/types';
import { UrumiMark } from '../components/brand/UrumiMark';
import { BladeGauge, type BladeLayer } from '../components/brand/BladeGauge';
import { InlineMarkdown } from '../components/workbench/InlineMarkdown';
import {
  countReportErrors,
  effectiveCheckStatus,
  isQuestionIncomplete,
  isReportIncomplete,
} from '../components/workbench/questionStatus';
import { Badge } from '../components/ui/Badge';
import { StopLabButton } from '../components/KeptLabs';
import { Button } from '../components/ui/Button';
import { ThemeMenu } from '../theme/ThemeMenu';
import { formatClock } from '../components/workbench/WorkbenchHeader';

const DOMAIN_LAYER_COLORS = [1, 2, 3, 4, 5, 6].map((n) => `var(--topic${n})`);

const PDF_MAPPED_PUNCT = /[—–•·→←‘’“”…]/g;

function hasUnsupportedPDFChars(text?: string): boolean {
  if (!text) return false;
  const normalized = text.replace(PDF_MAPPED_PUNCT, '');
  for (const ch of normalized) {
    const code = ch.codePointAt(0) ?? 0;
    if (code !== 0x0a && code !== 0x09 && (code < 0x20 || code > 0xff)) {
      return true;
    }
  }
  return false;
}

/** Reports whether the score report contains characters outside the PDF's Western European font. */
export function reportHasUnsupportedPDFText(report: Report): boolean {
  if (
    hasUnsupportedPDFChars(report.packId) ||
    hasUnsupportedPDFChars(report.scenarioId) ||
    hasUnsupportedPDFChars(report.scenarioTitle) ||
    hasUnsupportedPDFChars(report.sessionId) ||
    hasUnsupportedPDFChars(report.mode)
  ) {
    return true;
  }
  for (const dom of report.domains ?? []) {
    if (hasUnsupportedPDFChars(dom.title || dom.domainId)) return true;
  }
  for (const q of report.questions ?? []) {
    if (hasUnsupportedPDFChars(q.title) || hasUnsupportedPDFChars(q.explanation)) return true;
    for (const chk of q.checks ?? []) {
      if (
        hasUnsupportedPDFChars(chk.description || chk.checkId) ||
        hasUnsupportedPDFChars(chk.ran) ||
        hasUnsupportedPDFChars(chk.expected) ||
        hasUnsupportedPDFChars(chk.got) ||
        hasUnsupportedPDFChars(chk.error)
      ) {
        return true;
      }
    }
  }
  return false;
}

export interface ScoreReportProps {
  sessionId: string;
  versionInfo: VersionInfo | null;
  onBackToLibrary: () => void;
  onPracticeQuestion: (packId: string, scenarioId: string, questionId: string) => Promise<void>;
  /** Whether this attempt's lab was kept and has not been stopped yet. */
  labKept: boolean;
  /** This attempt's session, when its lab could not be removed. */
  leftoverLab?: SessionRecord;
  onStopLab: (sessionId: string) => Promise<void>;
  onOpenAbout?: () => void;
}

function formatDurationMMSS(sec?: number): string {
  const s = Math.max(0, Math.round(sec ?? 0));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${String(m).padStart(2, '0')}:${String(rem).padStart(2, '0')}`;
}

export function ScoreReport({
  sessionId,
  versionInfo,
  onBackToLibrary,
  onPracticeQuestion,
  labKept,
  leftoverLab,
  onStopLab,
  onOpenAbout,
}: ScoreReportProps) {
  const [report, setReport] = useState<Report | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [expandedMap, setExpandedMap] = useState<Record<string, boolean>>({});
  const [practicingQid, setPracticingQid] = useState<string | null>(null);
  const [practiceError, setPracticeError] = useState<string | null>(null);
  const [exportingFmt, setExportingFmt] = useState<'pdf' | 'json' | 'md' | null>(null);
  const [exportError, setExportError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    apiClient
      .getSessionReport(sessionId)
      .then((rep) => {
        if (cancelled) return;
        setReport(rep);
        const initialExpanded: Record<string, boolean> = {};
        for (const q of rep.questions ?? []) {
          if (!q.passed) {
            initialExpanded[q.questionId] = true;
          }
        }
        setExpandedMap(initialExpanded);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : 'Unable to load score report');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [sessionId]);

  const handleExport = async (fmt: 'pdf' | 'json' | 'md') => {
    setExportingFmt(fmt);
    setExportError(null);
    try {
      const blob = await apiClient.exportSessionReport(sessionId, fmt);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `urumi-report-${sessionId}.${fmt}`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      setExportError(err instanceof Error ? err.message : 'Unable to export report');
    } finally {
      setExportingFmt(null);
    }
  };

  const handlePracticeOne = async (q: QuestionCheckResult) => {
    if (!report) return;
    setPracticingQid(q.questionId);
    setPracticeError(null);
    try {
      await onPracticeQuestion(report.packId, report.scenarioId || report.packId, q.questionId);
    } catch (err) {
      setPracticeError(err instanceof Error ? err.message : 'Unable to launch practice session');
      setPracticingQid(null);
    }
  };

  const toggleExpanded = (qid: string) => {
    setExpandedMap((prev) => ({ ...prev, [qid]: !prev[qid] }));
  };

  if (loading) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] text-[var(--ink2)] text-sm">
        Loading Score Report...
      </div>
    );
  }

  if (error || !report) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-[var(--ground)] p-6">
        <div className="max-w-md rounded-lg border border-[var(--line)] bg-[var(--surface)] p-6 space-y-4 text-center">
          <h1 className="font-display text-lg font-semibold text-[var(--ink)]">
            Score Report Unavailable
          </h1>
          <p className="text-sm text-[var(--ink2)]">{error ?? 'Report not found'}</p>
          <Button variant="primary" onClick={onBackToLibrary}>
            <ArrowLeft className="w-4 h-4" />
            Back to Library
          </Button>
        </div>
      </div>
    );
  }

  const pctRounded = Math.round(report.percentage);
  const incomplete = isReportIncomplete(report);
  const errorCount = countReportErrors(report);
  const pdfHasUnsupportedChars = reportHasUnsupportedPDFText(report);
  const domainLayers: BladeLayer[] = (report.domains ?? []).map((dom, idx) => ({
    id: dom.domainId,
    label: dom.title || dom.domainId,
    value: dom.score,
    color: DOMAIN_LAYER_COLORS[idx % DOMAIN_LAYER_COLORS.length],
  }));
  const passLinePoints = report.maxScore * (report.passingScore / 100);
  const generatedLabel = report.generatedAt
    ? new Date(report.generatedAt).toLocaleString()
    : 'Completed';

  return (
    <div className="min-h-screen bg-[var(--ground)] text-[var(--ink)]">
      {/* Persistent Top Header */}
      <header className="border-b border-[var(--line)] bg-[var(--surface)] px-6 py-3 flex items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <UrumiMark size={24} withWordmark className="text-[var(--ink)]" />
          <Button variant="secondary" size="sm" onClick={onBackToLibrary}>
            <ArrowLeft className="w-3.5 h-3.5" />
            Library
          </Button>
        </div>
        <div className="flex items-center gap-2">
          {versionInfo && (
            <button
              type="button"
              onClick={onOpenAbout}
              className="rounded px-2 py-0.5 text-xs font-mono-tabular border border-[var(--line)] bg-[var(--well)] text-[var(--ink2)] hover:text-[var(--ink)] cursor-pointer"
              title="About Urumi"
            >
              v{versionInfo.version.replace(/^v/, '')}
            </button>
          )}
          <ThemeMenu />
        </div>
      </header>

      {/* Full-bleed theme colour hero */}
      <section data-surface="hero" className="bg-[var(--hero)] text-on-hero px-6 py-10 lg:py-12">
        <div className="max-w-6xl mx-auto grid grid-cols-1 lg:grid-cols-[1fr_290px] gap-8 items-center">
          <div className="space-y-5">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={incomplete ? 'warn' : report.passed ? 'pass' : 'fail'}>
                {incomplete ? 'INCOMPLETE' : report.passed ? 'PASSED' : 'DID NOT PASS'}
              </Badge>
              {report.mode && (
                <Badge tone="navy" className="capitalize">
                  {report.mode} mode
                </Badge>
              )}
              <span className="text-xs font-mono-tabular text-on-hero/75">
                {report.schemaVersion} · {generatedLabel}
              </span>
            </div>

            <div>
              <div className="text-sm font-medium text-[var(--heroink)]">{report.scenarioTitle || report.packTitle}</div>
              <h1 className="mt-1 font-display text-4xl lg:text-5xl font-semibold tracking-tight">
                {incomplete
                  ? `Grading incomplete (${pctRounded}%)`
                  : report.passed
                    ? `Passed with ${pctRounded}%`
                    : `Scored ${pctRounded}% (Pass ${Math.round(report.passingScore)}%)`}
              </h1>
              <p className="mt-3 text-sm lg:text-base text-on-hero/85 max-w-2xl leading-relaxed">
                Earned{' '}
                <strong className="font-mono-tabular font-semibold">
                  {report.score} / {report.maxScore}
                </strong>{' '}
                points across{' '}
                <strong className="font-mono-tabular font-semibold">
                  {report.questions.length}
                </strong>{' '}
                {report.questions.length === 1 ? 'question' : 'questions'}. Pass threshold is{' '}
                <span className="font-mono-tabular">{report.passingScore}%</span>.
                {(report.timeTakenSec ?? 0) > 0 && (report.durationSec ?? 0) > 0 && (
                  <>
                    {' '}Took{' '}
                    <strong className="font-mono-tabular font-semibold">
                      {formatClock(report.timeTakenSec ?? 0)}
                    </strong>{' '}
                    of <span className="font-mono-tabular">{formatClock(report.durationSec ?? 0)}</span>
                    {(report.timeTakenSec ?? 0) > (report.durationSec ?? 0) && (
                      <>
                        ,{' '}
                        <span className="font-mono-tabular">
                          {formatClock((report.timeTakenSec ?? 0) - (report.durationSec ?? 0))}
                        </span>{' '}
                        over
                      </>
                    )}
                    .
                  </>
                )}
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-3 pt-1">
              <Button
                variant="hero-invert"
                size="md"
                disabled={exportingFmt !== null}
                onClick={() => void handleExport('pdf')}
              >
                <FileText className="w-4 h-4" />
                {exportingFmt === 'pdf' ? 'Rendering PDF...' : 'Export PDF'}
              </Button>
              <Button
                variant="hero-outline"
                size="md"
                disabled={exportingFmt !== null}
                onClick={() => void handleExport('json')}
              >
                <Download className="w-4 h-4" />
                {exportingFmt === 'json' ? 'Downloading...' : 'Export JSON'}
              </Button>
              <Button
                variant="hero-outline"
                size="md"
                disabled={exportingFmt !== null}
                onClick={() => void handleExport('md')}
              >
                <Download className="w-4 h-4" />
                {exportingFmt === 'md' ? 'Downloading...' : 'Export Markdown'}
              </Button>
            </div>
            {pdfHasUnsupportedChars && (
              <p className="flex items-start gap-1.5 text-xs text-on-hero/80 max-w-2xl">
                <AlertTriangle className="w-3.5 h-3.5 shrink-0 mt-0.5 text-[var(--herobrass)]" aria-hidden="true" />
                <span>
                  Some characters in this report are outside the PDF&apos;s Western European font and will appear as{' '}
                  <code className="font-mono">?</code>. Export Markdown or JSON for the full text.
                </span>
              </p>
            )}
            {exportError && (
              <p className="text-xs text-[var(--herofail)]" role="alert">
                {exportError}
              </p>
            )}
          </div>

          <div className="flex flex-col items-center">
            <BladeGauge
              layers={domainLayers}
              maxTotal={report.maxScore > 0 ? report.maxScore : 100}
              passLine={passLinePoints}
              passLabel={`Pass ${Math.round(report.passingScore)}%`}
              className="w-60 lg:w-72"
            />
          </div>
        </div>
      </section>

      <main className="max-w-6xl mx-auto px-6 py-10 space-y-10">
        {incomplete && (
          <div
            role="alert"
            className="flex items-start gap-3 rounded-md border border-[var(--flagf)]/55 bg-[var(--flagt)] px-4 py-3 text-sm text-[var(--flag)]"
          >
            <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
            <div>
              <span className="font-semibold">Grading incomplete: </span>
              {errorCount === 1
                ? '1 check could not run because of an error, so this result is marked incomplete.'
                : `${errorCount} checks could not run because of errors, so this result is marked incomplete.`}
            </div>
          </div>
        )}

        {labKept && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-[var(--line)] bg-[var(--surface)] px-4 py-3 text-sm">
            <span>
              This lab is still running because you chose to keep it. It stays after Urumi
              closes, until you stop it.
            </span>
            <StopLabButton sessionId={sessionId} onStopLab={onStopLab} variant="secondary" />
          </div>
        )}

        {leftoverLab && (
          <div className="flex flex-wrap items-start justify-between gap-3 rounded-md border border-[var(--flagf)]/45 bg-[var(--flagt)] px-4 py-3 text-sm">
            <div role="alert" className="flex min-w-0 flex-1 basis-80 items-start gap-2.5">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-[var(--flag)]" aria-hidden />
              <div className="min-w-0 space-y-1">
                <p>
                  <strong className="font-semibold">The lab could not be removed.</strong> Your score is saved, but parts
                  of the lab may still be running. Remove it here, or run{' '}
                  <code className="font-mono">urumi cleanup</code> in a terminal.
                </p>
                {leftoverLab.errorMessage && (
                  <p className="max-h-32 overflow-y-auto whitespace-pre-wrap break-words font-mono-tabular text-xs text-[var(--ink2)]">
                    {leftoverLab.errorMessage}
                  </p>
                )}
              </div>
            </div>
            <StopLabButton
              sessionId={sessionId}
              onStopLab={onStopLab}
              variant="secondary"
              label="Remove lab"
              busyLabel="Removing lab..."
            />
          </div>
        )}

        {practiceError && (
          <div
            role="alert"
            className="rounded-md border border-[var(--fail)]/40 bg-[var(--failt)] px-4 py-3 text-sm text-[var(--fail)]"
          >
            {practiceError}
          </div>
        )}

        {/* Where the points went */}
        <section className="space-y-4">
          <div className="flex items-baseline justify-between">
            <h2 className="font-display text-2xl font-semibold text-[var(--ink)]">
              Where the points went
            </h2>
            <span className="text-xs font-mono-tabular text-[var(--ink3)]">
              {report.domains.length} {report.domains.length === 1 ? 'domain' : 'domains'}
            </span>
          </div>

          <div className="rounded-lg border border-[var(--line)] bg-[var(--surface)] divide-y divide-[var(--line)]">
            {report.domains.map((dom, idx) => {
              const pct = Math.max(0, Math.min(100, dom.percentage));
              const domPassed = pct >= report.passingScore;
              return (
                <div key={dom.domainId} className="p-4 sm:p-5 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2.5">
                      <span
                        className="w-2.5 h-2.5 rounded-full shrink-0"
                        style={{
                          backgroundColor: DOMAIN_LAYER_COLORS[idx % DOMAIN_LAYER_COLORS.length],
                        }}
                      />
                      <span className="font-medium text-sm text-[var(--ink)]">
                        {dom.title || dom.domainId}
                      </span>
                    </div>
                    <div className="flex items-center gap-3 font-mono-tabular text-xs">
                      <span className="text-[var(--ink2)]">
                        {dom.score} / {dom.maxScore} pts
                      </span>
                      <span
                        className={`font-semibold ${
                          domPassed ? 'text-[var(--pass)]' : 'text-[var(--fail)]'
                        }`}
                      >
                        {Math.round(pct)}%
                      </span>
                    </div>
                  </div>
                  <div className="h-2.5 rounded-full bg-[var(--well)] overflow-hidden">
                    <div
                      className="h-full rounded-full transition-all"
                      style={{
                        width: `${pct}%`,
                        backgroundColor: DOMAIN_LAYER_COLORS[idx % DOMAIN_LAYER_COLORS.length],
                      }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        </section>

        {/* Question by question */}
        <section className="space-y-4">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <h2 className="font-display text-2xl font-semibold text-[var(--ink)]">
              Question by question
            </h2>
            <span className="text-xs text-[var(--ink3)]">
              Time bar includes a vertical marker at suggested pacing budget
            </span>
          </div>

          <div className="space-y-3">
            {report.questions.map((q, idx) => {
              const expanded = Boolean(expandedMap[q.questionId]);
              const spent = q.timeSpentSec ?? 0;
              const suggested = q.suggestedTimeSec ?? 0;
              const scaleMax = Math.max(suggested * 1.5, spent, 60);
              const spentPct = Math.min(100, (spent / scaleMax) * 100);
              const suggestedTickPct =
                suggested > 0 ? Math.min(100, (suggested / scaleMax) * 100) : null;
              const overBudget = suggested > 0 && spent > suggested;

              return (
                <div
                  key={q.questionId}
                  className="rounded-lg border border-[var(--line)] bg-[var(--surface)] overflow-hidden"
                >
                  <button
                    type="button"
                    onClick={() => toggleExpanded(q.questionId)}
                    aria-expanded={expanded}
                    className="w-full text-left px-5 py-4 hover:bg-[var(--well)]/45 transition-colors flex flex-col md:flex-row md:items-center justify-between gap-4 cursor-pointer"
                  >
                    <div className="flex items-start gap-3 min-w-0">
                      <span className="mt-0.5 text-[var(--ink3)] shrink-0">
                        {expanded ? (
                          <ChevronDown className="w-4 h-4" />
                        ) : (
                          <ChevronRight className="w-4 h-4" />
                        )}
                      </span>
                      <div className="min-w-0 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge tone={isQuestionIncomplete(q) ? 'warn' : q.passed ? 'pass' : 'fail'}>
                            {isQuestionIncomplete(q) ? 'Incomplete' : q.passed ? 'Pass' : 'Fail'}
                          </Badge>
                          <span className="font-mono-tabular text-xs text-[var(--ink3)]">
                            Q{idx + 1}
                          </span>
                          <Badge tone="neutral">{q.domain}</Badge>
                        </div>
                        <div className="font-display text-base font-semibold text-[var(--ink)] truncate">
                          {q.title}
                        </div>
                      </div>
                    </div>

                    <div className="flex flex-wrap sm:flex-nowrap items-center gap-5 shrink-0">
                      {/* Time spent bar + vertical suggested-time tick */}
                      <div className="w-44 space-y-1">
                        <div className="flex justify-between font-mono-tabular text-[11px] text-[var(--ink2)]">
                          <span>Time {formatDurationMMSS(spent)}</span>
                          {suggested > 0 && (
                            <span className="text-[var(--ink3)]">
                              Goal {formatDurationMMSS(suggested)}
                            </span>
                          )}
                        </div>
                        <div className="relative h-2 rounded-full bg-[var(--well)]">
                          <div
                            className={`h-full rounded-full ${
                              overBudget ? 'bg-[var(--flagf)]' : 'bg-[var(--fill)]'
                            }`}
                            style={{ width: `${Math.max(spent > 0 ? 4 : 0, spentPct)}%` }}
                          />
                          {suggestedTickPct !== null && (
                            <div
                              aria-hidden="true"
                              title={`Suggested pace: ${formatDurationMMSS(suggested)}`}
                              className="absolute -top-0.5 -bottom-0.5 w-0.5 bg-[var(--ink)]"
                              style={{ left: `${suggestedTickPct}%` }}
                            />
                          )}
                        </div>
                      </div>

                      <div className="text-right font-mono-tabular min-w-[76px]">
                        <div className="text-sm font-semibold text-[var(--ink)]">
                          {q.score} / {q.maxScore}
                        </div>
                        <div className="text-[11px] text-[var(--ink3)]">points</div>
                      </div>
                    </div>
                  </button>

                  {expanded && (
                    <div className="border-t border-[var(--line)] bg-[var(--ground)]/70 px-5 py-4 space-y-4">
                      {q.explanation && (
                        <div className="rounded border border-[var(--line)] bg-[var(--surface)] px-3.5 py-2.5 text-sm text-[var(--ink2)]">
                          <span className="font-semibold text-[var(--ink)]">Explanation: </span>
                          <InlineMarkdown content={q.explanation} />
                        </div>
                      )}

                      {q.checks && q.checks.length > 0 && (
                        <div className="space-y-2">
                          {q.checks.map((chk) => {
                            const status = effectiveCheckStatus(chk);
                            return (
                              <div
                                key={chk.checkId}
                                className={`rounded-md border px-3.5 py-3 text-xs space-y-2 ${
                                  status === 'passed'
                                    ? 'border-[var(--pass)]/30 bg-[var(--passt)]/35'
                                    : status === 'error'
                                      ? 'border-[var(--flagf)]/45 bg-[var(--flagt)]/50'
                                      : 'border-[var(--fail)]/30 bg-[var(--failt)]/40'
                                }`}
                              >
                                <div className="flex items-center justify-between gap-2">
                                  <span className="inline-flex items-center gap-1.5 font-medium text-[var(--ink)]">
                                    {status === 'passed' ? (
                                      <CheckCircle2 className="w-4 h-4 text-[var(--pass)] shrink-0" />
                                    ) : status === 'error' ? (
                                      <AlertTriangle className="w-4 h-4 text-[var(--flag)] shrink-0" />
                                    ) : (
                                      <XCircle className="w-4 h-4 text-[var(--fail)] shrink-0" />
                                    )}
                                    <span>
                                      {chk.description ? <InlineMarkdown content={chk.description} /> : chk.checkId}
                                    </span>
                                    {status === 'error' && <Badge tone="warn">Error</Badge>}
                                  </span>
                                  <span className="font-mono-tabular text-[var(--ink2)] shrink-0">
                                    {chk.score} / {chk.maxScore} · {chk.durationMs}ms
                                  </span>
                                </div>
                                <div className="grid gap-1 font-mono-tabular text-[11px] text-[var(--ink2)]">
                                  {chk.ran && (
                                    <div className="break-all">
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

                      <div className="flex justify-end">
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={practicingQid === q.questionId}
                          onClick={() => void handlePracticeOne(q)}
                        >
                          <Play className="w-3.5 h-3.5" />
                          {practicingQid === q.questionId ? 'Launching...' : 'Practice this one'}
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </section>
      </main>
    </div>
  );
}
