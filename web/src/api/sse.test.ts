import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getAuthToken, setAuthToken } from './auth';
import { streamSSE } from './sse';

beforeEach(() => {
  window.sessionStorage.clear();
  setAuthToken('sse-token');
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.sessionStorage.clear();
});

describe('streamSSE', () => {
  it('sends Bearer auth with credentials omit and parses CRLF & multiline events', async () => {
    const ac = new AbortController();
    const enc = new TextEncoder();
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(enc.encode(': keepalive\r\n\r\nevent: log\r\ndata: {"line":"a"}\r\n'));
        controller.enqueue(enc.encode('\r\nevent: multi\ndata: first\ndata: second\n\n'));
        controller.close();
      },
    });
    const fetchMock = vi.fn(async () => new Response(stream, { status: 200 }));
    vi.stubGlobal('fetch', fetchMock);

    const events: Array<{ name: string; data: string }> = [];
    const onOpen = vi.fn();

    await streamSSE(
      '/api/sessions/s1/events',
      {
        log: (data) => events.push({ name: 'log', data }),
        multi: (data) => {
          events.push({ name: 'multi', data });
          ac.abort();
        },
      },
      { signal: ac.signal, onOpen },
    );

    expect(onOpen).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/sessions/s1/events',
      expect.objectContaining({
        credentials: 'omit',
        headers: expect.objectContaining({
          Accept: 'text/event-stream',
          Authorization: 'Bearer sse-token',
        }),
      }),
    );
    expect(events).toEqual([
      { name: 'log', data: '{"line":"a"}' },
      { name: 'multi', data: 'first\nsecond' },
    ]);
  });

  it('clears token and stops retrying on 401', async () => {
    const ac = new AbortController();
    const fetchMock = vi.fn(async () => new Response('unauthorized', { status: 401 }));
    vi.stubGlobal('fetch', fetchMock);
    const onAuthError = vi.fn();

    await streamSSE(
      '/api/sessions/s1/events',
      {},
      { signal: ac.signal, onAuthError },
    );

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(onAuthError).toHaveBeenCalledTimes(1);
    expect(getAuthToken()).toBeNull();
  });
});
