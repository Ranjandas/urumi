import type { AnswerRecord, QuestionCheckResult, RenderedQuestion } from '../../api/types';
import { isQuestionIncomplete, isQuestionTouched } from './questionStatus';
import { QuestionShield, type QuestionShieldState } from '../brand/QuestionShield';

export interface QuestionRailProps {
  questions: RenderedQuestion[];
  answers: Record<string, AnswerRecord>;
  checkResults?: Record<string, QuestionCheckResult>;
  visited: ReadonlySet<string>;
  activeIndex: number;
  onSelect: (index: number) => void;
}

export function QuestionRail({
  questions,
  answers,
  checkResults,
  visited,
  activeIndex,
  onSelect,
}: QuestionRailProps) {
  return (
    <nav
      aria-label="Exam questions"
      className="w-16 shrink-0 border-r border-[var(--line)] bg-[var(--surface)] overflow-y-auto py-3 flex flex-col items-center gap-2.5"
    >
      {questions.map((q, idx) => {
        const ans = answers[q.id];
        const chk = checkResults?.[q.id];
        const active = idx === activeIndex;
        let shieldState: QuestionShieldState = 'unanswered';
        if (chk) {
          shieldState = isQuestionIncomplete(chk) ? 'error' : chk.passed ? 'passed' : 'failed';
        } else if (active) {
          shieldState = 'active';
        } else if (isQuestionTouched(q, ans, visited.has(q.id))) {
          shieldState = 'answered';
        }

        return (
          <button
            key={q.id}
            type="button"
            onClick={() => onSelect(idx)}
            aria-current={active ? 'step' : undefined}
            title={`Q${idx + 1}: ${q.title} (${q.weight} pts)`}
            className={`group flex flex-col items-center rounded-md px-1.5 py-1 transition-colors cursor-pointer ${
              active
                ? chk
                  ? 'bg-[var(--tint)] ring-1 ring-[var(--fill)]'
                  : 'bg-[var(--tint)]'
                : 'hover:bg-[var(--well)]'
            }`}
          >
            <QuestionShield
              index={idx + 1}
              state={shieldState}
              flagged={ans?.flagged ?? false}
            />
            <span className="mt-0.5 font-mono-tabular text-[10px] text-[var(--ink3)]">
              {q.weight}p
            </span>
          </button>
        );
      })}
    </nav>
  );
}
