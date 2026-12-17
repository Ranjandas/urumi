import '@testing-library/jest-dom/vitest';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { APIError, apiClient } from '../../api/client';
import type { TargetEndpoint } from '../../api/types';
import { EditorWorkspace } from './EditorWorkspace';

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
      );
    });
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
