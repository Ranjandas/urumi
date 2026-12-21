import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { ModeSwitch, defaultMode } from './ModeSwitch';

afterEach(cleanup);

describe('defaultMode', () => {
  it('prefers practice, and falls back to strict', () => {
    expect(defaultMode(true, true)).toBe('practice');
    expect(defaultMode(true, false)).toBe('practice');
    expect(defaultMode(false, true)).toBe('strict');
    expect(defaultMode(false, false)).toBe('practice');
  });
});

describe('ModeSwitch', () => {
  it('is a radio group that says what the chosen mode changes', () => {
    render(<ModeSwitch value="strict" onChange={() => {}} practiceEnabled strictEnabled />);
    expect(screen.getByRole('radiogroup', { name: 'Mode' })).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: /strict/i })).toHaveAttribute('aria-checked', 'true');
    expect(screen.getByRole('radio', { name: /practice/i })).toHaveAttribute('aria-checked', 'false');
    expect(screen.getByText(/submits at zero, with no checks and no hints/)).toBeInTheDocument();
  });

  it('changes mode by click and by arrow key', () => {
    const onChange = vi.fn();
    render(<ModeSwitch value="practice" onChange={onChange} practiceEnabled strictEnabled />);
    fireEvent.click(screen.getByRole('radio', { name: /strict/i }));
    expect(onChange).toHaveBeenLastCalledWith('strict');
    fireEvent.keyDown(screen.getByRole('radio', { name: /practice/i }), { key: 'ArrowRight' });
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(onChange).toHaveBeenLastCalledWith('strict');
  });

  it('disables a mode the scenario does not allow, and arrows skip it', () => {
    const onChange = vi.fn();
    render(<ModeSwitch value="practice" onChange={onChange} practiceEnabled strictEnabled={false} />);
    const strict = screen.getByRole('radio', { name: /strict/i });
    expect(strict).toBeDisabled();
    expect(strict).toHaveAttribute('title', "This scenario doesn't allow strict mode");
    fireEvent.keyDown(screen.getByRole('radio', { name: /practice/i }), { key: 'ArrowRight' });
    expect(onChange).not.toHaveBeenCalled();
  });
});
