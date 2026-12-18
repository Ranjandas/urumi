import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { HostItem, HostReview } from '../api/types';
import { ContainmentMark, SANDBOX_LIMITS_URL, stateSentence } from './Containment';
import { ContainmentBanner, HostAccessList, groupHostAccess } from './HostAccessList';
import { HostAccessPanel } from './HostAccessPanel';

afterEach(cleanup);

const items: HostItem[] = [
  { area: 'env', level: 'info', text: 'Commands see only these of your environment variables.', details: ['PATH'] },
  { area: 'programs', level: 'caution', text: 'Opens a terminal as you (Shell).' },
  { area: 'files', level: 'caution', text: 'Reads files in the lab folders.' },
  { area: 'files', level: 'high', text: 'Commands can read these files and folders from your computer.', details: ['~/.kube/config'] },
];

const more: HostReview = {
  state: 'more',
  why: 'sandbox',
  asks: ['use the internet', 'read ~/.kube/config'],
  areas: [
    { area: 'programs', grant: 'limited', level: 'caution' },
    { area: 'files', grant: 'limited', level: 'high' },
    { area: 'env', grant: 'limited', level: 'info' },
  ],
  items,
};

const contained: HostReview = {
  state: 'contained',
  why: 'sandbox',
  areas: [{ area: 'programs', grant: 'limited', level: 'caution' }],
  items: [{ area: 'programs', level: 'caution', text: 'Opens a terminal as you (Shell).' }],
};

describe('groupHostAccess', () => {
  it('orders areas, puts the riskiest item first, drops areas the scenario does not touch, and adds the grant', () => {
    const groups = groupHostAccess(more);
    expect(groups.map((g) => g.id)).toEqual(['programs', 'files', 'env']);
    expect(groups[1].level).toBe('high');
    expect(groups[1].grant).toBe('limited');
    expect(groups[1].items[0].text).toMatch(/from your computer/);
  });
});

describe('stateSentence', () => {
  it('names what the scenario asks for, in a sentence', () => {
    expect(stateSentence(more)).toBe('This scenario can use the internet and read ~/.kube/config.');
  });
  it('says who turned the sandbox off', () => {
    expect(stateSentence({ ...more, state: 'unsandboxed', why: 'pack' })).toMatch(/turns Urumi’s sandbox off/);
    expect(stateSentence({ ...more, state: 'unsandboxed', why: 'computer' })).toMatch(/off on this computer/);
  });
});

describe('HostAccessList', () => {
  it('says so when the scenario names nothing on the computer', () => {
    render(<HostAccessList review={{ state: 'contained', why: 'containers', areas: [], items: [] }} />);
    expect(screen.getByText(/names nothing that it runs or reads/)).toBeInTheDocument();
  });

  it('shows one section per area with its grant and level in words, not only in colour', () => {
    render(<HostAccessList review={more} />);
    const list = screen.getByRole('list', { name: 'What this scenario does on your computer' });
    const sections = within(list).getAllByRole('heading', { level: 3 }).map((h) => h.textContent);
    expect(sections).toEqual(['Programs', 'Files', 'Environment']);
    const files = within(list).getByRole('heading', { name: 'Files' }).closest('li')!;
    expect(files).toHaveTextContent('Limited, High risk');
    expect(files).toHaveTextContent('High risk: Commands can read these files');
    expect(files).toHaveTextContent('~/.kube/config');
  });
});

describe('ContainmentBanner', () => {
  it('links a contained scenario to what the sandbox does not stop', () => {
    render(<ContainmentBanner review={contained} />);
    expect(screen.getByText('Contained')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /What the sandbox doesn’t stop/ })).toHaveAttribute('href', SANDBOX_LIMITS_URL);
  });
  it('does not link a scenario that asks for more, which says what it asks for instead', () => {
    render(<ContainmentBanner review={more} />);
    expect(screen.getByText('Asks for more')).toBeInTheDocument();
    expect(screen.queryByRole('link')).toBeNull();
  });
});

describe('ContainmentMark', () => {
  it('names the state for screen readers, even as a quiet shield', () => {
    render(<ContainmentMark state="contained" selected={false} />);
    expect(screen.getByText('Contained')).toBeInTheDocument();
  });
  it('shows unsandboxed in words', () => {
    render(<ContainmentMark state="unsandboxed" selected={false} />);
    expect(screen.getByText('Unsandboxed')).toBeVisible();
  });
});

describe('HostAccessPanel', () => {
  it('shows the state, a chip per area with its grant, and opens the full list', () => {
    render(<HostAccessPanel review={more} />);
    expect(screen.getByText('Asks for more')).toBeInTheDocument();
    const chips = screen.getByRole('list', { name: 'Areas of your computer this scenario uses' });
    expect(within(chips).getAllByRole('listitem')).toHaveLength(3);
    expect(chips).toHaveTextContent('Files· Limited');
    expect(screen.getByText(/can use the internet and read ~\/.kube\/config/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Review permissions' }));
    expect(screen.getByRole('dialog')).toHaveTextContent('Commands can read these files and folders from your computer.');
  });

  it('shows a contained scenario with nothing on the computer, without a list to review', () => {
    render(<HostAccessPanel review={{ state: 'contained', why: 'containers', areas: [], items: [] }} />);
    expect(screen.getByText('Contained')).toBeInTheDocument();
    expect(screen.getByText(/only in containers or machines/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Review permissions' })).toBeNull();
  });
});
