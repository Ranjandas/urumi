import { render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { apiClient } from '../../api/client';
import { MarkdownView } from './MarkdownView';
import { PicturesContext, resolvePicture } from './PackPicture';

describe('resolvePicture', () => {
  it.each([
    ['prompts', './net.png', 'prompts/net.png'],
    ['prompts', '../images/a.SVG?x=1', 'images/a.SVG'],
    ['.', 'diagram.webp', 'diagram.webp'],
    ['prompts', '../../x.png', null],
    ['prompts', '../solutions/key.png', null],
    ['.', 'graders/x.png', null],
    ['.', '/etc/x.png', null],
    ['.', 'notes.txt', null],
    ['.', 'https://example.com/x.png', null],
    ['.', 'data:image/png;base64,AA', null],
  ])('resolves %s + %s', (dir, src, want) => {
    expect(resolvePicture(dir, src)).toBe(want);
  });
});

describe('pictures in MarkdownView', () => {
  afterEach(() => vi.restoreAllMocks());

  it('loads a picture in the pack through Urumi and shows it from a blob address', async () => {
    const get = vi.spyOn(apiClient, 'getSessionPicture').mockResolvedValue(new Blob(['PNG']));
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:pic');
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
    const { container } = render(
      <PicturesContext.Provider value={{ sessionId: 's1' }}>
        <MarkdownView content="![The network](./net.png)" pictureDir="prompts" />
      </PicturesContext.Provider>,
    );
    await waitFor(() => expect(container.querySelector('img')?.getAttribute('src')).toBe('blob:pic'));
    expect(container.querySelector('img')?.getAttribute('alt')).toBe('The network');
    expect(get).toHaveBeenCalledWith('s1', 'prompts/net.png');
  });

  it("shows a picture on the web as a link, and doesn't load it", () => {
    const get = vi.spyOn(apiClient, 'getSessionPicture');
    const { container } = render(
      <PicturesContext.Provider value={{ sessionId: 's1' }}>
        <MarkdownView content="![Topology](https://example.com/t.png)" />
      </PicturesContext.Provider>,
    );
    expect(container.querySelector('img')).toBeNull();
    const link = screen.getByRole('link', { name: /Topology/ });
    expect(link.getAttribute('href')).toBe('https://example.com/t.png');
    expect(link.textContent).toContain('picture on example.com');
    expect(get).not.toHaveBeenCalled();
  });

  it("doesn't ask for pictures in solutions/", () => {
    const get = vi.spyOn(apiClient, 'getSessionPicture');
    render(
      <PicturesContext.Provider value={{ sessionId: 's1' }}>
        <MarkdownView content="![Answer](../solutions/a.png)" pictureDir="prompts" />
      </PicturesContext.Provider>,
    );
    expect(screen.getByRole('img', { name: 'Answer' }).textContent).toContain('picture not available');
    expect(get).not.toHaveBeenCalled();
  });
});
