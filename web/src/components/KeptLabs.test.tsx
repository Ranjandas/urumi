import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import type { SessionRecord } from '../api/types';
import { InterruptedSessionsNotice, KeptLabsNotice } from './KeptLabs';

afterEach(cleanup);

const session = (id: string, state: string) =>
  ({ id, state, packId: `pack-${id}`, profile: 'exec', createdAt: '2026-01-01T00:00:00Z' }) as SessionRecord;

const renderNotice = (sessions: SessionRecord[], onStopLab = async () => {}) =>
  render(<KeptLabsNotice sessions={sessions} titleOf={(s) => s.packId} onStopLab={onStopLab} />);

describe('KeptLabsNotice', () => {
  it('shows nothing unless a lab was kept', () => {
    const { container } = renderNotice([session('done', 'completed'), session('run', 'active')]);
    expect(container).toBeEmptyDOMElement();
  });

  it('lists only kept labs and stops the chosen one', () => {
    const onStopLab = vi.fn(async () => {});
    renderNotice([session('done', 'completed'), session('kept', 'kept')], onStopLab);
    expect(screen.getByText(/pack-kept/)).toBeInTheDocument();
    expect(screen.queryByText(/pack-done/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Stop lab' }));
    expect(onStopLab).toHaveBeenCalledWith('kept');
  });

  it('shows why a lab could not be stopped', async () => {
    renderNotice([session('kept', 'kept')], async () => {
      throw new Error('down.sh failed');
    });
    fireEvent.click(screen.getByRole('button', { name: 'Stop lab' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('down.sh failed');
    expect(screen.getByRole('button', { name: 'Stop lab' })).toBeEnabled();
  });
});

describe('InterruptedSessionsNotice', () => {
  const interrupted = (id: string, state: string) => ({ ...session(id, state), interrupted: true });
  const renderInterrupted = (
    sessions: SessionRecord[],
    onSubmit = async () => {},
    onRemoveLab = async () => {},
  ) =>
    render(
      <InterruptedSessionsNotice
        sessions={sessions}
        titleOf={(s) => s.packId}
        onSubmit={onSubmit}
        onRemoveLab={onRemoveLab}
      />,
    );

  it('leaves out sessions that are still being run', () => {
    const { container } = renderInterrupted([session('live', 'active')]);
    expect(container).toBeEmptyDOMElement();
  });

  it('offers to submit or remove an interrupted scenario', async () => {
    const onSubmit = vi.fn(async () => {
      throw new Error('could not grade');
    });
    renderInterrupted([interrupted('a', 'active')], onSubmit);
    fireEvent.click(screen.getByRole('button', { name: 'Submit now' }));
    expect(onSubmit).toHaveBeenCalledWith('a');
    expect(await screen.findByRole('alert')).toHaveTextContent('could not grade');
    expect(screen.getByRole('button', { name: 'Remove lab' })).toBeEnabled();
  });

  it('only offers removal once a scenario can no longer be submitted', () => {
    renderInterrupted([interrupted('a', 'orphaned')]);
    expect(screen.queryByRole('button', { name: 'Submit now' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remove lab' })).toBeInTheDocument();
  });
});
