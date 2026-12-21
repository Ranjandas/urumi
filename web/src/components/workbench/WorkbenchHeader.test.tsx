import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { ThemeProvider } from '../../theme/ThemeProvider';
import { WorkbenchHeader, practiceClock, type WorkbenchHeaderProps } from './WorkbenchHeader';

afterEach(cleanup);

function renderHeader(props: Partial<WorkbenchHeaderProps>) {
  const base: WorkbenchHeaderProps = {
    title: 'Demo',
    mode: 'practice',
    profile: 'docker',
    state: 'active',
    durationSeconds: 1800,
    remainingSeconds: 1800,
    breaksUsed: 0,
    maxBreaks: 0,
    onOpenEnvironment: () => {},
    onTakeBreak: () => {},
    onOpenSubmit: () => {},
  };
  return render(
    <ThemeProvider>
      <WorkbenchHeader {...base} {...props} />
    </ThemeProvider>,
  );
}

describe('practiceClock', () => {
  it('works out time spent and time over', () => {
    expect(practiceClock(1800, 1050)).toEqual({ elapsed: 750, over: 0 });
    expect(practiceClock(1800, -252)).toEqual({ elapsed: 2052, over: 252 });
  });
});

describe('WorkbenchHeader clock', () => {
  it('counts down in strict mode', () => {
    renderHeader({ mode: 'strict', remainingSeconds: 1421 });
    expect(screen.getByLabelText('Remaining time')).toHaveTextContent('23:41');
  });

  it('shows time spent against the duration in practice mode', () => {
    renderHeader({ remainingSeconds: 1050 });
    expect(screen.getByLabelText('Time spent')).toHaveTextContent('12:30/ 30:00');
  });

  it('keeps counting past the duration in practice mode', () => {
    renderHeader({ remainingSeconds: -252 });
    expect(screen.getByLabelText('Time spent')).toHaveTextContent('34:12· 04:12 over');
  });
});
