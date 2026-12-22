import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { CollectionSummary } from '../api/types';
import { Collections } from './Collections';

afterEach(cleanup);

export const bootcamp: CollectionSummary = {
  id: 'bootcamp',
  packId: 'ops',
  packTitle: 'Ops',
  title: 'Ops Bootcamp',
  version: '0.1.0',
  summary: 'From your first shell to your first outage.',
  progression: { unlock: 'sequential', requirePass: true },
  steps: [
    { scenarioId: 'shell', title: 'Shell basics', state: 'passed', best: { passed: true, percentage: 92.4 } },
    { scenarioId: 'logs', title: 'Read the logs', state: 'open', best: { passed: false, percentage: 40 } },
    { scenarioId: 'outage', title: 'First outage', state: 'locked', reason: 'Pass “Read the logs” first.', waiting: ['logs'] },
    { scenarioId: 'gone', title: 'gone', state: 'locked', missing: true },
  ],
  passed: 1,
  total: 4,
  path: '/packs/ops/bootcamp',
};

describe('Collections', () => {
  it('shows nothing without collections', () => {
    const { container } = render(<Collections collections={[]} selectedKey="" onOpenStep={() => {}} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('shows the progress, and the steps in order with their states', () => {
    const onOpenStep = vi.fn();
    render(<Collections collections={[bootcamp]} selectedKey="" onOpenStep={onOpenStep} />);
    const section = screen.getByRole('region', { name: 'Collections' });
    expect(within(section).getByText('1 of 4 passed')).toBeInTheDocument();
    expect(within(section).getByText(/Unlocks in order/)).toBeInTheDocument();
    expect(screen.getByRole('progressbar', { name: 'Ops Bootcamp: 1 of 4 passed' })).toHaveAttribute('aria-valuenow', '1');

    const toggle = screen.getByRole('button', { name: /Ops Bootcamp/ });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('Shell basics')).toBeNull();
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');

    const steps = within(screen.getByRole('list', { name: 'Steps of Ops Bootcamp' })).getAllByRole('button', { name: /^Step / });
    expect(steps.map((b) => b.getAttribute('aria-label'))).toEqual([
      'Step 1: Shell basics, passed',
      'Step 2: Read the logs, open',
      'Step 3: First outage, locked',
      'Step 4: gone, not in this pack',
    ]);
    expect(screen.getByText('92%')).toBeInTheDocument();
    expect(screen.getByText('Pass “Read the logs” first.')).toBeInTheDocument();
    expect(screen.getByText('Not in this pack')).toBeInTheDocument();

    // A locked step still opens, to show what it is and why it's locked. A missing one can't.
    fireEvent.click(steps[2]);
    expect(onOpenStep).toHaveBeenLastCalledWith('ops/outage');
    expect(steps[3]).toBeDisabled();
  });

  it('opens on the collection that holds the selected scenario', () => {
    render(<Collections collections={[bootcamp]} selectedKey="ops/logs" onOpenStep={() => {}} />);
    expect(screen.getByRole('button', { name: /Ops Bootcamp/ })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('button', { name: 'Step 2: Read the logs, open' })).toHaveAttribute('aria-current', 'step');
  });

  it('keeps collection progress when a step is hidden, while hiding that step from the list', () => {
    render(
      <Collections
        collections={[bootcamp]}
        selectedKey="ops/logs"
        onOpenStep={() => {}}
        hiddenKeys={new Set(['ops/shell'])}
      />,
    );
    expect(screen.getByText('1 of 4 passed')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Shell basics/ })).toBeNull();
    expect(screen.getByRole('button', { name: 'Step 2: Read the logs, open' })).toBeInTheDocument();
  });
});
