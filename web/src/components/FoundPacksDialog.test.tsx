import '@testing-library/jest-dom/vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { apiClient } from '../api/client';
import { FoundPacksDialog, type FoundPacks } from './FoundPacksDialog';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const found: FoundPacks = {
  source: 'https://example.com/scenarios.git#main',
  commit: 'abc',
  incomplete: false,
  packs: [
    { subpath: 'a', id: 'a', title: 'Scenario A', version: '1.0.0' },
    { subpath: 'b', id: 'b', title: 'Scenario B', version: '1.0.0' },
    { subpath: 'c', id: 'c', title: 'Scenario C', installed: true },
    { subpath: 'd', title: 'Scenario D', problem: 'Needs a newer version' },
  ],
};

it('adds the picked scenarios from the listed commit, and keeps the ones that failed on screen', async () => {
  const install = vi.spyOn(apiClient, 'installSeveralPacks').mockResolvedValue({
    results: [
      { subpath: 'a', id: 'a' },
      { subpath: 'b', error: 'Disk is full' },
    ],
  });
  const onAdded = vi.fn(async () => {});
  const onClose = vi.fn();
  render(<FoundPacksDialog found={found} onAdded={onAdded} onClose={onClose} />);

  expect(screen.getByRole('button', { name: 'Add' })).toBeDisabled();
  expect(screen.getByRole('checkbox', { name: /Scenario C/ })).toBeDisabled();
  expect(screen.getByRole('checkbox', { name: /Scenario D.*Needs a newer version/ })).toBeDisabled();

  fireEvent.click(screen.getByRole('checkbox', { name: 'Select all' }));
  fireEvent.click(screen.getByRole('button', { name: 'Add 2 scenarios' }));

  expect(await screen.findByText('Disk is full')).toBeInTheDocument();
  expect(install).toHaveBeenCalledWith(found.source, 'abc', ['a', 'b']);
  expect(onAdded).toHaveBeenCalledWith('a');
  expect(onClose).not.toHaveBeenCalled();
});

it('closes when every picked scenario was added', async () => {
  vi.spyOn(apiClient, 'installSeveralPacks').mockResolvedValue({ results: [{ subpath: 'a', id: 'a' }] });
  const onClose = vi.fn();
  render(<FoundPacksDialog found={found} onAdded={async () => {}} onClose={onClose} />);
  fireEvent.click(screen.getByRole('checkbox', { name: /Scenario A/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Add 1 scenario' }));
  await waitFor(() => expect(onClose).toHaveBeenCalled());
});
