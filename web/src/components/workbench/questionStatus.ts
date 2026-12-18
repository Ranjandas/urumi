import type {
  AnswerRecord,
  CheckResult,
  CheckStatus,
  ExamReport,
  QuestionCheckResult,
  RenderedQuestion,
  SessionMode,
} from '../../api/types';

export function effectiveCheckStatus(chk: CheckResult): CheckStatus {
  if (chk.status === 'passed' || chk.status === 'failed' || chk.status === 'error') {
    return chk.status;
  }
  if (chk.passed) return 'passed';
  if (chk.error && chk.error.trim().length > 0) return 'error';
  return 'failed';
}

export function isQuestionIncomplete(q: QuestionCheckResult): boolean {
  if (q.incomplete || (q.errorCount ?? 0) > 0 || q.status === 'error') {
    return true;
  }
  return Boolean(q.checks?.some((c) => effectiveCheckStatus(c) === 'error'));
}

export function countReportErrors(report: ExamReport): number {
  if ((report.errorCount ?? 0) > 0) {
    return report.errorCount ?? 0;
  }
  let count = 0;
  for (const q of report.questions ?? []) {
    if ((q.errorCount ?? 0) > 0) {
      count += q.errorCount ?? 0;
      continue;
    }
    for (const c of q.checks ?? []) {
      if (effectiveCheckStatus(c) === 'error') {
        count++;
      }
    }
  }
  return count;
}

export function isReportIncomplete(report: ExamReport): boolean {
  return Boolean(report.incomplete || countReportErrors(report) > 0 || report.questions?.some(isQuestionIncomplete));
}

/**
 * Whether the candidate has answered a question or, for a lab, opened it. Lab work happens in the
 * lab, so the workbench can't tell whether it was done.
 */
export function isQuestionTouched(
  q: RenderedQuestion,
  ans: AnswerRecord | undefined,
  visited: boolean,
): boolean {
  switch (q.type) {
    case 'single_choice':
    case 'multi_choice':
      return (ans?.selected?.length ?? 0) > 0;
    case 'short_answer':
      return (ans?.textAnswer?.trim().length ?? 0) > 0;
    default:
      return visited || (ans?.steps?.some(Boolean) ?? false) || !!ans?.notes?.trim();
  }
}

export interface QuestionStatus {
  label: string;
  tone: 'pass' | 'fail' | 'warn' | 'accent' | 'neutral';
}

/** The submit dialog's label for a question. In strict mode it never shows a check result. */
export function questionStatus(
  q: RenderedQuestion,
  mode: SessionMode,
  touched: boolean,
  check: QuestionCheckResult | undefined,
): QuestionStatus {
  if (q.type !== 'lab') {
    return touched
      ? { label: 'Answered', tone: 'accent' }
      : { label: 'Unanswered', tone: 'neutral' };
  }
  if (mode === 'practice' && check) {
    if (isQuestionIncomplete(check)) {
      return { label: 'Error', tone: 'warn' };
    }
    return check.passed ? { label: 'Passed', tone: 'pass' } : { label: 'Failed', tone: 'fail' };
  }
  if (!touched) {
    return { label: 'Not visited', tone: 'neutral' };
  }
  return mode === 'practice'
    ? { label: 'Not checked', tone: 'accent' }
    : { label: 'Visited', tone: 'accent' };
}
