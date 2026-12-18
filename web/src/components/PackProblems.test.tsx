import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import type { PackProblem } from '../api/types';
import { PackProblems } from './PackProblems';

afterEach(cleanup);

const installedGit: PackProblem = {
  id: 'gone-pack',
  title: 'Gone Pack',
  path: '/home/me/.urumi/packs/gone',
  sourceType: 'git',
  installed: true,
  reason: "The pack's folder or its manifest is missing.",
};
const installedLocal: PackProblem = { ...installedGit, id: 'local-pack', title: 'Local Pack', path: '/src/local', sourceType: 'local' };
const packDirFolder: PackProblem = {
  path: '/work/packs/broken',
  sourceType: 'local',
  installed: false,
  reason: 'parse /work/packs/broken/exam.yaml: yaml: line 1',
};

const noop = async () => {};

describe('PackProblems', () => {
  it('shows nothing when every pack loads', () => {
    const { container } = render(<PackProblems problems={[]} onRemove={noop} onUpdate={noop} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('names each pack with its reason and path', () => {
    render(<PackProblems problems={[installedGit, packDirFolder]} onRemove={noop} onUpdate={noop} />);
    const section = screen.getByRole('region', { name: 'Packs that could not load' });
    expect(within(section).getByText('2 packs could not load')).toBeInTheDocument();
    expect(within(section).getByText('Gone Pack')).toBeInTheDocument();
    expect(within(section).getByText(/manifest is missing/)).toBeInTheDocument();
    // A --pack-dir folder has no title, so it is named after its folder.
    expect(within(section).getByText('broken')).toBeInTheDocument();
    expect(within(section).getByText('/work/packs/broken')).toBeInTheDocument();
  });

  it('offers Update and Remove for an installed Git pack', async () => {
    const onRemove = vi.fn(noop);
    const onUpdate = vi.fn(noop);
    render(<PackProblems problems={[installedGit]} onRemove={onRemove} onUpdate={onUpdate} />);
    fireEvent.click(screen.getByRole('button', { name: 'Update' }));
    expect(onUpdate).toHaveBeenCalledWith('gone-pack');
    // Both buttons wait while one action runs.
    await waitFor(() => expect(screen.getByRole('button', { name: 'Remove' })).toBeEnabled());
    fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    expect(onRemove).toHaveBeenCalledWith('gone-pack');
  });

  it('offers only Remove for a pack added from a local folder', () => {
    render(<PackProblems problems={[installedLocal]} onRemove={noop} onUpdate={noop} />);
    expect(screen.getByText('1 pack could not load')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Update' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remove' })).toBeInTheDocument();
  });

  it('explains how to fix a --pack-dir folder instead of offering buttons', () => {
    render(<PackProblems problems={[packDirFolder]} onRemove={noop} onUpdate={noop} />);
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
    expect(screen.getByText(/--pack-dir/)).toBeInTheDocument();
  });

  it('shows why a removal failed and lets you try again', async () => {
    render(
      <PackProblems
        problems={[installedGit]}
        onRemove={async () => {
          throw new Error('the lab is still running');
        }}
        onUpdate={noop}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Remove' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('the lab is still running');
    expect(screen.getByRole('button', { name: 'Remove' })).toBeEnabled();
  });
});
