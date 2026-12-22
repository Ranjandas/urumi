import { authHeaders, clearAuthToken, notifyAuthRequired } from './auth';
import type {
  AnswerRecord,
  CatalogsResponse,
  CatalogSummary,
  Report,
  FileListResponse,
  FileReadResponse,
  FoundPack,
  HostReview,
  CollectionSummary,
  PackProblem,
  PackSummary,
  PreflightReport,
  QuestionCheckResult,
  SessionDetailResponse,
  SessionMode,
  SessionRecord,
  VersionInfo,
} from './types';

/** What the page needs to ask the user before it sends a refused request again. */
export interface APIErrorDetails {
  code?: 'host_key_changed' | 'trust_required' | 'pack_exists' | 'several_packs' | 'update_changes' | 'locked' | 'file_changed';
  fingerprint?: string;
  source?: string;
  commit?: string;
  files?: string[];
  packs?: FoundPack[];
  incomplete?: boolean;
  /** What the scenario does on this computer and how contained it is, sent with trust_required. */
  review?: HostReview;
  /** The person already trusts the source; the scenario now asks for more than they agreed to. */
  trusted?: boolean;
  /** The scenario turns the sandbox off, so the page must ask a second time and send allowUnsandboxed. */
  unsandboxed?: boolean;
}

export class APIError extends Error {
  status: number;
  /** The new key, if an SSH target now has another host key than before. */
  hostKeyFingerprint?: string;
  details: APIErrorDetails;
  constructor(status: number, message: string, details: APIErrorDetails = {}) {
    super(message);
    this.details = details;
    this.hostKeyFingerprint =
      details.code === 'host_key_changed' ? details.fingerprint : undefined;
    this.name = 'APIError';
    this.status = status;
  }
}

async function requestJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'omit',
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...authHeaders(),
      ...(init?.headers ?? {}),
    },
  });

  const text = await res.text();
  let parsed: unknown = null;
  if (text.trim().length > 0) {
    try {
      parsed = JSON.parse(text);
    } catch {
      // Non-JSON payload handled cleanly below.
    }
  }

  if (!res.ok) {
    if (res.status === 401) {
      clearAuthToken();
      notifyAuthRequired();
    }
    const errMsg =
      parsed && typeof parsed === 'object' && 'error' in parsed && typeof (parsed as { error: unknown }).error === 'string'
        ? (parsed as { error: string }).error
        : text || `Request failed (${res.status})`;
    throw new APIError(res.status, errMsg, (parsed ?? {}) as APIErrorDetails);
  }

  return parsed as T;
}

export const apiClient = {
  getVersion: () => requestJSON<VersionInfo>('/api/version'),

  listPacks: () => requestJSON<{ packs: PackSummary[]; problems?: PackProblem[]; collections?: CollectionSummary[] }>(
      '/api/packs',
    ),

  preflightScenario: (packId: string, scenarioId: string, profile?: string) => {
    const q = profile ? `?profile=${encodeURIComponent(profile)}` : '';
    return requestJSON<PreflightReport>(
      `/api/packs/${encodeURIComponent(packId)}/scenarios/${encodeURIComponent(scenarioId)}/preflight${q}`,
    );
  },

  installPack: (
    source: string,
    options: { ref?: string; subpath?: string; commit?: string; replace?: boolean } = {},
  ) =>
    requestJSON<PackSummary>('/api/packs/install', {
      method: 'POST',
      body: JSON.stringify({ source, ...options }),
    }),

  installSeveralPacks: (source: string, commit: string, subpaths: string[]) =>
    requestJSON<{ results: { subpath: string; id?: string; error?: string }[] }>(
      '/api/packs/install-several',
      { method: 'POST', body: JSON.stringify({ source, commit, subpaths }) },
    ),

  updatePack: (id: string, approveCommit?: string) =>
    requestJSON<PackSummary>(`/api/packs/${encodeURIComponent(id)}/update`, {
      method: 'POST',
      body: JSON.stringify({ approveCommit }),
    }),

  removePack: (id: string) =>
    requestJSON<{ removed: string }>(`/api/packs/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  setPackVisibility: (packId: string, hidden: boolean, scenarioId?: string) =>
    requestJSON<{ packId: string; scenarioId?: string; hidden: boolean }>(
      `/api/packs/${encodeURIComponent(packId)}/visibility`,
      {
        method: 'PUT',
        body: JSON.stringify({ hidden, ...(scenarioId ? { scenarioId } : {}) }),
      },
    ),

  listCatalogs: () => requestJSON<CatalogsResponse>('/api/catalogs'),

  subscribeCatalog: (url: string) =>
    requestJSON<CatalogSummary>('/api/catalogs', {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),

  syncCatalogs: () =>
    requestJSON<CatalogsResponse>('/api/catalogs/sync', {
      method: 'POST',
      body: '{}',
    }),

  removeCatalog: (url: string) =>
    requestJSON<{ removed: string }>(`/api/catalogs?url=${encodeURIComponent(url)}`, {
      method: 'DELETE',
    }),

  listSessions: () => requestJSON<{ sessions: SessionRecord[] }>('/api/sessions'),

  createSession: (payload: {
    packId: string;
    scenarioId?: string;
    profile?: string;
    mode: SessionMode;
    async?: boolean;
    trustSource?: boolean;
    allowUnsandboxed?: boolean;
  }) =>
    requestJSON<SessionDetailResponse>('/api/sessions', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  getSession: (id: string) => requestJSON<SessionDetailResponse>(`/api/sessions/${encodeURIComponent(id)}`),

  deleteSession: (id: string) =>
    requestJSON<{ deleted: string }>(`/api/sessions/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  pauseSession: (id: string) =>
    requestJSON<SessionRecord>(`/api/sessions/${encodeURIComponent(id)}/pause`, {
      method: 'POST',
      body: '{}',
    }),

  resumeSession: (id: string) =>
    requestJSON<SessionRecord>(`/api/sessions/${encodeURIComponent(id)}/resume`, {
      method: 'POST',
      body: '{}',
    }),

  submitSession: (id: string, keepAlive = false) =>
    requestJSON<SessionRecord>(`/api/sessions/${encodeURIComponent(id)}/submit`, {
      method: 'POST',
      body: JSON.stringify({ keepAlive }),
    }),

  cancelSession: (id: string) =>
    requestJSON<SessionRecord>(`/api/sessions/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
      body: '{}',
    }),

  /** The terminals still open in a session, oldest first, so a page that comes back can reattach to them. */
  listTerminals: (sessionId: string) =>
    requestJSON<{ terminals: { targetId: string; termId: string }[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/terminals`,
    ),

  createTerminal: (
    sessionId: string,
    targetId: string,
    payload?: { termId?: string; rows?: number; cols?: number },
  ) =>
    requestJSON<{ termId: string; targetId: string; wsPath: string; ticket?: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/terminals`,
      {
        method: 'POST',
        body: JSON.stringify(payload ?? {}),
      },
    ),

  trustHostKey: (sessionId: string, targetId: string, fingerprint: string) =>
    requestJSON<{ trusted: boolean }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/trust-host-key`,
      { method: 'POST', body: JSON.stringify({ fingerprint }) },
    ),

  openWebTab: (sessionId: string, targetId: string, urlKey?: string) =>
    requestJSON<{
      url: string;
      displayUrl: string;
      origin: string;
      entryPath: string;
      targetId: string;
      urlKey?: string;
    }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/webtab`,
      {
        method: 'POST',
        body: JSON.stringify(urlKey ? { urlKey } : {}),
      },
    ),

  deleteTerminal: (sessionId: string, targetId: string, termId: string) =>
    requestJSON<{ closed: boolean; termId: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/terminals/${encodeURIComponent(termId)}`,
      {
        method: 'DELETE',
      },
    ),

  fsList: (sessionId: string, targetId: string, path = '.') =>
    requestJSON<FileListResponse>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/fs/list?path=${encodeURIComponent(path)}`,
    ),

  /** With `known`, a file that still has that version comes back as `unchanged`, without its content. */
  fsRead: (sessionId: string, targetId: string, path: string, known?: string) =>
    requestJSON<FileReadResponse>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/fs/read?path=${encodeURIComponent(path)}${known ? `&known=${known}` : ''}`,
    ),

  fsWrite: (
    sessionId: string,
    targetId: string,
    path: string,
    content: string,
    options?: { createOnly?: boolean; /** Fail with file_changed if the file no longer has this version. */ ifVersion?: string },
  ) =>
    requestJSON<{ path: string; size: number; version?: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/fs/write`,
      {
        method: 'PUT',
        body: JSON.stringify({ path, content, ...options }),
      },
    ),

  fsMkdir: (sessionId: string, targetId: string, path: string) =>
    requestJSON<{ path: string; created: boolean }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/fs/mkdir`,
      {
        method: 'POST',
        body: JSON.stringify({ path }),
      },
    ),

  fsDelete: (sessionId: string, targetId: string, path: string) =>
    requestJSON<{ path: string; deleted: boolean }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/fs/delete`,
      {
        method: 'POST',
        body: JSON.stringify({ path }),
      },
    ),

  fsRename: (sessionId: string, targetId: string, from: string, to: string) =>
    requestJSON<{ from: string; to: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/targets/${encodeURIComponent(targetId)}/fs/rename`,
      {
        method: 'POST',
        body: JSON.stringify({ from, to }),
      },
    ),

  upsertAnswer: (
    sessionId: string,
    questionId: string,
    payload: {
      selected?: string[];
      textAnswer?: string;
      flagged?: boolean;
      notes?: string;
      steps?: boolean[];
    },
  ) =>
    requestJSON<AnswerRecord>(
      `/api/sessions/${encodeURIComponent(sessionId)}/answers/${encodeURIComponent(questionId)}`,
      {
        method: 'PUT',
        body: JSON.stringify(payload),
      },
    ),

  focusQuestion: (sessionId: string, questionId: string) =>
    requestJSON<{ questionId: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/questions/${encodeURIComponent(questionId)}/focus`,
      {
        method: 'POST',
        body: '{}',
      },
    ),

  checkQuestion: (sessionId: string, questionId: string) =>
    requestJSON<QuestionCheckResult>(
      `/api/sessions/${encodeURIComponent(sessionId)}/questions/${encodeURIComponent(questionId)}/check`,
      {
        method: 'POST',
        body: '{}',
      },
    ),

  getSessionReport: (sessionId: string) =>
    requestJSON<Report>(`/api/sessions/${encodeURIComponent(sessionId)}/report`),

  /** A picture that the session's questions or Lab Brief show, by its path in the pack. */
  getSessionPicture: async (sessionId: string, path: string): Promise<Blob> => {
    const res = await fetch(
      `/api/sessions/${encodeURIComponent(sessionId)}/pictures?path=${encodeURIComponent(path)}`,
      { credentials: 'omit', headers: { ...authHeaders() } },
    );
    if (!res.ok) {
      if (res.status === 401) {
        clearAuthToken();
        notifyAuthRequired();
      }
      throw new APIError(res.status, `Picture failed (${res.status})`);
    }
    return res.blob();
  },

  exportSessionReport: async (sessionId: string, format: 'pdf' | 'json' | 'md'): Promise<Blob> => {
    const res = await fetch(
      `/api/sessions/${encodeURIComponent(sessionId)}/report.${format}`,
      {
        credentials: 'omit',
        headers: {
          ...authHeaders(),
        },
      },
    );
    if (!res.ok) {
      if (res.status === 401) {
        clearAuthToken();
        notifyAuthRequired();
      }
      throw new APIError(res.status, `Export failed (${res.status})`);
    }
    return res.blob();
  },
};
