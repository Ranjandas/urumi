import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import type { RenderedQuestion } from '../../api/types';
import { InlineMarkdown } from './InlineMarkdown';
import { QuestionPane } from './QuestionPane';

afterEach(cleanup);

describe('InlineMarkdown', () => {
  it('renders code, bold and italics without block elements or links', () => {
    const { container } = render(
      <InlineMarkdown content="Edit `main.tf`, **then** *run* [plan](https://example.com) on <pod-name>" />,
    );
    expect(container.querySelector('code')).toHaveTextContent('main.tf');
    expect(container.querySelector('strong')).toHaveTextContent('then');
    expect(container.querySelector('em')).toHaveTextContent('run');
    expect(container.querySelector('a, p')).toBeNull();
    expect(container).toHaveTextContent('Edit main.tf, then run plan on <pod-name>');
  });

  it.each(['1. First', '- dash', '# comment', '> quoted', '---', '<b>html</b>', 'snake_case_name'])(
    'keeps %s as typed',
    (text) => {
      const { container } = render(<InlineMarkdown content={text} />);
      expect(container.textContent).toBe(text);
    },
  );
});

describe('QuestionPane', () => {
  const renderQuestion = (question: Partial<RenderedQuestion>) => {
    const onUpdateAnswer = vi.fn();
    render(
      <QuestionPane
        question={
          { id: 'q', title: 'Q', domain: 'd', weight: 1, promptMarkdown: 'Prompt', ...question } as RenderedQuestion
        }
        index={0}
        totalQuestions={1}
        domains={[]}
        mode="practice"
        allowHints={false}
        answer={undefined}
        outputs={{}}
        targets={{}}
        saveStatus="saved"
        onUpdateAnswer={onUpdateAnswer}
        onPrevious={() => {}}
        onNext={() => {}}
      />,
    );
    return onUpdateAnswer;
  };

  it('selects an option when its inline code is clicked', () => {
    const onUpdateAnswer = renderQuestion({
      type: 'single_choice',
      options: [{ id: 'a', text: 'Mounted in `/etc/urumi`' }],
    });
    const code = screen.getByText('/etc/urumi');
    expect(code.tagName).toBe('CODE');
    fireEvent.click(code);
    expect(onUpdateAnswer).toHaveBeenCalledWith({ selected: ['a'] }, true);
  });

  it('ticks a step when its inline code is clicked', () => {
    const onUpdateAnswer = renderQuestion({ type: 'lab', steps: ['Create `artifact.txt`'] });
    fireEvent.click(screen.getByText('artifact.txt'));
    expect(onUpdateAnswer).toHaveBeenCalledWith({ steps: [true] }, true);
  });
});
