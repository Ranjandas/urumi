import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import type { SessionRecord } from '../api/types';
import { RunningSessionsNotice, secondSessionChoices, sessionClock } from './RunningSessions';

afterEach(cleanup);

function session(over: Partial<SessionRecord>): SessionRecord {
  return {
    id: 's1',
    packId: 'linux',
    packVersion: '1.0.0',
    packDir: '/packs/linux',
    profile: 'docker',
    driver: 'compose',
    mode: 'strict',
    state: 'active',
    durationSeconds: 1800,
    remainingSeconds: 1421,
    breaksUsed: 0,
    maxBreaks: 0,
    breakRemainingSeconds: 0,
    createdAt: '2026-12-21T10:00:00Z',
    updatedAt: '2026-12-21T10:00:00Z',
    running: true,
    ...over,
  };
}

describe('sessionClock', () => {
  it('counts down in strict mode and turns urgent near the end', () => {
    expect(sessionClock(session({}), 0)).toEqual({ kind: 'left', text: '23:41 left', tone: 'calm' });
    expect(sessionClock(session({}), 1)).toMatchObject({ text: '23:40 left' });
    expect(sessionClock(session({ remainingSeconds: 800 }), 0).tone).toBe('warn');
    expect(sessionClock(session({ remainingSeconds: 200 }), 0).tone).toBe('urgent');
    expect(sessionClock(session({ remainingSeconds: 2 }), 5).text).toBe('00:00 left');
  });

  it('shows time spent in practice mode, and time over past the duration', () => {
    expect(sessionClock(session({ mode: 'practice', remainingSeconds: 1050 }), 0).text).toBe('12:30 / 30:00');
    expect(sessionClock(session({ mode: 'practice', remainingSeconds: 10 }), 262).text).toBe('34:12 · 04:12 over');
  });

  it('says when the lab is building or the person is on a break', () => {
    expect(sessionClock(session({ state: 'provisioning' }), 0).kind).toBe('building');
    expect(sessionClock(session({ state: 'paused', breakRemainingSeconds: 190 }), 0).text).toBe(
      'On a break · 03:10 left',
    );
  });
});

describe('RunningSessionsNotice', () => {
  it('lists only running sessions, with Continue, Submit and Stop lab', () => {
    const onContinue = vi.fn();
    const onSubmit = vi.fn(async () => {});
    const onStop = vi.fn(async () => {});
    render(
      <RunningSessionsNotice
        sessions={[session({}), session({ id: 'old', running: false, state: 'completed' })]}
        titleOf={() => 'Linux permissions'}
        onContinue={onContinue}
        onSubmit={onSubmit}
        onStop={onStop}
      />,
    );
    const region = screen.getByRole('region', { name: 'Running now' });
    expect(region).toHaveTextContent('Linux permissions');
    expect(region).toHaveTextContent('Strict mode');
    expect(screen.getByLabelText('Time left')).toHaveTextContent('23:41 left');
    expect(screen.getAllByRole('listitem')).toHaveLength(1);

    fireEvent.click(screen.getByRole('button', { name: /Continue/ }));
    expect(onContinue).toHaveBeenCalledWith(expect.objectContaining({ id: 's1' }));
    fireEvent.click(screen.getByRole('button', { name: 'Submit' }));
    expect(onSubmit).toHaveBeenCalled();
  });

  it('offers no Submit while the lab is building', () => {
    render(
      <RunningSessionsNotice
        sessions={[session({ state: 'provisioning' })]}
        titleOf={() => 'Linux permissions'}
        onContinue={() => {}}
        onSubmit={async () => {}}
        onStop={async () => {}}
      />,
    );
    expect(screen.queryByRole('button', { name: 'Submit' })).toBeNull();
    expect(screen.getByRole('button', { name: /Stop lab/ })).toBeInTheDocument();
  });

  it('renders nothing when no session is running', () => {
    const { container } = render(
      <RunningSessionsNotice
        sessions={[session({ running: false })]}
        titleOf={() => ''}
        onContinue={() => {}}
        onSubmit={async () => {}}
        onStop={async () => {}}
      />,
    );
    expect(container).toBeEmptyDOMElement();
  });
});

describe('secondSessionChoices', () => {
  const values = (mode: 'strict' | 'practice', running: SessionRecord[]) =>
    secondSessionChoices(mode, running).map((c) => c.value);

  it('lets a practice run start beside other practice runs', () => {
    expect(values('practice', [session({ mode: 'practice' })])).toEqual(['start', 'stop', 'continue']);
  });

  it('never starts beside a strict run, or a strict run beside anything', () => {
    expect(values('practice', [session({ mode: 'strict' })])).toEqual(['stop', 'continue']);
    expect(values('strict', [session({ mode: 'practice' })])).toEqual(['stop', 'continue']);
  });

  it('offers Continue only when one session runs', () => {
    const two = [session({ mode: 'practice' }), session({ id: 's2', mode: 'practice' })];
    expect(values('practice', two)).toEqual(['start', 'stop']);
    expect(secondSessionChoices('practice', two)[1].label).toBe('Stop them and start this');
  });
});
