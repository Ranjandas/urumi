import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { StoryDialog } from './StoryDialog';

afterEach(cleanup);

describe('StoryDialog', () => {
  it('shows the story with a slider for the blade', async () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    render(<StoryDialog open onOpenChange={() => {}} />);
    expect(await screen.findByText('Why we chose the name')).toBeTruthy();
    const slider = screen.getByLabelText<HTMLInputElement>('Uncoil the blade');
    expect(slider.value).toBe('0');
    expect(document.querySelector('[data-edge]')?.getAttribute('d')).toMatch(/^M.*Z$/);
  });

  it('closes when the person goes back, and adds only one history entry', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    window.history.replaceState(null, '');
    const before = window.history.length;
    const onOpenChange = vi.fn();
    const { rerender } = render(<StoryDialog open={false} onOpenChange={onOpenChange} />);
    rerender(<StoryDialog open onOpenChange={onOpenChange} />);
    rerender(<StoryDialog open onOpenChange={onOpenChange} />);
    expect(window.history.length).toBe(before + 1);
    expect(window.history.state).toEqual({ 'urumi-story': true });

    // What the browser does on Back: the entry before the story's becomes current, then popstate fires.
    window.history.replaceState(null, '');
    window.dispatchEvent(new PopStateEvent('popstate'));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});
