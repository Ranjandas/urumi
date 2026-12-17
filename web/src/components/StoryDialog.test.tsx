import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { StoryDialog } from './StoryDialog';

describe('StoryDialog', () => {
  it('shows the story with a slider for the blade', async () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    render(<StoryDialog open onOpenChange={() => {}} />);
    expect(await screen.findByText('Why we chose the name')).toBeTruthy();
    const slider = screen.getByLabelText<HTMLInputElement>('Uncoil the blade');
    expect(slider.value).toBe('0');
    expect(document.querySelector('[data-edge]')?.getAttribute('d')).toMatch(/^M.*Z$/);
  });
});
