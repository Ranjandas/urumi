import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { FixHint, splitHint } from './FixHint';

describe('splitHint', () => {
  it('finds the commands in backticks', () => {
    expect(splitHint('Start Docker (`open -a Docker` or `systemctl start docker`).')).toEqual([
      { text: 'Start Docker (', command: false },
      { text: 'open -a Docker', command: true },
      { text: ' or ', command: false },
      { text: 'systemctl start docker', command: true },
      { text: ').', command: false },
    ]);
  });

  it('keeps a hint with no commands as it is', () => {
    expect(splitHint('Install Docker Compose v2 plugin.')).toEqual([
      { text: 'Install Docker Compose v2 plugin.', command: false },
    ]);
  });

  it('keeps an unmatched backtick as text', () => {
    expect(splitHint('Run `ls')).toEqual([{ text: 'Run `ls', command: false }]);
  });
});

describe('FixHint', () => {
  it('shows the hint once, with no backticks, and a copy button per command', () => {
    const hint = 'Start Docker daemon (`open -a Docker` or `systemctl start docker`).';
    const { container } = render(<FixHint hint={hint} />);
    expect(container.textContent).toBe('Start Docker daemon (open -a Docker or systemctl start docker).');
    expect(screen.getByRole('button', { name: 'Copy open -a Docker' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Copy systemctl start docker' })).toBeTruthy();
  });
});
