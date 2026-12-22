import '@testing-library/jest-dom/vitest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { APIError, apiClient } from '../api/client';
import type { AnswerRecord, SessionDetailResponse } from '../api/types';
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
    render(<Workbench sessionId="s1" onCompleted={() => {}} />);

    await waitFor(() => expect(focus.mock.calls).toEqual([['s1', 'q1']]));
    fireEvent.click(screen.getByTitle(/^Q2:/));
    await waitFor(() => expect(focus.mock.calls.at(-1)).toEqual(['s1', 'q2']));
    expect(focus).toHaveBeenCalledTimes(2);

    fireEvent(window, new Event('focus'));
    await waitFor(() => expect(focus).toHaveBeenCalledTimes(3));
    expect(focus.mock.calls.at(-1)).toEqual(['s1', 'q2']);
  });
});

describe('Workbench answer saving', () => {
  type Payload = Parameters<typeof apiClient.upsertAnswer>[2];
  const stored = (questionId: string, payload: Payload) =>
    ({
      sessionId: 's1',
      questionId,
      selected: [],
      steps: [],
      timeSpentSeconds: 1,
      updatedAt: 'now',
      ...payload,
    }) as AnswerRecord;

  /** Opens the workbench with saves that the test answers one by one. */
  const open = async () => {
    vi.spyOn(apiClient, 'focusQuestion').mockResolvedValue({ questionId: '' });
    const saves: { qid: string; notes?: string; ok: () => Promise<void>; fail: (err: unknown) => Promise<void> }[] = [];
    vi.spyOn(apiClient, 'upsertAnswer').mockImplementation(
      (_sid, qid, payload) =>
        new Promise((resolve, reject) => {
          saves.push({
            qid,
            notes: payload.notes,
            ok: () => act(async () => resolve(stored(qid, payload))),
            fail: (err) => act(async () => reject(err)),
          });
        }),
    );
    const view = render(<Workbench sessionId="s1" onCompleted={() => {}} />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    return { saves, ...view };
  };
  const notes = () => screen.getByLabelText<HTMLTextAreaElement>(/Private notes/);
  const type = (value: string) => fireEvent.change(notes(), { target: { value } });
  const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
  const offline = new TypeError('Failed to fetch');

  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it('keeps text typed during a save, and stores the last text', async () => {
    const { saves } = await open();
    type('ab');
    await wait(350);
    expect(saves.map((s) => s.notes)).toEqual(['ab']);
    type('abc');
    await wait(1000);
    expect(saves).toHaveLength(1); // one at a time

    await saves[0].ok();
    expect(notes().value).toBe('abc');
    expect(screen.queryByText('Saved')).toBeNull();
    expect(saves.map((s) => s.notes)).toEqual(['ab', 'abc']);
    await saves[1].ok();
    expect(screen.getByText('Saved')).toBeInTheDocument();
    expect(notes().value).toBe('abc');
  });

  it('says that a save failed, tries again, and says when it worked', async () => {
    const { saves } = await open();
    type('a');
    await wait(350);
    await saves[0].fail(offline);
    expect(screen.getByText('Not saved')).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent("Your answer to question 1 isn't saved.");
    expect(screen.queryByText('Saved')).toBeNull();

    await wait(1000);
    expect(saves).toHaveLength(2);
    expect(screen.getByText('Not saved')).toBeInTheDocument();
    await saves[1].fail(new APIError(500, 'database is locked'));
    expect(screen.getByRole('alert')).toHaveTextContent('database is locked');

    fireEvent.click(screen.getByText('Retry now'));
    expect(saves).toHaveLength(3);
    await saves[2].ok();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByText('Saved')).toBeInTheDocument();
    expect(screen.getByText('Your answers are saved.')).toBeInTheDocument();
    await wait(60_000);
    expect(saves).toHaveLength(3);
  });

  it('names an unsaved question while another one is open', async () => {
    const { saves } = await open();
    type('a');
    fireEvent.click(screen.getByTitle(/^Q2:/));
    await wait(350);
    expect(saves[0].qid).toBe('q1');
    await saves[0].fail(offline);
    expect(screen.getByRole('alert')).toHaveTextContent('question 1');
    expect(screen.getByText('Saved')).toBeInTheDocument(); // question 2 has nothing to save
  });

  it('stops trying when the session no longer takes answers', async () => {
    const { saves } = await open();
    type('a');
    await wait(350);
    await saves[0].fail(new APIError(409, 'it is "grading"'));
    expect(screen.getByRole('alert')).toHaveTextContent("The session isn't running");
    await wait(60_000);
    expect(saves).toHaveLength(1);
    expect(screen.getByText('Not saved')).toBeInTheDocument();
  });

  it('saves the last edit when the workbench is left', async () => {
    const { saves, unmount } = await open();
    type('a');
    unmount();
    expect(saves.map((s) => s.notes)).toEqual(['a']);
    await saves[0].fail(offline);
    await wait(60_000);
    expect(saves).toHaveLength(1);
  });
});
