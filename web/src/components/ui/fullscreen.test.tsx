import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FullscreenButton, isFullscreenKey, useFullscreen, useFullscreenShortcut } from './fullscreen';

describe('isFullscreenKey', () => {
  const key = { key: 'F', ctrlKey: true, shiftKey: true, altKey: false, metaKey: false };

  it('takes Ctrl+Shift+F only', () => {
    expect(isFullscreenKey(key)).toBe(true);
    expect(isFullscreenKey({ ...key, key: 'f' })).toBe(true);
    expect(isFullscreenKey({ ...key, shiftKey: false })).toBe(false);
    expect(isFullscreenKey({ ...key, ctrlKey: false })).toBe(false);
    expect(isFullscreenKey({ ...key, metaKey: true })).toBe(false);
    expect(isFullscreenKey({ ...key, altKey: true })).toBe(false);
    expect(isFullscreenKey({ ...key, key: 'G' })).toBe(false);
  });
});

describe('full screen', () => {
  let fullscreenElement: Element | null;
  const request = vi.fn();
  const exit = vi.fn();
  const lock = vi.fn();
  const unlock = vi.fn();

  const setFullscreen = (el: Element | null) => {
    fullscreenElement = el;
    document.dispatchEvent(new Event('fullscreenchange'));
  };

  beforeEach(() => {
    fullscreenElement = null;
    Object.defineProperty(document, 'fullscreenElement', {
      configurable: true,
      get: () => fullscreenElement,
    });
    Object.defineProperty(document, 'fullscreenEnabled', { configurable: true, value: true });
    request.mockImplementation(() => Promise.resolve());
    exit.mockImplementation(() => Promise.resolve());
    lock.mockImplementation(() => Promise.resolve());
    document.documentElement.requestFullscreen = request;
    document.exitFullscreen = exit;
    Object.defineProperty(navigator, 'keyboard', { configurable: true, value: { lock, unlock } });
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it('keeps Esc for the page while full screen', () => {
    const { result } = renderHook(() => useFullscreen());
    act(() => setFullscreen(document.documentElement));
    expect(result.current.fullscreen).toBe(true);
    expect(lock).toHaveBeenCalledWith(['Escape', 'KeyW', 'KeyT', 'KeyN', 'KeyQ']);

    act(() => setFullscreen(null));
    expect(result.current.fullscreen).toBe(false);
    expect(unlock).toHaveBeenCalled();
  });

  it('goes in and out with Ctrl+Shift+F', () => {
    renderHook(() => useFullscreenShortcut());
    const press = () =>
      fireEvent.keyDown(window, { key: 'F', ctrlKey: true, shiftKey: true });

    press();
    expect(request).toHaveBeenCalledTimes(1);
    act(() => setFullscreen(document.documentElement));
    press();
    expect(exit).toHaveBeenCalledTimes(1);
  });

  it('shows a button that says what it will do', () => {
    render(<FullscreenButton />);
    fireEvent.click(screen.getByRole('button', { name: 'Full screen' }));
    expect(request).toHaveBeenCalledTimes(1);

    act(() => setFullscreen(document.documentElement));
    expect(screen.getByRole('button', { name: 'Exit full screen' })).toBeInTheDocument();
  });
});
