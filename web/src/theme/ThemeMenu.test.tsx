import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { ThemeMenu } from './ThemeMenu';
import { ThemeProvider } from './ThemeProvider';

const page = document.documentElement.dataset;

function open() {
  render(
    <ThemeProvider>
      <ThemeMenu />
    </ThemeProvider>,
  );
  fireEvent.click(screen.getByRole('button', { name: 'Change theme' }));
}

describe('ThemeMenu', () => {
  beforeEach(() => {
    document.cookie = 'urumi-theme=; path=/; max-age=0';
  });
  afterEach(cleanup);

  it('starts with Vilakku and remembers a new choice', async () => {
    open();
    expect(page.palette).toBe('vilakku');

    fireEvent.click(await screen.findByRole('menuitemradio', { name: /Kasavu/ }));
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Dark' }));
    expect(page.palette).toBe('kasavu');
    expect(page.theme).toBe('dark');

    cleanup();
    page.palette = page.theme = '';
    open();
    expect(page.palette).toBe('kasavu');
    expect(page.theme).toBe('dark');
  });

  it('ignores a saved theme that does not exist', () => {
    document.cookie = 'urumi-theme=teal.dark; path=/';
    open();
    expect(page.palette).toBe('vilakku');
    expect(page.theme).toBe('dark');
  });
});
