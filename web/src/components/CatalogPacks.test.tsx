import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import type { CatalogPackEntry } from '../api/types';
import { CatalogPacks } from './CatalogPacks';

afterEach(cleanup);

const base = { source: 'https://example.com/p.git', catalogUrl: 'https://example.com/c.json', catalogName: 'Packs', installed: false, compatible: true };
const entries: CatalogPackEntry[] = [
  {
    ...base,
    id: 'openbao',
    title: 'OpenBao',
    version: '0.1.0',
    summary: 'Secrets labs',
    contents: [
      { kind: 'Scenario', id: 'unseal', title: 'Unseal a sealed server', duration: '20m', tags: ['openbao'] },
      { kind: 'Scenario', id: 'bao-mock', title: 'OpenBao mock exam', duration: '2h', tags: ['openbao', 'mock-exam'] },
    ],
  },
  {
    ...base,
    id: 'opentofu',
    title: 'OpenTofu',
    version: '0.2.0',
    contents: [{ kind: 'Scenario', id: 'state', title: 'Recover lost state', tags: ['opentofu'], difficulty: 'intermediate' }],
  },
  { ...base, id: 'future', title: 'Future Labs', version: '9.0.0', compatible: false, incompatibilityReason: 'Needs Urumi 9.0.0', contents: [] },
];

it('shows each pack with what is in it, and installs the whole pack', () => {
  const onInstall = vi.fn();
  render(<CatalogPacks entries={entries} installingId={null} onInstall={onInstall} />);
  const bao = within(screen.getByRole('list', { name: 'In OpenBao' }));
  expect(bao.getByText('Unseal a sealed server')).toBeInTheDocument();
  expect(bao.getByText('2h')).toBeInTheDocument();
  expect(screen.getByText('openbao · v0.1.0 · 2 scenarios')).toBeInTheDocument();
  expect(screen.getByText('Needs Urumi 9.0.0')).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Install OpenTofu' }));
  expect(onInstall).toHaveBeenCalledWith(entries[1]);
});

it('filters by tag, so mock exams can be found before anything is installed', () => {
  render(<CatalogPacks entries={entries} installingId={null} onInstall={() => {}} />);
  fireEvent.click(screen.getByRole('button', { name: 'mock-exam' }));
  expect(screen.getByText('OpenBao mock exam')).toBeInTheDocument();
  expect(screen.queryByText('Unseal a sealed server')).not.toBeInTheDocument();
  expect(screen.queryByText('OpenTofu')).not.toBeInTheDocument();
  expect(screen.getByText('1 of 2 match. Installing adds the whole pack.')).toBeInTheDocument();
});

it('searches scenario titles and pack names', () => {
  render(<CatalogPacks entries={entries} installingId={null} onInstall={() => {}} />);
  const search = screen.getByRole('textbox', { name: 'Search the catalog' });
  fireEvent.change(search, { target: { value: 'lost state' } });
  expect(screen.getByText('Recover lost state')).toBeInTheDocument();
  expect(screen.queryByText('OpenBao')).not.toBeInTheDocument();

  fireEvent.change(search, { target: { value: 'secrets' } });
  expect(screen.getByText('Unseal a sealed server')).toBeInTheDocument();
  expect(screen.getByText('OpenBao mock exam')).toBeInTheDocument();

  fireEvent.change(search, { target: { value: 'nothing like this' } });
  expect(screen.getByText('No pack in your catalogs has a scenario that matches.')).toBeInTheDocument();
});

it('shows what a scenario may download, with the size for this computer', () => {
  const tofu = { name: 'tofu', version: '1.11.2', files: { 'darwin/arm64': { url: 'https://example.com/t', size: 31892527 } } };
  const gs = { name: 'gopherstack', version: '1.10.3', files: { 'darwin/arm64': { url: 'https://example.com/g', size: 119105339 } } };
  const withTools: CatalogPackEntry[] = [
    { ...base, id: 'opentofu', title: 'OpenTofu', version: '0.2.0', contents: [{ kind: 'Scenario', id: 'aws', title: 'AWS on Your Laptop', tools: [tofu, gs] }] },
  ];
  render(<CatalogPacks entries={withTools} installingId={null} onInstall={() => {}} platform="darwin/arm64" />);
  expect(screen.getByText('May download tofu 1.11.2, gopherstack 1.10.3 (144 MB)')).toBeInTheDocument();
  cleanup();
  render(<CatalogPacks entries={withTools} installingId={null} onInstall={() => {}} platform="linux/amd64" />);
  expect(screen.getByText('May download tofu 1.11.2, gopherstack 1.10.3')).toBeInTheDocument();
});
