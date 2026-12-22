import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import type {
  AnswerRecord,
  QuestionCheckResult,
  RenderedQuestion,
  SessionMode,
} from '../../api/types';
import { SubmitReviewModal } from './SubmitReviewModal';

afterEach(cleanup);

const q = (id: string, type: string) => ({ id, type, title: id }) as RenderedQuestion;
const questions = [
  q('lab-passed', 'lab'),
  q('lab-failed', 'lab'),
  q('lab-error', 'lab'),
  q('lab-visited', 'lab'),
  q('lab-unopened', 'lab'),
  q('choice-answered', 'single_choice'),
  q('choice-visited', 'single_choice'),
];

function renderLabels(mode: SessionMode) {
  render(
    <SubmitReviewModal
      open
      onOpenChange={() => {}}
      questions={questions}
      answers={{ 'choice-answered': { selected: ['a'] } as AnswerRecord }}
      checkResults={{
        'lab-passed': { passed: true } as QuestionCheckResult,
        'lab-failed': { passed: false } as QuestionCheckResult,
        'lab-error': { passed: false, incomplete: true, errorCount: 1, status: 'error' } as QuestionCheckResult,
      }}
      visited={new Set(['lab-passed', 'lab-failed', 'lab-error', 'lab-visited', 'choice-answered', 'choice-visited'])}
      mode={mode}
      allowKeepAlive={false}
      onSelectQuestion={() => {}}
      onConfirmSubmit={async () => {}}
    />,
  );
  return questions.map(
    ({ id }) => screen.getByText(id).closest('button')?.lastElementChild?.textContent,
  );
}

describe('SubmitReviewModal', () => {
  it('shows the last practice check and counts opened labs', () => {
    expect(renderLabels('practice')).toEqual([
      'Passed',
      'Failed',
      'Error',
      'Not checked',
      'Not visited',
      'Answered',
      'Unanswered',
    ]);
    expect(screen.getByText(/5 of 7 answered or visited/)).toBeInTheDocument();
  });

  it('never shows check results in strict mode', () => {
    expect(renderLabels('strict')).toEqual([
      'Visited',
      'Visited',
      'Visited',
      'Visited',
      'Not visited',
      'Answered',
      'Unanswered',
    ]);
  });

  it('lists files with unsaved edits, and says when they were not saved', async () => {
    const onSaveFiles = vi.fn().mockResolvedValue(false);
    render(
      <SubmitReviewModal
        open
        onOpenChange={() => {}}
        questions={questions}
        answers={{}}
        checkResults={{}}
        visited={new Set()}
        mode="strict"
        allowKeepAlive={false}
        onSelectQuestion={() => {}}
        onConfirmSubmit={async () => {}}
        unsavedFiles={['main.tf', 'vars.tf']}
        onSaveFiles={onSaveFiles}
      />,
    );
    const warning = screen.getByRole('alert');
    expect(warning).toHaveTextContent('2 files have unsaved edits');
    expect(warning).toHaveTextContent('vars.tf');
    fireEvent.click(screen.getByRole('button', { name: 'Save all' }));
    expect(await screen.findByText(/Not every file was saved/)).toBeInTheDocument();
    expect(onSaveFiles).toHaveBeenCalledOnce();
  });
});
