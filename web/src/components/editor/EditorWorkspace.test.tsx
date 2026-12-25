import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createRef } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { APIError, apiClient } from '../../api/client';
import type { TargetEndpoint } from '../../api/types';
import { EditorWorkspace, TREE_POLL_MAX_MS, TREE_POLL_MS, type EditorHandle } from './EditorWorkspace';

vi.mock('./MonacoCodeEditor', () => ({
  MonacoCodeEditor: ({
    value,
    onChange,
  }: {
    value: string;
    onChange: (v: string) => void;
  }) => (
    <textarea
      aria-label="Code editor"
      value={value}
      onChange={(e) => onChange(e.target.value)}
    />
  ),
}));

const workstationTarget: TargetEndpoint = {
  id: 'workstation',
  label: 'Workstation',
  default: true,
  host: 'workstation',
  transport: { type: 'docker-exec', service: 'workstation', shell: ['/bin/sh'], workdir: '/workspace' },
  capabilities: {
    terminal: true,
    editor: { enabled: true, rootPath: '/workspace' },
  },
};

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('EditorWorkspace create-only new file behavior', () => {
  it('shows inline conflict error with Open existing file button without overwriting or auto-opening on 409', async () => {
    vi.spyOn(apiClient, 'fsList').mockResolvedValue({
      path: '.',
      entries: [
        {
          name: 'main.tf',
          path: '/workspace/main.tf',
          isDir: false,
          size: 24,
          mode: '0644',
          modAt: '2026-12-16T00:00:00Z',
        },
      ],
    });
    const fsWriteSpy = vi
      .spyOn(apiClient, 'fsWrite')
      .mockRejectedValue(new APIError(409, 'File already exists'));
    const fsReadSpy = vi
      .spyOn(apiClient, 'fsRead')
      .mockResolvedValue({ path: 'main.tf', content: 'resource "aws_s3_bucket" "b" {}\n', size: 31 });

    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);

    await waitFor(() => {
      expect(screen.getByText('main.tf')).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTitle('New file'));
    const input = screen.getByPlaceholderText('main.tf');
    fireEvent.change(input, { target: { value: 'main.tf' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent('File already exists');
    });

    expect(fsWriteSpy).toHaveBeenCalledWith('sess-1', 'workstation', 'main.tf', '', {
      createOnly: true,
    });
    // Must not open automatically on conflict.
    expect(fsReadSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Open existing file' }));

    await waitFor(() => {
      expect(fsReadSpy).toHaveBeenCalledWith('sess-1', 'workstation', 'main.tf');
    });
    await waitFor(() => {
      expect(screen.getByLabelText('Code editor')).toHaveValue(
        'resource "aws_s3_bucket" "b" {}\n',
      );
    });
  });

  it('creates a brand-new file with createOnly and overwrites when saving an open file', async () => {
    vi.spyOn(apiClient, 'fsList').mockResolvedValue({ path: '.', entries: [] });
    const fsWriteSpy = vi
      .spyOn(apiClient, 'fsWrite')
      .mockResolvedValue({ path: 'sub/new.tf', size: 0 });
    vi.spyOn(apiClient, 'fsRead').mockResolvedValue({
      path: 'sub/new.tf',
      content: '',
      size: 0,
      version: 'v0',
    });

    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);

    await waitFor(() => {
      expect(screen.getByText('Directory empty')).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTitle('New file'));
    fireEvent.change(screen.getByPlaceholderText('main.tf'), {
      target: { value: 'sub/new.tf' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));

    await waitFor(() => {
      expect(fsWriteSpy).toHaveBeenCalledWith('sess-1', 'workstation', 'sub/new.tf', '', {
        createOnly: true,
      });
    });

    await waitFor(() => {
      expect(screen.getByLabelText('Code editor')).toBeInTheDocument();
    });

    fireEvent.change(screen.getByLabelText('Code editor'), {
      target: { value: 'output "ok" { value = true }\n' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Unsaved \(Ctrl\+S\)/i }));

    await waitFor(() => {
      expect(fsWriteSpy).toHaveBeenLastCalledWith(
        'sess-1',
        'workstation',
        'sub/new.tf',
        'output "ok" { value = true }\n',
        { ifVersion: 'v0' },
      );
    });
  });
});

describe('EditorWorkspace protects unsaved edits', () => {
  /** A lab with one file, main.tf, that a test can change as a command would. */
  function openMain() {
    const lab = { content: 'one' as string | null };
    const version = () => `v:${lab.content}`;
    const file = { name: 'main.tf', path: '/workspace/main.tf', isDir: false, size: 3, mode: '0644', modAt: '' };
    vi.spyOn(apiClient, 'fsList').mockImplementation(async () => ({ path: '.', entries: [file] }));
    vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path, known) => {
      if (lab.content === null) throw new APIError(404, 'gone');
      if (known === version()) return { path, content: undefined as unknown as string, size: 3, version: known, unchanged: true };
      return { path, content: lab.content, size: 3, version: version() };
    });
    vi.spyOn(apiClient, 'fsWrite').mockImplementation(async (_s, _t, path, content, options) => {
      if (options?.ifVersion && (lab.content === null || options.ifVersion !== version())) {
        throw new APIError(409, 'changed', { code: 'file_changed' });
      }
      lab.content = content;
      return { path, size: content.length, version: version() };
    });
    const handle = createRef<EditorHandle>();
    const onUnsaved = vi.fn();
    render(<EditorWorkspace sessionId="s" targets={[workstationTarget]} handle={handle} onUnsavedChange={onUnsaved} />);
    return { lab, handle, onUnsaved };
  }
  const editor = () => screen.findByLabelText('Code editor');
  const type = async (text: string) => fireEvent.change(await editor(), { target: { value: text } });
  const open = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'main.tf' }));
    expect(await editor()).toHaveValue('one');
  };
  const lookAgain = () => fireEvent.focus(window);
  const press = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }));

  it('asks before it closes a tab with edits', async () => {
    const { lab } = openMain();
    await open();
    await type('mine');

    press('Close main.tf');
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }));
    expect(await editor()).toHaveValue('mine');

    press('Close main.tf');
    fireEvent.click(await screen.findByRole('button', { name: 'Save and close' }));
    await waitFor(() => expect(screen.queryByLabelText('Code editor')).not.toBeInTheDocument());
    expect(lab.content).toBe('mine');

    lab.content = 'one';
    await open();
    await type('dropped');
    press('Close main.tf');
    fireEvent.click(await screen.findByRole('button', { name: "Don't save" }));
    await waitFor(() => expect(screen.queryByLabelText('Code editor')).not.toBeInTheDocument());
    expect(lab.content).toBe('one');

    await open();
    press('Close main.tf');
    await waitFor(() => expect(screen.queryByLabelText('Code editor')).not.toBeInTheDocument());
  });

  it('shows the new text of a changed file when there are no edits', async () => {
    const { lab } = openMain();
    await open();
    lab.content = 'formatted';
    lookAgain();
    await waitFor(async () => expect(await editor()).toHaveValue('formatted'));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('asks which version to keep when there are edits', async () => {
    const { lab } = openMain();
    await open();
    await type('mine');
    lab.content = 'theirs';
    press(/Unsaved \(/);
    expect(await screen.findByRole('alert')).toHaveTextContent('changed outside the editor');
    expect(lab.content).toBe('theirs');
    expect(await editor()).toHaveValue('mine');

    press('Discard my edits');
    await waitFor(async () => expect(await editor()).toHaveValue('theirs'));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    await type('mine again');
    lab.content = 'theirs again';
    lookAgain();
    await screen.findByRole('alert');
    press('Overwrite with mine');
    await waitFor(() => expect(lab.content).toBe('mine again'));
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
  });

  it('says when an open file is deleted', async () => {
    const { lab } = openMain();
    await open();
    lab.content = null;
    lookAgain();
    expect(await screen.findByRole('alert')).toHaveTextContent('deleted');
    press('Save it again');
    await waitFor(() => expect(lab.content).toBe('one'));
  });

  it('saves twice in a row without taking its own save for a change', async () => {
    const { lab, handle } = openMain();
    await open();
    await type('first');
    const first = act(() => handle.current!.saveAll());
    await type('second');
    expect(await act(() => handle.current!.saveAll())).toBe(true);
    await first;
    expect(lab.content).toBe('second');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('tells the workbench about unsaved files, and saves them all', async () => {
    const { lab, handle, onUnsaved } = openMain();
    await open();
    await type('mine');
    await waitFor(() => expect(onUnsaved).toHaveBeenLastCalledWith(['/workspace/main.tf']));
    lab.content = 'theirs';
    expect(await act(() => handle.current!.saveAll())).toBe(false);
    lab.content = 'one';
    expect(await act(() => handle.current!.saveAll())).toBe(true);
    expect(lab.content).toBe('mine');
    await waitFor(() => expect(onUnsaved).toHaveBeenLastCalledWith([]));
  });
});

const gopherstackTarget: TargetEndpoint = {
  id: 'gopherstack',
  label: 'Gopherstack Dashboard',
  host: 'gopherstack',
  transport: { type: 'http-proxy', service: 'gopherstack', port: 8000, path: '/dashboard' },
  capabilities: {
    terminal: false,
    webTab: true,
  },
};

describe('EditorWorkspace per-target web tabs', () => {
  it('bootstraps a dedicated 127.0.0.1 listener via API and mints fresh tokens on Reload', async () => {
    const openWebTabSpy = vi
      .spyOn(apiClient, 'openWebTab')
      .mockResolvedValueOnce({
        url: 'http://127.0.0.1:41001/_urumi_auth?token=tok1&next=%2Fdashboard',
        displayUrl: 'http://127.0.0.1:41001/dashboard',
        origin: 'http://127.0.0.1:41001',
        entryPath: '/dashboard',
        targetId: 'gopherstack',
        urlKey: 'web',
      })
      .mockResolvedValueOnce({
        url: 'http://127.0.0.1:41001/_urumi_auth?token=tok2&next=%2Fdashboard',
        displayUrl: 'http://127.0.0.1:41001/dashboard',
        origin: 'http://127.0.0.1:41001',
        entryPath: '/dashboard',
        targetId: 'gopherstack',
        urlKey: 'web',
      });

    render(
      <EditorWorkspace
        sessionId="sess-1"
        targets={[gopherstackTarget]}
        openWebRequest={{
          targetId: 'gopherstack',
          urlKey: 'web',
          label: 'Gopherstack Dashboard',
          seq: 1,
        }}
      />,
    );

    await waitFor(() => {
      expect(openWebTabSpy).toHaveBeenCalledWith('sess-1', 'gopherstack', 'web');
    });

    const iframe = await screen.findByTitle('Gopherstack Dashboard');
    expect(iframe).toHaveAttribute(
      'src',
      'http://127.0.0.1:41001/_urumi_auth?token=tok1&next=%2Fdashboard',
    );
    expect(screen.getByText('http://127.0.0.1:41001/dashboard')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Pop out/i })).toHaveAttribute(
      'href',
      'http://127.0.0.1:41001/dashboard',
    );

    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));

    await waitFor(() => {
      expect(openWebTabSpy).toHaveBeenCalledTimes(2);
    });
    const reloadedIframe = await screen.findByTitle('Gopherstack Dashboard');
    expect(reloadedIframe).toHaveAttribute(
      'src',
      'http://127.0.0.1:41001/_urumi_auth?token=tok2&next=%2Fdashboard',
    );
  });

  it('keeps the web tab page loaded when switching to another tab and back', async () => {
    const openWebTabSpy = vi.spyOn(apiClient, 'openWebTab').mockResolvedValue({
      url: 'http://127.0.0.1:41003/_urumi_auth?token=once&next=%2Fdashboard',
      displayUrl: 'http://127.0.0.1:41003/dashboard',
      origin: 'http://127.0.0.1:41003',
      entryPath: '/dashboard',
      targetId: 'gopherstack',
      urlKey: 'web',
    });

    render(
      <EditorWorkspace
        sessionId="sess-1"
        targets={[gopherstackTarget]}
        topologyMarkdown="# Brief"
        openWebRequest={{ targetId: 'gopherstack', urlKey: 'web', label: 'Gopherstack Dashboard', seq: 1 }}
      />,
    );

    const iframe = await screen.findByTitle('Gopherstack Dashboard');

    fireEvent.click(screen.getByRole('button', { name: /Lab Brief/ }));
    expect(screen.getByRole('region', { name: 'Lab Brief' })).toBeInTheDocument();
    // Hidden, not removed: the one-time bootstrap token is not loaded a second time.
    expect(iframe).toBeInTheDocument();
    expect(iframe).not.toBeVisible();

    fireEvent.click(screen.getByRole('button', { name: /^Gopherstack Dashboard$/ }));
    expect(screen.getByTitle('Gopherstack Dashboard')).toBe(iframe);
    expect(iframe).toBeVisible();
    expect(openWebTabSpy).toHaveBeenCalledTimes(1);
  });

  it('shows inline error with Retry button if opening the web tab fails', async () => {
    const openWebTabSpy = vi
      .spyOn(apiClient, 'openWebTab')
      .mockRejectedValueOnce(new APIError(500, 'failed to bind listener'))
      .mockResolvedValueOnce({
        url: 'http://127.0.0.1:41002/_urumi_auth?token=tok3&next=%2Fui%2F',
        displayUrl: 'http://127.0.0.1:41002/ui/',
        origin: 'http://127.0.0.1:41002',
        entryPath: '/ui/',
        targetId: 'gopherstack',
      });

    render(
      <EditorWorkspace
        sessionId="sess-1"
        targets={[gopherstackTarget]}
        openWebRequest={{ targetId: 'gopherstack', seq: 1 }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent('failed to bind listener');
    });

    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));

    await waitFor(() => {
      expect(openWebTabSpy).toHaveBeenCalledTimes(2);
    });
    expect(await screen.findByTitle('Gopherstack Dashboard Web')).toHaveAttribute(
      'src',
      'http://127.0.0.1:41002/_urumi_auth?token=tok3&next=%2Fui%2F',
    );
  });
});

describe('EditorWorkspace files it cannot edit', () => {
  it('opens a file that is not UTF-8 text read-only', async () => {
    vi.spyOn(apiClient, 'fsList').mockResolvedValue({
      path: '.',
      entries: [
        { name: 'key.der', path: 'key.der', isDir: false, size: 3, mode: '0644', modAt: '2026-12-16T00:00:00Z' },
      ],
    });
    vi.spyOn(apiClient, 'fsRead').mockResolvedValue({
      path: 'key.der',
      content: '\uFFFD\uFFFD\u0001',
      size: 3,
      binary: true,
    });
    const write = vi.spyOn(apiClient, 'fsWrite');

    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    fireEvent.click(await screen.findByText('key.der'));

    expect(await screen.findByRole('status')).toHaveTextContent('not UTF-8 text');
    const save = screen.getByRole('button', { name: 'Read-only' });
    expect(save).toBeDisabled();
    expect(write).not.toHaveBeenCalled();
  });

  it('lets the user trust a changed SSH host key', async () => {
    const list = vi
      .spyOn(apiClient, 'fsList')
      .mockRejectedValueOnce(new APIError(409, 'the SSH host key changed', {
        code: 'host_key_changed',
        fingerprint: 'SHA256:new',
      }))
      .mockResolvedValue({ path: '.', entries: [] });
    const trust = vi.spyOn(apiClient, 'trustHostKey').mockResolvedValue({ trusted: true });

    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Trust the new key' }));

    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    expect(trust).toHaveBeenCalledWith('sess-1', 'workstation', 'SHA256:new');
    expect(screen.queryByText('the SSH host key changed')).not.toBeInTheDocument();
  });
});

describe('EditorWorkspace file tree', () => {
  const entry = (path: string, isDir = false) => ({
    name: path.split('/').pop() as string,
    path,
    isDir,
    size: 0,
    mode: '0644',
    modAt: '2026-12-19T00:00:00Z',
  });

  // listing fakes a disk: each folder lists what `disk` holds for it right now.
  const fakeDisk = (disk: Record<string, ReturnType<typeof entry>[]>) =>
    vi.spyOn(apiClient, 'fsList').mockImplementation(async (_s, _t, path = '.') => {
      const entries = disk[path];
      if (!entries) throw new APIError(404, 'no such file or directory');
      return { path, entries };
    });

  it('shows a file renamed in the terminal inside an open folder, without a click', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const disk = {
        '.': [entry('/workspace/challenge-1', true)],
        '/workspace/challenge-1': [entry('/workspace/challenge-1/tfvars.json')],
      };
      fakeDisk(disk);
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);

      fireEvent.click(await screen.findByText('challenge-1'));
      expect(await screen.findByText('tfvars.json')).toBeInTheDocument();

      // mv tfvars.json terraform.tfvars.json
      disk['/workspace/challenge-1'] = [entry('/workspace/challenge-1/terraform.tfvars.json')];
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS + 10);

      expect(await screen.findByText('terraform.tfvars.json')).toBeInTheDocument();
      expect(screen.queryByText('tfvars.json')).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it('reloads open folders, not only the top one, when Refresh is clicked', async () => {
    const disk = {
      '.': [entry('/workspace/challenge-1', true)],
      '/workspace/challenge-1': [entry('/workspace/challenge-1/main.tf')],
    };
    fakeDisk(disk);
    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    fireEvent.click(await screen.findByText('challenge-1'));
    await screen.findByText('main.tf');

    disk['/workspace/challenge-1'] = [
      entry('/workspace/challenge-1/main.tf'),
      entry('/workspace/challenge-1/outputs.tf'),
    ];
    fireEvent.click(screen.getByTitle('Refresh files'));
    expect(await screen.findByText('outputs.tf')).toBeInTheDocument();
  });

  it('renames a file and keeps its open tab, under the new name', async () => {
    const disk = { '.': [entry('/workspace/vars.tf')] };
    fakeDisk(disk);
    vi.spyOn(apiClient, 'fsRead').mockResolvedValue({ path: 'vars.tf', content: 'x', size: 1 });
    const rename = vi.spyOn(apiClient, 'fsRename').mockImplementation(async (_s, _t, from, to) => {
      disk['.'] = [entry('/workspace/variables.tf')];
      return { from, to };
    });
    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    fireEvent.click(await screen.findByText('vars.tf'));
    await screen.findByLabelText('Close vars.tf');

    fireEvent.click(screen.getByLabelText('Rename vars.tf'));
    const input = screen.getByLabelText('New name for vars.tf');
    fireEvent.change(input, { target: { value: 'variables.tf' } });
    fireEvent.submit(input);

    await waitFor(() =>
      expect(rename).toHaveBeenCalledWith(
        'sess-1',
        'workstation',
        '/workspace/vars.tf',
        '/workspace/variables.tf',
      ),
    );
    expect(await screen.findByLabelText('Close variables.tf')).toBeInTheDocument();
    expect(screen.queryByLabelText('Close vars.tf')).not.toBeInTheDocument();
  });

  describe('keeps one tab for each file', () => {
    const newFile = (path: string) => {
      fireEvent.click(screen.getByTitle('New file'));
      fireEvent.change(screen.getByPlaceholderText('main.tf'), { target: { value: path } });
      fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    };
    const treeFile = (name: string) => within(screen.getByTestId('file-tree')).findByText(name);
    const rename = (from: string, to: string) => {
      fireEvent.click(screen.getByLabelText(`Rename ${from}`));
      const input = screen.getByLabelText(`New name for ${from}`);
      fireEvent.change(input, { target: { value: to } });
      fireEvent.submit(input);
    };

    it('uses the tab of a file made with New file when it is opened from the tree and its folder is renamed', async () => {
      const disk: Record<string, ReturnType<typeof entry>[]> = {
        '.': [entry('/workspace/lab', true)],
        '/workspace/lab': [],
      };
      fakeDisk(disk);
      vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({ path, content: 'x', size: 1 }));
      vi.spyOn(apiClient, 'fsWrite').mockImplementation(async (_s, _t, path) => {
        disk['/workspace/lab'] = [entry('/workspace/lab/outputs.tf')];
        return { path, size: 0 };
      });
      vi.spyOn(apiClient, 'fsRename').mockImplementation(async (_s, _t, from, to) => {
        disk['.'] = [entry('/workspace/challenge-1', true)];
        disk['/workspace/challenge-1'] = [entry('/workspace/challenge-1/outputs.tf')];
        return { from, to };
      });
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByText('lab'));
      newFile('lab/outputs.tf'); // a path from the top folder; the tree has absolute paths
      await screen.findByLabelText('Close outputs.tf');

      fireEvent.click(await treeFile('outputs.tf'));
      await act(async () => {});
      expect(screen.getAllByLabelText('Close outputs.tf')).toHaveLength(1);

      rename('lab', 'challenge-1');
      expect(await screen.findByText('/workspace/challenge-1/outputs.tf')).toBeInTheDocument();
      expect(screen.getAllByLabelText('Close outputs.tf')).toHaveLength(1);
    });

    it('marks the file in the tree when its tab was opened by a relative path', async () => {
      fakeDisk({ '.': [entry('/workspace/main.tf')] });
      vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({ path, content: 'x', size: 1 }));
      render(
        <EditorWorkspace
          sessionId="sess-1"
          targets={[workstationTarget]}
          openFileRequest={{ targetId: 'workstation', path: 'main.tf', seq: 1 }}
        />,
      );
      fireEvent.change(await screen.findByLabelText('Code editor'), { target: { value: 'edited' } });
      const row = (await treeFile('main.tf')).closest('[draggable="true"]') as HTMLElement;
      expect(within(row).getByLabelText('Unsaved changes')).toBeInTheDocument();
    });

    /** Opens main.tf and outputs.tf, and then deletes outputs.tf as a command in the terminal would. */
    const openBothAndDeleteOutputs = async (edit?: string) => {
      const disk = { '.': [entry('/workspace/main.tf'), entry('/workspace/outputs.tf')] };
      fakeDisk(disk);
      vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({
        path,
        content: path.endsWith('main.tf') ? 'from main' : 'from outputs',
        size: 1,
      }));
      const fsRename = vi.spyOn(apiClient, 'fsRename').mockImplementation(async (_s, _t, from, to) => {
        disk['.'] = [entry('/workspace/outputs.tf')];
        return { from, to };
      });
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await treeFile('main.tf'));
      await screen.findByLabelText('Close main.tf');
      fireEvent.click(await treeFile('outputs.tf'));
      await screen.findByLabelText('Close outputs.tf');
      if (edit) fireEvent.change(await screen.findByLabelText('Code editor'), { target: { value: edit } });
      disk['.'] = [entry('/workspace/main.tf')];
      return fsRename;
    };

    it('replaces the tab of a deleted file when another file takes its name', async () => {
      await openBothAndDeleteOutputs();
      rename('main.tf', 'outputs.tf');
      await waitFor(() => expect(screen.queryByLabelText('Close main.tf')).not.toBeInTheDocument());
      expect(screen.getAllByLabelText('Close outputs.tf')).toHaveLength(1);
      expect(screen.getByLabelText('Code editor')).toHaveValue('from main');
    });

    it('does not rename over a tab with unsaved edits', async () => {
      const fsRename = await openBothAndDeleteOutputs('my edits');
      rename('main.tf', 'outputs.tf');
      expect(await screen.findByRole('alert')).toHaveTextContent('outputs.tf is open with unsaved edits');
      expect(fsRename).not.toHaveBeenCalled();
      expect(screen.getByLabelText('Code editor')).toHaveValue('my edits');
    });
  });

  it('says so when the new name is taken', async () => {
    fakeDisk({ '.': [entry('/workspace/a.tf'), entry('/workspace/b.tf')] });
    vi.spyOn(apiClient, 'fsRename').mockRejectedValue(new APIError(409, 'File already exists'));
    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    await screen.findByText('a.tf');

    fireEvent.click(screen.getByLabelText('Rename a.tf'));
    const input = screen.getByLabelText('New name for a.tf');
    fireEvent.change(input, { target: { value: 'b.tf' } });
    fireEvent.submit(input);

    expect(await screen.findByRole('alert')).toHaveTextContent('b.tf already exists');
  });

  it('deletes a file only after confirmation, and closes its tab', async () => {
    const disk = { '.': [entry('/workspace/main.tf')] };
    fakeDisk(disk);
    vi.spyOn(apiClient, 'fsRead').mockResolvedValue({ path: 'main.tf', content: 'x', size: 1 });
    const del = vi.spyOn(apiClient, 'fsDelete').mockImplementation(async (_s, _t, path) => {
      disk['.'] = [];
      return { path, deleted: true };
    });
    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    fireEvent.click(await screen.findByText('main.tf'));
    await screen.findByLabelText('Close main.tf');

    fireEvent.click(screen.getByLabelText('Delete main.tf'));
    const dialog = screen.getByRole('alertdialog', { name: 'Delete main.tf?' });
    expect(del).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

    await waitFor(() =>
      expect(del).toHaveBeenCalledWith('sess-1', 'workstation', '/workspace/main.tf'),
    );
    await waitFor(() =>
      expect(screen.queryByLabelText('Close main.tf')).not.toBeInTheDocument(),
    );
    expect(await screen.findByText('Directory empty')).toBeInTheDocument();
  });

  describe('new items in a folder', () => {
    const nested = () => ({
      '.': [entry('/workspace/challenge-3', true)],
      '/workspace/challenge-3': [entry('/workspace/challenge-3/base-folder', true)],
      '/workspace/challenge-3/base-folder': [] as ReturnType<typeof entry>[],
    });
    const base = '/workspace/challenge-3/base-folder';
    const create = (label: string, name: string) => {
      const input = screen.getByRole('textbox', { name: label });
      fireEvent.change(input, { target: { value: name } });
      fireEvent.submit(input);
    };

    it('opens the folder and creates a file in it', async () => {
      const disk = nested();
      fakeDisk(disk);
      const read = vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({ path, content: '', size: 0 }));
      const write = vi.spyOn(apiClient, 'fsWrite').mockImplementation(async (_s, _t, path) => {
        disk[base] = [entry(path)];
        return { path, size: 0 };
      });
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByText('challenge-3'));
      fireEvent.click(await screen.findByLabelText('New file in base-folder'));
      create('New file in base-folder', 'outputs.tf');

      const tree = within(screen.getByTestId('file-tree'));
      expect(await tree.findByText('outputs.tf')).toBeInTheDocument();
      expect(write).toHaveBeenCalledWith('sess-1', 'workstation', `${base}/outputs.tf`, '', { createOnly: true });
      expect(await screen.findByLabelText('Close outputs.tf')).toBeInTheDocument();
      expect(read).toHaveBeenCalledWith('sess-1', 'workstation', `${base}/outputs.tf`);
      expect(screen.queryByRole('textbox', { name: 'New file in base-folder' })).not.toBeInTheDocument();
    });

    it('creates a folder in it, and the top button still uses the top folder', async () => {
      fakeDisk(nested());
      const mkdir = vi.spyOn(apiClient, 'fsMkdir').mockImplementation(async (_s, _t, path) => ({ path, created: true }));
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByLabelText('New folder in challenge-3'));
      create('New folder in challenge-3', 'modules');
      await waitFor(() =>
        expect(mkdir).toHaveBeenLastCalledWith('sess-1', 'workstation', '/workspace/challenge-3/modules'),
      );
      await waitFor(() => expect(screen.queryByRole('textbox')).not.toBeInTheDocument());

      fireEvent.click(screen.getByTitle('New folder'));
      create('New folder', 'shared');
      await waitFor(() => expect(mkdir).toHaveBeenLastCalledWith('sess-1', 'workstation', 'shared'));
    });

    it('offers to open a file that is already in the folder', async () => {
      fakeDisk(nested());
      vi.spyOn(apiClient, 'fsWrite').mockRejectedValue(new APIError(409, 'File already exists'));
      const read = vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({ path, content: 'x', size: 1 }));
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByLabelText('New file in challenge-3'));
      create('New file in challenge-3', 'main.tf');
      fireEvent.click(await screen.findByRole('button', { name: 'Open existing file' }));
      await waitFor(() =>
        expect(read).toHaveBeenCalledWith('sess-1', 'workstation', '/workspace/challenge-3/main.tf'),
      );
    });

    it('closes the name field on Escape or Cancel, and when a folder around it closes', async () => {
      fakeDisk(nested());
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByText('challenge-3'));
      fireEvent.click(await screen.findByLabelText('New file in base-folder'));
      fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Escape' });
      expect(screen.queryByRole('textbox')).not.toBeInTheDocument();

      fireEvent.click(screen.getByLabelText('New file in base-folder'));
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
      expect(screen.queryByRole('textbox')).not.toBeInTheDocument();

      fireEvent.click(screen.getByLabelText('New file in base-folder'));
      fireEvent.click(screen.getByText('challenge-3'));
      fireEvent.click(screen.getByText('challenge-3'));
      expect(await screen.findByText('base-folder')).toBeInTheDocument();
      expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
    });
  });

  describe('drag and drop', () => {
    const dt = () => ({ setData: () => {}, effectAllowed: '', dropEffect: '' });
    const row = (name: string) =>
      within(screen.getByTestId('file-tree'))
        .getByText(name)
        .closest('[draggable="true"]') as HTMLElement;
    const drag = (from: HTMLElement, onto: HTMLElement) => {
      fireEvent.dragStart(from, { dataTransfer: dt() });
      fireEvent.dragOver(onto, { dataTransfer: dt() });
      fireEvent.drop(onto, { dataTransfer: dt() });
      fireEvent.dragEnd(from, { dataTransfer: dt() });
    };

    it('moves a file into a folder, and its open tab follows it', async () => {
      const disk = {
        '.': [entry('/workspace/challenge-1', true), entry('/workspace/tfvars.json')],
        '/workspace/challenge-1': [entry('/workspace/challenge-1/main.tf')],
      };
      fakeDisk(disk);
      vi.spyOn(apiClient, 'fsRead').mockResolvedValue({ path: 'tfvars.json', content: '{}', size: 2 });
      const rename = vi.spyOn(apiClient, 'fsRename').mockImplementation(async (_s, _t, from, to) => {
        disk['.'] = [entry('/workspace/challenge-1', true)];
        disk['/workspace/challenge-1'] = [
          entry('/workspace/challenge-1/main.tf'),
          entry('/workspace/challenge-1/tfvars.json'),
        ];
        return { from, to };
      });
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByText('tfvars.json'));
      await screen.findByLabelText('Close tfvars.json');

      drag(row('tfvars.json'), row('challenge-1'));

      await waitFor(() =>
        expect(rename).toHaveBeenCalledWith(
          'sess-1',
          'workstation',
          '/workspace/tfvars.json',
          '/workspace/challenge-1/tfvars.json',
        ),
      );
      // The folder opens to show where the file went.
      expect(await screen.findByText('main.tf')).toBeInTheDocument();
      expect(screen.getByLabelText('Close tfvars.json')).toBeInTheDocument();
      fireEvent.click(screen.getByLabelText('Rename tfvars.json'));
      expect(screen.getByLabelText('New name for tfvars.json')).toBeInTheDocument();
    });

    it('moves a file out of a folder when dropped on the empty part of the tree', async () => {
      const disk = {
        '.': [entry('/workspace/challenge-1', true)],
        '/workspace/challenge-1': [entry('/workspace/challenge-1/main.tf')],
      };
      fakeDisk(disk);
      const rename = vi
        .spyOn(apiClient, 'fsRename')
        .mockImplementation(async (_s, _t, from, to) => ({ from, to }));
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      fireEvent.click(await screen.findByText('challenge-1'));
      await screen.findByText('main.tf');

      drag(row('main.tf'), screen.getByTestId('file-tree'));

      await waitFor(() =>
        expect(rename).toHaveBeenCalledWith(
          'sess-1',
          'workstation',
          '/workspace/challenge-1/main.tf',
          '/workspace/main.tf',
        ),
      );
    });

    it('does not move a folder into itself, or a file to where it already is', async () => {
      const disk = {
        '.': [entry('/workspace/challenge-1', true), entry('/workspace/main.tf')],
        '/workspace/challenge-1': [],
      };
      fakeDisk(disk);
      const rename = vi.spyOn(apiClient, 'fsRename');
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      await screen.findByText('main.tf');

      drag(row('challenge-1'), row('challenge-1'));
      drag(row('main.tf'), screen.getByTestId('file-tree'));
      drag(row('main.tf'), row('main.tf'));

      expect(rename).not.toHaveBeenCalled();
    });

    it('says so when the folder already has an item with that name', async () => {
      fakeDisk({
        '.': [entry('/workspace/challenge-1', true), entry('/workspace/main.tf')],
        '/workspace/challenge-1': [entry('/workspace/challenge-1/main.tf')],
      });
      vi.spyOn(apiClient, 'fsRename').mockRejectedValue(new APIError(409, 'File already exists'));
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      await screen.findByText('main.tf');

      drag(row('main.tf'), row('challenge-1'));

      expect(
        await screen.findByText('Move main.tf: challenge-1 already has an item named main.tf'),
      ).toBeInTheDocument();
    });
  });

  it('stops polling while hidden and resumes immediately when visible again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let visibility: DocumentVisibilityState = 'visible';
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibility,
    });
    try {
      const list = vi.spyOn(apiClient, 'fsList').mockResolvedValue({
        path: '.',
        entries: [entry('/workspace/main.tf')],
      });
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      await screen.findByText('main.tf');
      const afterLoad = list.mock.calls.length;

      visibility = 'hidden';
      act(() => {
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await vi.advanceTimersByTimeAsync(TREE_POLL_MAX_MS * 2);
      expect(list.mock.calls.length).toBe(afterLoad);

      visibility = 'visible';
      act(() => {
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await waitFor(() => expect(list.mock.calls.length).toBe(afterLoad + 1));
    } finally {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        value: 'visible',
      });
      vi.useRealTimers();
    }
  });

  it('backs off tree polling when unchanged and resets when entries change', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let entries = [entry('/workspace/a.tf')];
      const list = vi.spyOn(apiClient, 'fsList').mockImplementation(async () => ({
        path: '.',
        entries,
      }));
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      await screen.findByText('a.tf');
      const start = list.mock.calls.length;

      // First unchanged poll at 1x.
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS);
      await waitFor(() => expect(list.mock.calls.length).toBe(start + 1));

      // Next poll backs off to 2x: nothing fires at 1x.
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS);
      expect(list.mock.calls.length).toBe(start + 1);
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS);
      await waitFor(() => expect(list.mock.calls.length).toBe(start + 2));

      // Next poll backs off to 4x: nothing fires before 4x.
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS * 3);
      expect(list.mock.calls.length).toBe(start + 2);
      entries = [entry('/workspace/a.tf'), entry('/workspace/b.tf')];
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS);
      await waitFor(() => expect(list.mock.calls.length).toBe(start + 3));
      expect(await screen.findByText('b.tf')).toBeInTheDocument();

      // After a change, delay resets back to 1x.
      await vi.advanceTimersByTimeAsync(TREE_POLL_MS);
      await waitFor(() => expect(list.mock.calls.length).toBe(start + 4));
    } finally {
      vi.useRealTimers();
    }
  });

  describe('path of a file tab', () => {
    const open = async (name: string, index = 0) =>
      fireEvent.click((await within(screen.getByTestId('file-tree')).findAllByText(name))[index]);
    const fileTabs = () =>
      screen.getAllByLabelText('Close main.tf').map((close) => close.previousElementSibling as HTMLElement);

    it('shows on hover, from the top of the tree, for files with the same name', async () => {
      fakeDisk({
        '.': [entry('/workspace/lab', true), entry('/workspace/main.tf')],
        '/workspace/lab': [entry('/workspace/lab/main.tf')],
      });
      vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({ path, content: 'x', size: 1 }));
      render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
      await open('lab');
      await waitFor(() => expect(within(screen.getByTestId('file-tree')).getAllByText('main.tf')).toHaveLength(2));
      await open('main.tf', 0);
      await waitFor(() => expect(screen.getAllByLabelText('Close main.tf')).toHaveLength(1));
      await open('main.tf', 1);
      await waitFor(() => expect(screen.getAllByLabelText('Close main.tf')).toHaveLength(2));

      const [inLab, atTop] = fileTabs();
      expect(inLab).toHaveAttribute('aria-description', 'lab/main.tf');
      expect(atTop).toHaveAttribute('aria-description', 'main.tf');

      expect(screen.queryByText('lab/main.tf')).not.toBeInTheDocument();
      const tab = inLab.parentElement as HTMLElement;
      fireEvent.pointerEnter(tab, { pointerType: 'mouse' });
      fireEvent.mouseEnter(tab);
      fireEvent.mouseMove(tab);
      expect(await screen.findByText('lab/main.tf', {}, { timeout: 3000 })).toBeInTheDocument();
    });

    it('names the machine when the lab has files on more than one', async () => {
      fakeDisk({ '.': [entry('/workspace/main.tf')] });
      vi.spyOn(apiClient, 'fsRead').mockImplementation(async (_s, _t, path) => ({ path, content: 'x', size: 1 }));
      render(
        <EditorWorkspace
          sessionId="sess-1"
          targets={[workstationTarget, { ...workstationTarget, id: 'db', label: 'Database', default: false }]}
        />,
      );
      await open('main.tf');
      await screen.findByLabelText('Close main.tf');
      expect(fileTabs()[0]).toHaveAttribute('aria-description', 'Workstation: main.tf');
    });
  });

  it('shows an error without Directory empty when a folder cannot be read', async () => {
    vi.spyOn(apiClient, 'fsList').mockImplementation(async (_s, _t, path = '.') => {
      if (path === '.') throw new APIError(403, 'permission denied');
      return { path, entries: [] };
    });
    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    expect(await screen.findByText('permission denied')).toBeInTheDocument();
    expect(screen.queryByText('Directory empty')).not.toBeInTheDocument();
  });

  it('shows an error when expanding an unreadable subfolder', async () => {
    vi.spyOn(apiClient, 'fsList').mockImplementation(async (_s, _t, path = '.') => {
      if (path === '.') return { path, entries: [entry('/workspace/locked', true)] };
      throw new APIError(403, 'cannot read locked');
    });
    render(<EditorWorkspace sessionId="sess-1" targets={[workstationTarget]} />);
    fireEvent.click(await screen.findByText('locked'));
    expect(await screen.findByText('cannot read locked')).toBeInTheDocument();
  });
});
