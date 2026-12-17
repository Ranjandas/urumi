import '@testing-library/jest-dom/vitest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { apiClient } from '../api/client';
import type { SessionDetailResponse } from '../api/types';
import { Workbench } from './Workbench';

vi.mock('../components/terminal/TerminalPane', () => ({ TerminalPane: () => null }));
vi.mock('../components/workbench/WorkbenchHeader', () => ({ WorkbenchHeader: () => null }));
vi.mock('../components/editor/EditorWorkspace', () => ({ EditorWorkspace: () => null }));

const question = (id: string) => ({
  id,
  type: 'lab',
  domain: 'd',
  title: id,
  weight: 50,
  promptMarkdown: id,
});

const detail = {
  session: { id: 's1', state: 'active', mode: 'practice', remainingSeconds: 600 },
  answers: [],
  topology: { targets: {}, outputs: {} },
  rendered: { questions: [question('q1'), question('q2')] },
} as unknown as SessionDetailResponse;

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
      const body = new ReadableStream({
        start(controller) {
          init?.signal?.addEventListener('abort', () => {
            try {
              controller.close();
            } catch {
              // Ignore already closed stream.
            }
          });
        },
      });
      return Promise.resolve(new Response(body, { status: 200 }));
    }),
  );
  vi.spyOn(apiClient, 'getSession').mockResolvedValue(detail);
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Workbench question focus', () => {
  it('reports the open question on load, on change and when the tab regains focus', async () => {
    const focus = vi.spyOn(apiClient, 'focusQuestion').mockResolvedValue({ questionId: '' });
    render(<Workbench sessionId="s1" versionInfo={null} onCompleted={() => {}} />);

    await waitFor(() => expect(focus.mock.calls).toEqual([['s1', 'q1']]));
    fireEvent.click(screen.getByTitle(/^Q2:/));
    await waitFor(() => expect(focus.mock.calls.at(-1)).toEqual(['s1', 'q2']));
    expect(focus).toHaveBeenCalledTimes(2);

    fireEvent(window, new Event('focus'));
    await waitFor(() => expect(focus).toHaveBeenCalledTimes(3));
    expect(focus.mock.calls.at(-1)).toEqual(['s1', 'q2']);
  });
});
