// The token is kept in localStorage, so a tab that was closed by mistake, or a new tab, still signs in and can go back
// to a running lab. localStorage belongs to one origin, port included, so the lab web pages Urumi serves on other
// 127.0.0.1 ports can't read it. Not a cookie: cookies ignore the port and would reach those pages. Each run of
// Urumi makes a new token, so one left from an earlier run gets a 401 and is cleared.
const AUTH_TOKEN_KEY = 'urumi.auth.token';

export type AuthBootstrapStatus = 'ready' | 'missing' | 'expired';

const authRequiredListeners = new Set<() => void>();

export function getAuthToken(): string | null {
  if (typeof window === 'undefined') return null;
  try {
    const tok = window.localStorage.getItem(AUTH_TOKEN_KEY);
    return tok && tok.trim().length > 0 ? tok.trim() : null;
  } catch {
    return null;
  }
}

export function setAuthToken(token: string): void {
  if (typeof window === 'undefined') return;
  const trimmed = token.trim();
  if (!trimmed) return;
  try {
    window.localStorage.setItem(AUTH_TOKEN_KEY, trimmed);
  } catch {
    // Ignore storage errors in restricted contexts.
  }
}

export function clearAuthToken(): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.removeItem(AUTH_TOKEN_KEY);
  } catch {
    // Ignore storage errors in restricted contexts.
  }
}

export function authHeaders(): Record<string, string> {
  const token = getAuthToken();
  if (!token) return {};
  return { Authorization: `Bearer ${token}` };
}

export function onAuthRequired(listener: () => void): () => void {
  authRequiredListeners.add(listener);
  return () => {
    authRequiredListeners.delete(listener);
  };
}

export function notifyAuthRequired(): void {
  for (const listener of authRequiredListeners) {
    listener();
  }
}

export function extractTokenFromInput(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  try {
    const url = new URL(trimmed);
    const frag = new URLSearchParams(url.hash.startsWith('#') ? url.hash.slice(1) : url.hash);
    const fromFrag = frag.get('token')?.trim();
    if (fromFrag) return fromFrag;
  } catch {
    // Not a full URL; check raw fragment or raw token below.
  }
  const hashIdx = trimmed.indexOf('#');
  if (hashIdx >= 0) {
    const frag = new URLSearchParams(trimmed.slice(hashIdx + 1));
    const fromFrag = frag.get('token')?.trim();
    if (fromFrag) return fromFrag;
  }
  return trimmed;
}

function replaceCleanHash(params: URLSearchParams): void {
  const rest = params.toString();
  const nextUrl =
    window.location.pathname + window.location.search + (rest ? `#${rest}` : '');
  window.history.replaceState(null, '', nextUrl);
}

/**
 * Extracts a #token= or single-use #boot= code from the URL fragment, strips it from browser
 * history immediately, and stores the resulting bearer token in localStorage.
 */
export async function bootstrapAuthFromHash(): Promise<AuthBootstrapStatus> {
  if (typeof window === 'undefined') return 'missing';

  const rawHash = window.location.hash.startsWith('#')
    ? window.location.hash.slice(1)
    : window.location.hash;

  if (rawHash) {
    const params = new URLSearchParams(rawHash);
    const tokenParam = params.get('token')?.trim();
    const bootCode = params.get('boot')?.trim();

    if (tokenParam) {
      params.delete('token');
      params.delete('boot');
      replaceCleanHash(params);
      setAuthToken(tokenParam);
      return 'ready';
    }

    if (bootCode) {
      params.delete('boot');
      replaceCleanHash(params);
      try {
        const res = await fetch('/api/auth/exchange', {
          method: 'POST',
          credentials: 'omit',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ code: bootCode }),
        });
        if (!res.ok) {
          return getAuthToken() ? 'ready' : 'expired';
        }
        const data = (await res.json()) as { token?: string };
        if (data.token && data.token.trim().length > 0) {
          setAuthToken(data.token);
          return 'ready';
        }
        return getAuthToken() ? 'ready' : 'expired';
      } catch {
        return getAuthToken() ? 'ready' : 'expired';
      }
    }
  }

  return getAuthToken() ? 'ready' : 'missing';
}
