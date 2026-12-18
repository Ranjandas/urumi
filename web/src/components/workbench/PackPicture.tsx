import { createContext, useContext, useEffect, useState } from 'react';
import { ExternalLink, ImageOff } from 'lucide-react';
import { apiClient } from '../../api/client';

/** The session whose pack pictures Markdown in the workbench shows. Without it, pictures show as their text. */
export const PicturesContext = createContext<{ sessionId: string } | null>(null);

const PICTURE_TYPES = ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg'];
const HIDDEN_DIRS = ['graders', 'solutions'];

/** Whether an address has a scheme, such as https: or data:, or starts with //. */
export function isRemotePicture(src: string): boolean {
  const s = src.trim().toLowerCase();
  return s.startsWith('//') || /^[a-z][a-z0-9+.-]*:/.test(s);
}

/**
 * The path in the pack of a picture written as `src` in a text in folder `dir`, or null if Urumi won't show
 * it. The server checks again, and serves only pictures the pack's text names.
 */
export function resolvePicture(dir: string, src: string): string | null {
  let s = src.trim();
  const cut = s.search(/[?#]/);
  if (cut >= 0) s = s.slice(0, cut);
  if (!s || isRemotePicture(s) || s.startsWith('/') || s.includes('\\')) return null;
  const parts: string[] = [];
  for (const part of `${dir}/${s}`.split('/')) {
    if (part === '' || part === '.') continue;
    if (part === '..') {
      if (parts.length === 0) return null;
      parts.pop();
    } else {
      parts.push(part);
    }
  }
  if (parts.length === 0 || HIDDEN_DIRS.includes(parts[0])) return null;
  const path = parts.join('/');
  const dot = path.lastIndexOf('.');
  if (dot < 0 || !PICTURE_TYPES.includes(path.slice(dot).toLowerCase())) return null;
  return path;
}

function hostOf(src: string): string {
  try {
    return new URL(src, 'http://invalid').host;
  } catch {
    return '';
  }
}

/** A picture in a scenario's text. Pictures in the pack load through Urumi; pictures on the web become a link. */
export function PackPicture({ src, alt, dir }: { src?: string; alt?: string; dir: string }) {
  const ctx = useContext(PicturesContext);
  const label = alt?.trim() || 'Picture';
  const raw = src ?? '';
  const sessionId = ctx?.sessionId;
  const path = sessionId ? resolvePicture(dir, raw) : null;
  const [state, setState] = useState<{ path: string; url?: string; failed?: boolean } | null>(null);

  useEffect(() => {
    if (!sessionId || !path) return;
    let url: string | undefined;
    let live = true;
    apiClient
      .getSessionPicture(sessionId, path)
      .then((blob) => {
        url = URL.createObjectURL(blob);
        if (live) setState({ path, url });
        else URL.revokeObjectURL(url);
      })
      .catch(() => live && setState({ path, failed: true }));
    return () => {
      live = false;
      if (url) URL.revokeObjectURL(url);
    };
  }, [sessionId, path]);

  if (/^https?:\/\//i.test(raw.trim())) {
    // Loading it would tell that server who is taking the scenario, and when. Ask first, with a link.
    return (
      <a
        href={raw.trim()}
        target="_blank"
        rel="noreferrer"
        className="inline-flex items-center gap-1.5 rounded-md border border-[var(--line)] bg-[var(--well)] px-2 py-1 text-sm text-[var(--accent)] no-underline hover:border-[var(--accent)]"
      >
        <ExternalLink className="h-3.5 w-3.5 shrink-0" aria-hidden />
        <span>
          {label}
          <span className="text-[var(--ink3)]"> · picture on {hostOf(raw)}</span>
        </span>
      </a>
    );
  }

  const current = state && state.path === path ? state : null;
  if (path && current?.url) {
    return (
      <img
        src={current.url}
        alt={alt ?? ''}
        className="my-4 block h-auto max-h-[28rem] w-auto max-w-full object-contain rounded-md border border-[var(--line)] bg-white"
      />
    );
  }
  return (
    <span
      role="img"
      aria-label={label}
      className="my-1 inline-flex items-center gap-1.5 rounded-md border border-dashed border-[var(--line2)] px-2 py-1 text-sm text-[var(--ink2)]"
    >
      <ImageOff className="h-3.5 w-3.5 shrink-0" aria-hidden />
      {path && !current?.failed ? `Loading ${label}…` : `${label} (picture not available)`}
    </span>
  );
}
