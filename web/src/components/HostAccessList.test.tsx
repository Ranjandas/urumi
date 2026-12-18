import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { HostItem } from '../api/types';
import { HostAccessList, groupHostAccess } from './HostAccessList';
import { HostAccessPanel } from './HostAccessPanel';

afterEach(cleanup);

const items: HostItem[] = [
  { area: 'env', level: 'info', text: 'Commands see only these of your environment variables.', details: ['PATH'] },
  { area: 'programs', level: 'caution', text: 'Opens a terminal as you (Shell).' },
  { area: 'files', level: 'caution', text: 'Reads files in the lab folders.' },
  { area: 'files', level: 'high', text: 'Reads files outside the lab folders.', details: ['~/.kube/config'] },
];

describe('groupHostAccess', () => {
  it('orders areas, puts the riskiest item first, and drops areas the exam does not touch', () => {
    const groups = groupHostAccess(items);
    expect(groups.map((g) => g.id)).toEqual(['programs', 'files', 'env']);
    expect(groups[1].level).toBe('high');
    expect(groups[1].items[0].text).toMatch(/outside/);
  });
});

describe('HostAccessList', () => {
  it('says so when the exam names nothing on the computer', () => {
    render(<HostAccessList items={[]} />);
    expect(screen.getByText(/names nothing that it runs or reads/)).toBeInTheDocument();
  });

  it('shows one section per area with its level in words, not only in colour', () => {
    render(<HostAccessList items={items} />);
    const list = screen.getByRole('list', { name: 'What this exam does on your computer' });
    const sections = within(list).getAllByRole('heading', { level: 3 }).map((h) => h.textContent);
    expect(sections).toEqual(['Programs', 'Files', 'Environment']);
    const files = within(list).getByRole('heading', { name: 'Files' }).closest('li')!;
    expect(files).toHaveTextContent('High risk');
    expect(files).toHaveTextContent('High risk: Reads files outside the lab folders.');
    expect(files).toHaveTextContent('~/.kube/config');
  });
});

describe('HostAccessPanel', () => {
  it('shows a chip per area and opens the full list', () => {
    render(<HostAccessPanel items={items} />);
    const chips = screen.getByRole('list', { name: 'Areas of your computer this exam uses' });
    expect(within(chips).getAllByRole('listitem')).toHaveLength(3);
    expect(screen.getByText(/can expose your computer/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Review permissions' }));
    expect(screen.getByRole('dialog')).toHaveTextContent('Reads files outside the lab folders.');
  });
});
