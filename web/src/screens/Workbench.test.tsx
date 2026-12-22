import '@testing-library/jest-dom/vitest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { APIError, apiClient } from '../api/client';
import type { AnswerRecord, ReportSummary, SessionDetailResponse, SessionState } from '../api/types';
import { Workbench } from './Workbench';

vi.mock('../components/terminal/TerminalPane', () => ({ TerminalPane: () => null }));
vi.mock('../components/workbench/WorkbenchHeader', async (original) => ({
  ...(await original<typeof import('../components/workbench/WorkbenchHeader')>()),
  WorkbenchHeader: (props: { onOpenSubmit: () => void; onTakeBreak: () => void }) => (
    <>
      <button onClick={props.onOpenSubmit}>Submit</button>
      <button onClick={props.onTakeBreak}>Break</button>
    </>
  ),
}));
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
    render(<Workbench sessionId="s1" onCompleted={() => {}} onBackToLibrary={() => {}} />);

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
    const view = render(<Workbench sessionId="s1" onCompleted={() => {}} onBackToLibrary={() => {}} />);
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

  const submit = () => {
    fireEvent.click(screen.getByText('Submit'));
    fireEvent.click(screen.getByText('Confirm submit'));
  };
  const watchSubmits = () =>
    vi.spyOn(apiClient, 'submitSession').mockResolvedValue({ ...detail.session, state: 'grading' });

  it('submits only after the last edit is saved', async () => {
    const { saves } = await open();
    const submits = watchSubmits();
    type('last words');
    submit();
    await wait(0);
    expect(saves.map((s) => s.notes)).toEqual(['last words']);
    expect(submits).not.toHaveBeenCalled();
    await saves[0].ok();
    expect(submits).toHaveBeenCalledExactlyOnceWith('s1', false);
    expect(screen.getByRole('heading', { name: 'Grading your work' })).toBeInTheDocument();
  });

  it('does not submit answers that could not be saved, and says so', async () => {
    const { saves } = await open();
    const submits = watchSubmits();
    type('last words');
    submit();
    await saves[0].fail(offline);
    expect(submits).not.toHaveBeenCalled();
    expect(screen.getByText(/^Not submitted/)).toBeInTheDocument();

    fireEvent.click(screen.getByText('Confirm submit'));
    await saves[1].ok();
    expect(submits).toHaveBeenCalledTimes(1);
  });

  it('still waits for the result when the session is already being graded', async () => {
    const { saves } = await open();
    const submits = watchSubmits();
    type('too late');
    submit();
    await saves[0].fail(new APIError(409, 'it is "grading"'));
    expect(submits).toHaveBeenCalledTimes(1);
  });

  it('says why submitting failed, and stays on the workbench', async () => {
    await open();
    vi.spyOn(apiClient, 'submitSession').mockRejectedValue(new APIError(500, 'the disk is full'));
    submit();
    await wait(0);
    expect(screen.getByText('the disk is full')).toBeInTheDocument();
    expect(screen.getByLabelText(/Private notes/)).toBeInTheDocument();
  });

  it('takes a break only after the last edit is saved', async () => {
    const { saves } = await open();
    const pause = vi.spyOn(apiClient, 'pauseSession').mockResolvedValue(detail.session);
    type('a');
    fireEvent.click(screen.getByText('Break'));
    await saves[0].fail(offline);
    expect(pause).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText('Break'));
    await saves[1].ok();
    expect(pause).toHaveBeenCalledExactlyOnceWith('s1');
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

describe('Workbench when the session is not running', () => {
  type Status = { state: SessionState; errorMessage?: string; interrupted?: boolean };
  const report = { passed: true } as ReportSummary;
  let send: (event: string, data: object) => Promise<void>;

  /** Opens a session that the server stores as `stored`, and returns what a test needs to change or watch it. */
  const open = async (stored: Status & { report?: ReportSummary }) => {
    const server = { ...stored };
    vi.spyOn(apiClient, 'focusQuestion').mockResolvedValue({ questionId: '' });
    vi.mocked(apiClient.getSession).mockImplementation(async () => ({
      ...detail,
      session: { ...detail.session, ...server },
    }));
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        const body = new ReadableStream<Uint8Array>({
          start(controller) {
            send = (event, data) =>
              act(async () => {
                controller.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
                await new Promise((r) => setTimeout(r, 0));
              });
          },
        });
        return new Response(body, { status: 200 });
      }),
    );
    const onCompleted = vi.fn();
    const onBackToLibrary = vi.fn();
    render(<Workbench sessionId="s1" onCompleted={onCompleted} onBackToLibrary={onBackToLibrary} />);
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    return { server, onCompleted, onBackToLibrary };
  };

  const cases: { name: string; status: Status & { report?: ReportSummary }; heading?: string; opensReport?: boolean }[] = [
    { name: 'preflight', status: { state: 'preflight' }, heading: 'The lab is still being built' },
    { name: 'provisioning', status: { state: 'provisioning' }, heading: 'The lab is still being built' },
    { name: 'active', status: { state: 'active' } },
    { name: 'paused', status: { state: 'paused' } },
    { name: 'grading', status: { state: 'grading' }, heading: 'Grading your work' },
    {
      name: 'grading that failed',
      status: { state: 'grading', errorMessage: 'the probe timed out' },
      heading: "Your work isn't graded yet",
    },
    { name: 'cleaning_up', status: { state: 'cleaning_up', report }, heading: 'Removing the lab' },
    { name: 'kept', status: { state: 'kept', report }, opensReport: true },
    { name: 'completed', status: { state: 'completed', report }, opensReport: true },
    { name: 'completed without a report', status: { state: 'completed' }, heading: 'This session has ended' },
    { name: 'orphaned', status: { state: 'orphaned', errorMessage: 'stuck', report }, opensReport: true },
    {
      name: 'orphaned without a report',
      status: { state: 'orphaned', errorMessage: 'stuck' },
      heading: 'The lab could not be removed',
    },
    { name: 'abandoned', status: { state: 'abandoned' }, heading: 'This session has ended' },
    { name: 'failed', status: { state: 'failed', errorMessage: 'no Docker' }, heading: "This lab didn't start" },
  ];

  const expectResult = ({ status, heading, opensReport }: (typeof cases)[number], onCompleted: () => void) => {
    expect(onCompleted).toHaveBeenCalledTimes(opensReport ? 1 : 0);
    if (opensReport) return;
    if (!heading) {
      expect(screen.getByRole('region', { name: 'Question' })).toBeInTheDocument();
      return;
    }
    expect(screen.getByRole('heading', { name: heading })).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Question' })).toBeNull();
    if (status.errorMessage) expect(screen.getByText(status.errorMessage)).toBeInTheDocument();
  };

  it.each(cases)('shows the same for $name after a reload', async (c) => {
    const { onCompleted, onBackToLibrary } = await open(c.status);
    expectResult(c, onCompleted);
    if (c.heading) {
      fireEvent.click(screen.getByText('Back to Library'));
      expect(onBackToLibrary).toHaveBeenCalledTimes(1);
    }
  });

  it.each(cases)('shows the same for $name when it happens on the page', async (c) => {
    const { server, onCompleted } = await open({ state: 'active' });
    Object.assign(server, c.status);
    await send('state', { state: c.status.state, errorMessage: c.status.errorMessage });
    expectResult(c, onCompleted);
  });

  it('grades again after an error, and opens the report', async () => {
    const { server, onCompleted } = await open({ state: 'grading', errorMessage: 'the probe timed out' });
    let finish = () => {};
    const submit = vi.spyOn(apiClient, 'submitSession').mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = () => resolve({ ...detail.session, state: 'completed' });
        }),
    );
    fireEvent.click(screen.getByLabelText(/Keep the lab running/));
    fireEvent.click(screen.getByText('Try again'));
    expect(submit).toHaveBeenCalledWith('s1', true);
    expect(screen.getByRole('heading', { name: 'Grading your work' })).toBeInTheDocument();
    expect(screen.queryByText('the probe timed out')).toBeNull();

    Object.assign(server, { state: 'completed', errorMessage: undefined, report });
    await act(async () => finish());
    await waitFor(() => expect(onCompleted).toHaveBeenCalledTimes(1));
  });

  it('says why another try at grading failed', async () => {
    await open({ state: 'grading', errorMessage: 'the probe timed out' });
    vi.spyOn(apiClient, 'submitSession').mockRejectedValue(new APIError(500, 'the disk is full'));
    await act(async () => void fireEvent.click(screen.getByText('Try again')));
    expect(screen.getByText('the disk is full')).toBeInTheDocument();
    expect(screen.getByText('Try again')).toBeInTheDocument();
  });

  it('offers another try when Urumi stopped while grading', async () => {
    await open({ state: 'grading', interrupted: true });
    await send('state', { state: 'grading' });
    expect(screen.getByText('Try again')).toBeInTheDocument();
  });

  it('does not go back to the workbench on a late clock tick', async () => {
    await open({ state: 'active' });
    await send('state', { state: 'grading' });
    await send('timer', { sessionId: 's1', state: 'active', remainingSeconds: 1 });
    expect(screen.getByRole('heading', { name: 'Grading your work' })).toBeInTheDocument();
  });

  it('saves edits at once when a strict clock is about to run out', async () => {
    await open({ state: 'active' });
    const save = vi.spyOn(apiClient, 'upsertAnswer').mockReturnValue(new Promise(() => {}));
    const type = (id: number, value: string) => {
      fireEvent.click(screen.getByTitle(new RegExp(`^Q${id}:`)));
      fireEvent.change(screen.getByLabelText(/Private notes/), { target: { value } });
    };
    const tick = (remainingSeconds: number, runsOver = false) =>
      send('timer', { sessionId: 's1', state: 'active', remainingSeconds, runsOver });

    await tick(-3, true); // over time in practice mode
    type(1, 'waiting');
    expect(save).not.toHaveBeenCalled();
    await tick(5);
    expect(save).toHaveBeenCalledTimes(1);
    type(2, 'last words');
    expect(save).toHaveBeenCalledTimes(2);
  });

  it('goes from the workbench to grading and the report when a strict clock runs out', async () => {
    const { server, onCompleted } = await open({ state: 'active' });
    const submit = vi.spyOn(apiClient, 'submitSession');
    await send('timer', { sessionId: 's1', state: 'active', remainingSeconds: 0 });
    expect(screen.getByRole('region', { name: 'Question' })).toBeInTheDocument();
    await send('state', { state: 'grading' });
    expect(screen.getByRole('heading', { name: 'Grading your work' })).toBeInTheDocument();
    Object.assign(server, { state: 'completed', report });
    await send('state', { state: 'completed' });
    expect(onCompleted).toHaveBeenCalledTimes(1);
    expect(submit).not.toHaveBeenCalled(); // the server submits
  });

  it('can look for the report again when Urumi did not answer', async () => {
    const { onCompleted } = await open({ state: 'active' });
    vi.mocked(apiClient.getSession).mockRejectedValueOnce(new TypeError('Failed to fetch'));
    await send('state', { state: 'completed' });
    expect(screen.getByRole('alert')).toHaveTextContent('Failed to fetch');
    vi.mocked(apiClient.getSession).mockResolvedValue({
      ...detail,
      session: { ...detail.session, state: 'completed', report },
    });
    await act(async () => void fireEvent.click(screen.getByText('Try again')));
    expect(onCompleted).toHaveBeenCalledTimes(1);
  });

  it('loads the finished lab when it was opened during the build', async () => {
    const { server } = await open({ state: 'provisioning' });
    server.state = 'active';
    await send('state', { state: 'active' });
    expect(apiClient.getSession).toHaveBeenCalledTimes(2);
    expect(screen.getByRole('region', { name: 'Question' })).toBeInTheDocument();
  });
});
