import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  authHeaders,
  bootstrapAuthFromHash,
  clearAuthToken,
  extractTokenFromInput,
  getAuthToken,
} from './auth';

beforeEach(() => {
  window.localStorage.clear();
  window.history.replaceState(null, '', '/');
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.localStorage.clear();
  window.history.replaceState(null, '', '/');
});

describe('auth bootstrap and token handling', () => {
  it('stores #token= in localStorage, strips token, and preserves other hash params', async () => {
    window.history.replaceState(null, '', '/#session=sess-42&token=tok-abc');
    const replaceSpy = vi.spyOn(window.history, 'replaceState');

    const status = await bootstrapAuthFromHash();
    expect(status).toBe('ready');
    expect(getAuthToken()).toBe('tok-abc');
    expect(authHeaders()).toEqual({ Authorization: 'Bearer tok-abc' });
    expect(window.location.hash).toBe('#session=sess-42');
    expect(replaceSpy).toHaveBeenCalled();
  });

  it('exchanges #boot= via POST /api/auth/exchange with credentials omit and detects expiry', async () => {
    window.history.replaceState(null, '', '/#boot=boot-123');
    const fetchMock = vi.fn(async () =>
      new Response(JSON.stringify({ token: 'exchanged-tok' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    vi.stubGlobal('fetch', fetchMock);

    const status = await bootstrapAuthFromHash();
    expect(status).toBe('ready');
    expect(getAuthToken()).toBe('exchanged-tok');
    expect(window.location.hash).toBe('');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/auth/exchange',
      expect.objectContaining({
        method: 'POST',
        credentials: 'omit',
        body: JSON.stringify({ code: 'boot-123' }),
      }),
    );

    clearAuthToken();
    window.history.replaceState(null, '', '/#boot=reused');
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('{"error":"expired"}', { status: 401 })),
    );
    expect(await bootstrapAuthFromHash()).toBe('expired');
    expect(getAuthToken()).toBeNull();
  });

  it('extracts tokens from full #token= URLs and raw values', () => {
    expect(extractTokenFromInput('http://127.0.0.1:8080/#token=secret-hex')).toBe('secret-hex');
    expect(extractTokenFromInput('/#session=s1&token=secret-2')).toBe('secret-2');
    expect(extractTokenFromInput('  raw-hex-token  ')).toBe('raw-hex-token');
  });

  it('keeps the token for a new tab, so a closed tab can come back', () => {
    window.localStorage.setItem('urumi.auth.token', 'tok-kept');
    expect(window.sessionStorage.getItem('urumi.auth.token')).toBeNull();
    expect(getAuthToken()).toBe('tok-kept');
  });
});
