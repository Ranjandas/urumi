import '@testing-library/jest-dom/vitest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { APIError, apiClient } from '../api/client';
import type { PackSummary, SessionRecord } from '../api/types';
import { ThemeProvider } from '../theme/ThemeProvider';
import { ExamLibrary } from './ExamLibrary';

beforeEach(() => {
  vi.spyOn(apiClient, 'listCatalogs').mockResolvedValue({ catalogs: [], entries: [] });
  vi.spyOn(apiClient, 'preflightPack').mockResolvedValue({
    ready: true,
    profile: 'exec',
    checks: [],
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.localStorage.clear();
});

const samplePack: PackSummary = {
  id: 'p1',
  title: 'Link Safety Pack',
  version: '1.0.0',
  defaultProfile: 'exec',
  profiles: {
    exec: { driver: 'exec', targetIds: [] },
  },
  settings: {
    duration: '10m',
    passingScore: 70,
    modes: {
      strict: { enabled: true },
      practice: { enabled: true },
    },
  },
  domains: [{ id: 'core', title: 'Core' }],
  questionCount: 1,
  path: '/tmp/p1',
  sourceType: 'local',
  references: [
    { title: 'Safe Docs', url: 'https://example.com/docs' },
    { title: 'Bad JS', url: 'javascript:alert(1)' },
    { title: 'Local File', url: 'file:///etc/passwd' },
  ],
};

describe('ExamLibrary reference links', () => {
  it('renders only http/https references as links and degrades unsafe schemes to plain text', () => {
    render(
      <ThemeProvider>
        <ExamLibrary
          packs={[samplePack]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunchExam={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );

    const safeLink = screen.getByRole('link', { name: 'Safe Docs' });
    expect(safeLink).toHaveAttribute('href', 'https://example.com/docs');

    expect(screen.queryByRole('link', { name: /Bad JS/i })).toBeNull();
    expect(screen.getByText(/Bad JS \(javascript:alert\(1\)\)/)).toBeInTheDocument();

    expect(screen.queryByRole('link', { name: /Local File/i })).toBeNull();
    expect(screen.getByText(/Local File \(file:\/\/\/etc\/passwd\)/)).toBeInTheDocument();
  });
});

describe('ExamLibrary questions before risky actions', () => {
  const renderLibrary = (pack: PackSummary, sessions: SessionRecord[] = []) =>
    render(
      <ThemeProvider>
        <ExamLibrary
          packs={[pack]}
          sessions={sessions}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunchExam={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );

  it('shows the changed files of an update before it applies that commit', async () => {
    const update = vi
      .spyOn(apiClient, 'updatePack')
      .mockRejectedValueOnce(
        new APIError(409, 'changes', { code: 'update_changes', commit: 'abc123', files: ['up.sh'] }),
      )
      .mockResolvedValue(samplePack);
    renderLibrary({ ...samplePack, sourceType: 'git' });
    fireEvent.click(await screen.findByRole('button', { name: /update/i }));
    expect(await screen.findByText('up.sh')).toBeInTheDocument();
    expect(update).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('button', { name: 'Update' , hidden: false }));
    await waitFor(() => expect(update).toHaveBeenLastCalledWith('p1', 'abc123'));
  });

  it('asks before it deletes a finished attempt, and offers it for those only', async () => {
    const remove = vi.spyOn(apiClient, 'deleteSession').mockResolvedValue({ deleted: 's1' });
    const attempt = (id: string, state: SessionRecord['state']): SessionRecord => ({
      id, state, packId: 'p1', packVersion: '1.0.0', packDir: '/tmp/p1', profile: 'exec', driver: 'exec',
      mode: 'practice', durationSeconds: 600, remainingSeconds: 0, breaksUsed: 0, maxBreaks: 0,
      breakRemainingSeconds: 0, createdAt: '2026-12-16T00:00:00Z', updatedAt: '2026-12-16T00:00:00Z',
    });
    renderLibrary(samplePack, [attempt('s1', 'completed'), attempt('s2', 'kept')]);
    fireEvent.click(screen.getByRole('button', { name: 'Open Attempt History' }));
    fireEvent.click(screen.getByRole('button', { name: /Delete attempt/ }));
    expect(remove).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(remove).toHaveBeenCalledWith('s1'));
  });
});

describe('ExamLibrary machine checks', () => {
  it('checks each exam with its own profile and ignores late answers about another exam', async () => {
    const other: PackSummary = {
      ...samplePack,
      id: 'p2',
      title: 'Docker Pack',
      defaultProfile: 'docker',
      profiles: { docker: { driver: 'docker-compose', targetIds: [] } },
    };
    const answers: Record<string, (name: string, ready: boolean) => void> = {};
    const check = vi.spyOn(apiClient, 'preflightPack').mockImplementation(
      (id, profile) =>
        new Promise((resolve) => {
          answers[id] = (name, ready) =>
            resolve({
              ready,
              profile: profile ?? '',
              checks: [{ name, status: ready ? 'ok' : 'fail', message: '' }],
            } as unknown as Awaited<ReturnType<typeof apiClient.preflightPack>>);
        }),
    );
    render(
      <ThemeProvider>
        <ExamLibrary
          packs={[samplePack, other]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunchExam={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );
    const start = () => screen.getByRole('button', { name: /start exam/i });

    fireEvent.click(screen.getByRole('button', { name: /Docker Pack/ }));
    expect(check.mock.calls).toEqual([
      ['p1', 'exec'],
      ['p2', 'docker'],
    ]);

    await act(async () => answers.p1('first', true));
    expect(start()).toBeDisabled();
    await act(async () => answers.p2('second', true));
    expect(start()).toBeEnabled();

    fireEvent.click(screen.getByRole('button', { name: /Link Safety Pack/ }));
    expect(start()).toBeDisabled();
  });
});
