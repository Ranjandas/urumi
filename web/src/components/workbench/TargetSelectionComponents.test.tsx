import '@testing-library/jest-dom/vitest';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import type { TargetEndpoint } from '../../api/types';
import { apiClient } from '../../api/client';
import { EditorWorkspace } from '../editor/EditorWorkspace';
import { ThemeProvider } from '../../theme/ThemeProvider';
import { TerminalPane } from '../terminal/TerminalPane';
import { EnvironmentDrawer } from './EnvironmentDrawer';
import { QuestionPane } from './QuestionPane';

vi.mock('../terminal/createTerminalEngine', () => ({
  createTerminalEngine: vi.fn(async () => ({
    engineName: 'xterm' as const,
    mount: vi.fn(),
    dispose: vi.fn(),
    write: vi.fn(),
    fit: vi.fn(() => ({ rows: 24, cols: 80 })),
    focus: vi.fn(),
    setFontSize: vi.fn(),
    onData: vi.fn(() => () => {}),
    onResize: vi.fn(() => () => {}),
  })),
}));

vi.mock('../editor/MonacoCodeEditor', () => ({
  MonacoCodeEditor: ({ value }: { value: string }) => (
    <textarea readOnly value={value} />
  ),
}));

const proxyFirstTarget: TargetEndpoint = {
  id: 'gopherstack',
  label: 'Gopherstack AWS Dashboard',
  host: 'gopherstack',
  urls: { web: 'http://127.0.0.1:8000/dashboard' },
  transport: { type: 'http-proxy', service: 'gopherstack', port: 8000, path: '/dashboard' },
  capabilities: { terminal: false, webTab: true },
};

const workstationLastTarget: TargetEndpoint = {
  id: 'workstation',
  label: 'Terraform Workstation',
  default: true,
  host: 'workstation',
  transport: { type: 'docker-exec', service: 'workstation', shell: ['/bin/sh'], workdir: '/workspace' },
  capabilities: {
    terminal: true,
    editor: { enabled: true, rootPath: '/workspace' },
  },
};

class MockWebSocket {
  static OPEN = 1;
  static instances: MockWebSocket[] = [];
  url: string;
  readyState = 1;
  binaryType = 'arraybuffer';
  onopen: (() => void) | null = null;
  onmessage: ((evt: MessageEvent) => void) | null = null;
  onclose: (() => void) | null = null;
  send = vi.fn();
  close = vi.fn();
  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }
}

beforeEach(() => {
  MockWebSocket.instances = [];
  vi.stubGlobal('WebSocket', MockWebSocket);
  vi.spyOn(apiClient, 'createTerminal').mockResolvedValue({
    termId: 'default',
    targetId: 'workstation',
    wsPath: '/api/sessions/sess-1/targets/workstation/pty?termId=default',
    ticket: 'tkt-1',
  });
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Target selection across workbench components', () => {
  it('TerminalPane opens on default:true workstation instead of gopherstack', async () => {
    render(
      <TerminalPane
        sessionId="sess-1"
        targets={[proxyFirstTarget, workstationLastTarget]}
        visible
      />,
      { wrapper: ThemeProvider },
    );

    expect(screen.getByText(/Terraform Workstation #1/)).toBeInTheDocument();
    expect(screen.queryByText(/Gopherstack/)).toBeNull();
    await waitFor(() => {
      expect(MockWebSocket.instances).toHaveLength(1);
    });
    expect(MockWebSocket.instances[0].url).toContain('ticket=tkt-1');
  });

  it('TerminalPane renders empty state when no target has terminal capability', () => {
    render(
      <TerminalPane
        sessionId="sess-1"
        targets={[proxyFirstTarget]}
        visible
      />,
    );

    expect(
      screen.getByText('No terminal targets available in this profile.'),
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'New terminal tab' })).toBeDisabled();
  });

  it('EditorWorkspace lists files for default:true workstation and excludes proxy-only targets', async () => {
    const fsListSpy = vi
      .spyOn(apiClient, 'fsList')
      .mockResolvedValue({ path: '.', entries: [] });

    render(
      <EditorWorkspace
        sessionId="sess-1"
        targets={[proxyFirstTarget, workstationLastTarget]}
      />,
    );

    await waitFor(() => {
      expect(fsListSpy).toHaveBeenCalledWith('sess-1', 'workstation', '.');
    });
    expect(fsListSpy).not.toHaveBeenCalledWith('sess-1', 'gopherstack', '.');
    expect(screen.getByText('Files (Terraform Workstation)')).toBeInTheDocument();
  });

  it('EditorWorkspace shows empty state without falling back when no target enables editor', () => {
    const fsListSpy = vi.spyOn(apiClient, 'fsList');

    render(
      <EditorWorkspace
        sessionId="sess-1"
        targets={[proxyFirstTarget]}
      />,
    );

    expect(fsListSpy).not.toHaveBeenCalled();
    expect(screen.getByText('No editor target available')).toBeInTheDocument();
    expect(screen.getByTitle('New file')).toBeDisabled();
  });

  it('EnvironmentDrawer hides terminal buttons for webTab-only targets', () => {
    render(
      <EnvironmentDrawer
        open
        onOpenChange={vi.fn()}
        sessionId="sess-1"
        profile="docker"
        targets={[proxyFirstTarget, workstationLastTarget]}
        outputs={{}}
        onNewTerminal={vi.fn()}
        onFocusTerminal={vi.fn()}
        onOpenWebTab={vi.fn()}
      />,
    );

    expect(screen.getAllByRole('button', { name: 'Focus terminal' })).toHaveLength(1);
    expect(screen.getAllByRole('button', { name: 'New terminal' })).toHaveLength(1);
    expect(screen.getAllByRole('button', { name: 'Open web tab' })).toHaveLength(1);
  });

  it('EnvironmentDrawer renders unsafe target URL schemes as plain text', () => {
    const targetWithUnsafeURL: TargetEndpoint = {
      ...proxyFirstTarget,
      urls: {
        safe: 'https://127.0.0.1:8000/docs',
        localFile: 'file:///etc/passwd',
        vscode: 'vscode://file/tmp/work',
      },
    };
    render(
      <EnvironmentDrawer
        open
        onOpenChange={vi.fn()}
        sessionId="sess-1"
        profile="docker"
        targets={[targetWithUnsafeURL]}
        outputs={{}}
        onNewTerminal={vi.fn()}
        onFocusTerminal={vi.fn()}
        onOpenWebTab={vi.fn()}
      />,
    );

    const safeLink = screen.getByRole('link', { name: /https:\/\/127\.0\.0\.1:8000\/docs/i });
    expect(safeLink).toHaveAttribute('href', 'https://127.0.0.1:8000/docs');
    expect(screen.getByText('file:///etc/passwd')).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /file:\/\/\/etc\/passwd/i })).toBeNull();
    expect(screen.getByText('vscode://file/tmp/work')).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /vscode:\/\//i })).toBeNull();
  });

  it('QuestionPane deep-links to the default terminal/editor target rather than the first alphabetical target', () => {
    const onFocusTerminal = vi.fn();
    const onOpenFile = vi.fn();

    render(
      <QuestionPane
        question={{
          id: 'q1',
          type: 'lab',
          domain: 'core',
          title: 'Create S3 bucket',
          weight: 100,
          promptMarkdown: 'Edit `main.tf` on your workstation.',
        }}
        index={0}
        totalQuestions={1}
        domains={[{ id: 'core', title: 'Core' }]}
        mode="practice"
        allowHints={false}
        answer={undefined}
        outputs={{}}
        targets={{
          gopherstack: proxyFirstTarget,
          workstation: workstationLastTarget,
        }}
        targetList={[proxyFirstTarget, workstationLastTarget]}
        saveStatus="saved"
        onUpdateAnswer={vi.fn()}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        onOpenFile={onOpenFile}
        onFocusTerminal={onFocusTerminal}
      />,
    );

    const goToBtn = screen.getByRole('button', { name: /Go to Terraform Workstation/i });
    goToBtn.click();
    expect(onFocusTerminal).toHaveBeenCalledWith('workstation');

    const openFileBtn = screen.getByRole('button', { name: /Open main\.tf/i });
    openFileBtn.click();
    expect(onOpenFile).toHaveBeenCalledWith('workstation', 'main.tf');
  });
});
