import '@testing-library/jest-dom/vitest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { APIError, apiClient } from '../api/client';
import type { CollectionSummary, PackSummary, SessionRecord } from '../api/types';
import { ThemeProvider } from '../theme/ThemeProvider';
import { Library } from './Library';

beforeEach(() => {
  vi.spyOn(apiClient, 'listCatalogs').mockResolvedValue({ catalogs: [], entries: [] });
  vi.spyOn(apiClient, 'preflightScenario').mockResolvedValue({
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

describe('Library reference links', () => {
  it('renders only http/https references as links and degrades unsafe schemes to plain text', () => {
    render(
      <ThemeProvider>
        <Library
          packs={[samplePack]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={async () => {}}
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

describe('Library questions before risky actions', () => {
  const renderLibrary = (pack: PackSummary, sessions: SessionRecord[] = []) =>
    render(
      <ThemeProvider>
        <Library
          packs={[pack]}
          sessions={sessions}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={async () => {}}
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

describe('Library machine checks', () => {
  it('checks each scenario with its own profile and ignores late answers about another scenario', async () => {
    const other: PackSummary = {
      ...samplePack,
      id: 'p2',
      title: 'Docker Pack',
      defaultProfile: 'docker',
      profiles: { docker: { driver: 'docker-compose', targetIds: [] } },
    };
    const answers: Record<string, (name: string, ready: boolean) => void> = {};
    const check = vi.spyOn(apiClient, 'preflightScenario').mockImplementation(
      (_packId, id, profile) =>
        new Promise((resolve) => {
          answers[id] = (name, ready) =>
            resolve({
              ready,
              profile: profile ?? '',
              checks: [{ name, status: ready ? 'ok' : 'fail', message: '' }],
            } as unknown as Awaited<ReturnType<typeof apiClient.preflightScenario>>);
        }),
    );
    render(
      <ThemeProvider>
        <Library
          packs={[samplePack, other]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );
    const start = () => screen.getByRole('button', { name: /^start$/i });

    fireEvent.click(screen.getByRole('button', { name: /Docker Pack/ }));
    expect(check.mock.calls).toEqual([
      ['p1', 'p1', 'exec'],
      ['p2', 'p2', 'docker'],
    ]);

    await act(async () => answers.p1('first', true));
    expect(start()).toBeDisabled();
    await act(async () => answers.p2('second', true));
    expect(start()).toBeEnabled();

    fireEvent.click(screen.getByRole('button', { name: /Link Safety Pack/ }));
    expect(start()).toBeDisabled();
  });
});

describe('Library scenario identity', () => {
  it('lists scenarios with the same ID from two packs, and checks and starts the one chosen', async () => {
    const inOps: PackSummary = { ...samplePack, id: 'intro', title: 'Ops Intro', packId: 'ops', packTitle: 'Ops', path: '/tmp/ops/intro' };
    const inTofu: PackSummary = { ...samplePack, id: 'intro', title: 'Tofu Intro', packId: 'tofu', packTitle: 'Tofu', path: '/tmp/tofu/intro' };
    const check = vi.mocked(apiClient.preflightScenario);
    const onLaunch = vi.fn(async () => {});
    render(
      <ThemeProvider>
        <Library
          packs={[inOps, inTofu]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={onLaunch}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );
    expect(screen.getByRole('button', { name: /Ops Intro/ })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /Tofu Intro/ }));
    await waitFor(() => expect(check).toHaveBeenLastCalledWith('tofu', 'intro', 'exec'));
    expect(screen.getByRole('button', { name: /Tofu Intro/ })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('button', { name: /Ops Intro/ })).toHaveAttribute('aria-pressed', 'false');

    const start = screen.getByRole('button', { name: /^start$/i });
    await waitFor(() => expect(start).toBeEnabled());
    fireEvent.click(start);
    await waitFor(() => expect(onLaunch).toHaveBeenCalled());
    expect((onLaunch.mock.calls[0] as unknown[])[0]).toMatchObject({ id: 'intro', packId: 'tofu' });
  });
});

describe('Library collections', () => {
  const first: PackSummary = { ...samplePack, id: 'first', packId: 'ops', packTitle: 'Ops', title: 'First steps', references: [] };
  const second: PackSummary = {
    ...first,
    id: 'second',
    title: 'Second steps',
    lockedReason: 'Pass “First steps” first.',
  };
  const path: CollectionSummary = {
    id: 'path',
    packId: 'ops',
    packTitle: 'Ops',
    title: 'The Path',
    version: '0.1.0',
    progression: { unlock: 'sequential', requirePass: true },
    steps: [
      { scenarioId: 'first', title: 'First steps', state: 'open' },
      { scenarioId: 'second', title: 'Second steps', state: 'locked', reason: 'Pass “First steps” first.' },
    ],
    passed: 0,
    total: 2,
    path: '/packs/ops/path',
  };

  it('opens a step, and a locked one shows why and cannot start', async () => {
    const onLaunch = vi.fn(async () => {});
    render(
      <ThemeProvider>
        <Library
          packs={[first, second]}
          collections={[path]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={onLaunch}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );
    const start = () => screen.getByRole('button', { name: 'Start' });
    await waitFor(() => expect(start()).toBeEnabled());
    expect(screen.queryByText(/^Locked\./)).toBeNull();

    expect(screen.getByRole('button', { name: /The Path/ })).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(screen.getByRole('button', { name: 'Step 2: Second steps, locked' }));
    expect(await screen.findByText('Locked. Pass “First steps” first.')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Second steps' })).toBeInTheDocument();
    expect(start()).toBeDisabled();
    fireEvent.click(start());
    expect(onLaunch).not.toHaveBeenCalled();
  });

  // The cards of the flat list are the buttons that carry aria-pressed.
  const listCard = (title: string) =>
    screen
      .queryAllByRole('button')
      .filter((b) => b.hasAttribute('aria-pressed') && b.textContent?.includes(title));

  const renderLibrary = (packs: PackSummary[]) =>
    render(
      <ThemeProvider>
        <Library
          packs={packs}
          collections={[path]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );

  it('selects the first step of the first collection to begin with', async () => {
    const loose: PackSummary = { ...samplePack, id: 'loose', title: 'On its own', references: [] };
    // The server lists the locked second step first; the sidebar shows the collection first.
    renderLibrary([loose, second, first]);
    expect(await screen.findByRole('heading', { name: 'First steps' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Step 1: First steps, open' })).toHaveAttribute(
      'aria-current',
      'step',
    );
  });

  it('lists a scenario in its collection only, not a second time in the list', async () => {
    const loose: PackSummary = { ...samplePack, id: 'loose', title: 'On its own', references: [] };
    renderLibrary([first, second, loose]);
    await screen.findByRole('button', { name: /The Path/ });

    expect(screen.getByRole('button', { name: 'Step 1: First steps, open' })).toBeInTheDocument();
    expect(listCard('First steps')).toHaveLength(0);
    expect(listCard('Second steps')).toHaveLength(0);
    expect(listCard('On its own')).toHaveLength(1);
    expect(screen.queryByText(/No scenarios match/)).toBeNull();
  });

  it('filters the steps of a collection with the search, and opens it', async () => {
    renderLibrary([first, second]);
    await screen.findByRole('button', { name: /The Path/ });

    fireEvent.change(screen.getByLabelText('Search scenarios'), { target: { value: 'second' } });
    expect(screen.getByRole('button', { name: /The Path/ })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('button', { name: 'Step 2: Second steps, locked' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Step 1:/ })).toBeNull();
    expect(screen.queryByText(/No scenarios match/)).toBeNull();

    fireEvent.change(screen.getByLabelText('Search scenarios'), { target: { value: 'nothing like this' } });
    expect(screen.queryByRole('button', { name: /The Path/ })).toBeNull();
    expect(screen.getByText(/No scenarios match/)).toBeInTheDocument();
  });
});

describe('Library official catalog', () => {
  it('says when a catalog could not be downloaded, and retries', async () => {
    const url = 'https://packs.urumi.dev/catalog.json';
    vi.spyOn(apiClient, 'listCatalogs').mockResolvedValue({
      catalogs: [
        { url, name: 'Urumi Packs', packCount: 0, syncedAt: '1970-01-01T00:00:00Z', pending: true, syncError: 'dial tcp: no route to host' },
      ],
      entries: [],
    });
    const sync = vi.spyOn(apiClient, 'syncCatalogs').mockResolvedValue({
      catalogs: [{ url, name: 'Urumi Packs', packCount: 4, syncedAt: '2026-12-19T00:00:00Z' }],
      entries: [],
    });
    render(
      <ThemeProvider>
        <Library
          packs={[samplePack]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={async () => {}}
          onLaunch={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );
    fireEvent.click(await screen.findByRole('button', { name: /^Catalog/ }));
    expect(await screen.findByText(/Not downloaded yet/)).toBeInTheDocument();
    expect(screen.getByText("Couldn't download it. Are you offline?")).toHaveAttribute('title', 'dial tcp: no route to host');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(sync).toHaveBeenCalled());
    expect(await screen.findByText(/4 packs/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull();
  });
});

describe('Library hide and show pack scenarios', () => {
  it('hides hidden scenarios from the Installed list while keeping them reachable from the pack page and Hidden section', async () => {
    const setVis = vi.spyOn(apiClient, 'setPackVisibility').mockResolvedValue({ packId: 'ops', hidden: false });
    const onPacksChanged = vi.fn().mockResolvedValue(undefined);
    const s1: PackSummary = { ...samplePack, id: 's1', packId: 'ops', packTitle: 'Ops Pack', title: 'Visible Lab' };
    const s2: PackSummary = {
      ...samplePack,
      id: 's2',
      packId: 'ops',
      packTitle: 'Ops Pack',
      title: 'Hidden Lab',
      hidden: true,
    };

    render(
      <ThemeProvider>
        <Library
          packs={[s1, s2]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={onPacksChanged}
          onLaunch={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );

    // Installed tab counts only visible scenarios.
    expect(screen.getByRole('button', { name: 'Installed (1)' })).toBeInTheDocument();
    // Hidden scenario is reachable in the "In this pack" section on the pack's page.
    const packSection = screen.getByRole('region', { name: 'In this pack' });
    expect(packSection).toHaveTextContent('Hidden Lab');
    expect(packSection).toHaveTextContent('1 hidden from Library');

    // Clicking "Show" on the hidden scenario in the pack section unhides it.
    fireEvent.click(screen.getByRole('button', { name: 'Show' }));
    await waitFor(() => expect(setVis).toHaveBeenCalledWith('ops', false, 's2'));
    expect(onPacksChanged).toHaveBeenCalled();

    // Hidden section in the sidebar also lists hidden items and lets you open them.
    fireEvent.click(screen.getByRole('button', { name: /Hidden \(1\)/ }));
    const hiddenRegion = screen.getByRole('region', { name: 'Hidden scenarios' });
    expect(hiddenRegion).toHaveTextContent('Ops Pack');
    expect(hiddenRegion).toHaveTextContent('Hidden Lab');
  });

  it('allows hiding and showing a whole pack', async () => {
    const setVis = vi.spyOn(apiClient, 'setPackVisibility').mockResolvedValue({ packId: 'ops', hidden: true });
    const onPacksChanged = vi.fn().mockResolvedValue(undefined);
    const s1: PackSummary = { ...samplePack, id: 's1', packId: 'ops', packTitle: 'Ops Pack', title: 'Lab One' };
    const s2: PackSummary = { ...samplePack, id: 's2', packId: 'ops', packTitle: 'Ops Pack', title: 'Lab Two' };

    render(
      <ThemeProvider>
        <Library
          packs={[s1, s2]}
          sessions={[]}
          versionInfo={null}
          loading={false}
          onPacksChanged={onPacksChanged}
          onLaunch={async () => {}}
          onStopLab={async () => {}}
          onSubmitInterrupted={async () => {}}
          onViewReport={() => {}}
        />
      </ThemeProvider>,
    );

    const hidePackButtons = screen.getAllByRole('button', { name: 'Hide pack' });
    fireEvent.click(hidePackButtons[0]);
    await waitFor(() => expect(setVis).toHaveBeenCalledWith('ops', true, undefined));
    expect(onPacksChanged).toHaveBeenCalled();
  });
});
