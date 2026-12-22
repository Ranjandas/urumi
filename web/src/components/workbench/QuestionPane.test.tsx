import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { RenderedQuestion } from '../../api/types';
import { QuestionPane } from './QuestionPane';

const question: RenderedQuestion = {
  id: 'q1',
  type: 'lab',
  domain: 'd',
  title: 'Fix the config',
  weight: 1,
  promptMarkdown: 'Fix it.',
};

function renderPane(unsavedFiles: string[], saved = true) {
  const onRunCheck = vi.fn();
  const onSaveFiles = vi.fn().mockResolvedValue(saved);
  render(
    <QuestionPane
      question={question}
      index={0}
      totalQuestions={1}
      domains={[]}
      mode="practice"
      allowHints
      answer={undefined}
      outputs={{}}
      targets={{}}
      saveStatus="saved"
      onUpdateAnswer={() => {}}
      onRunCheck={onRunCheck}
      unsavedFiles={unsavedFiles}
      onSaveFiles={onSaveFiles}
      onPrevious={() => {}}
      onNext={() => {}}
    />,
  );
  return { onRunCheck, onSaveFiles };
}

afterEach(cleanup);

describe('QuestionPane practice check', () => {
  it('says nothing about files when all are saved', () => {
    renderPane([]);
    expect(screen.queryByText(/unsaved edits/)).not.toBeInTheDocument();
  });

  it('names unsaved files, and saves them before it checks', async () => {
    const { onRunCheck, onSaveFiles } = renderPane(['main.tf']);
    expect(screen.getByRole('status')).toHaveTextContent('A file has unsaved edits.');
    expect(screen.getByText('main.tf')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Save and check' }));
    await waitFor(() => expect(onRunCheck).toHaveBeenCalledOnce());
    expect(onSaveFiles.mock.invocationCallOrder[0]).toBeLessThan(onRunCheck.mock.invocationCallOrder[0]!);
  });

  it('does not check when a file was not saved', async () => {
    const { onRunCheck } = renderPane(['main.tf'], false);
    fireEvent.click(screen.getByRole('button', { name: 'Save and check' }));
    expect(await screen.findByText(/Not every file was saved/)).toBeInTheDocument();
    expect(onRunCheck).not.toHaveBeenCalled();
  });

  it('still lets you check without saving', () => {
    const { onRunCheck, onSaveFiles } = renderPane(['main.tf']);
    fireEvent.click(screen.getByRole('button', { name: 'Run check' }));
    expect(onRunCheck).toHaveBeenCalledOnce();
    expect(onSaveFiles).not.toHaveBeenCalled();
  });
});

it('says which answers are chosen', () => {
  render(
    <QuestionPane
      question={{
        ...question,
        type: 'multi_choice',
        options: [
          { id: 'a', text: 'Apples' },
          { id: 'b', text: 'Pears' },
        ],
      }}
      index={0}
      totalQuestions={1}
      domains={[]}
      mode="practice"
      allowHints
      answer={{ sessionId: 's', questionId: 'q1', selected: ['b'], textAnswer: '', notes: '', steps: [], flagged: false, timeSpentSeconds: 0, updatedAt: '' }}
      outputs={{}}
      targets={{}}
      saveStatus="saved"
      onUpdateAnswer={() => {}}
      onRunCheck={() => {}}
      onPrevious={() => {}}
      onNext={() => {}}
    />,
  );
  expect(screen.getByRole('button', { name: /Apples/ })).toHaveAttribute('aria-pressed', 'false');
  expect(screen.getByRole('button', { name: /Pears/ })).toHaveAttribute('aria-pressed', 'true');
});
