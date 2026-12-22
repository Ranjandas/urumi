import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { APIError, apiClient } from '../../api/client';
import type { TargetEndpoint } from '../../api/types';
import { ThemeProvider } from '../../theme/ThemeProvider';
import { PTY_CLOSE_BEHIND } from './catchUp';
import { TerminalPane } from './TerminalPane';

/** What the shells were sent to show, and the function that types into the last one. */
let shown: string[];
let typeKeys: (data: string) => void;
vi.mock('./createTerminalEngine', () => ({
  createTerminalEngine: async () => ({
    engineName: 'xterm',
    mount: () => {},
    write: (data: string | Uint8Array) => shown.push(typeof data === 'string' ? data : new TextDecoder().decode(data)),
    onData: (cb: (data: string) => void) => {
      typeKeys = cb;
      return () => {};
    },
    onResize: () => () => {},
    focus: () => {},
    setFontSize: () => {},
    fit: () => ({ rows: 24, cols: 80 }),
    dispose: () => {},
  }),
}));

class FakeSocket {
  static OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 0;
  sent: (string | Uint8Array)[] = [];
  onopen?: () => void;
  onmessage?: (e: { data: unknown }) => void;
  onclose?: (e: { code: number }) => void;
  constructor(readonly url: string) {
    FakeSocket.all.push(this);
  }
  send(data: string | Uint8Array) {
    this.sent.push(data);
  }
  close() {
    this.readyState = 3;
  }
  open = () =>
    act(async () => {
      this.readyState = 1;
      this.onopen?.();
    });
  end = (code: number) =>
    act(async () => {
      this.readyState = 3;
      this.onclose?.({ code });
    });
}

const target = (id: string) =>
  ({ id, label: id, capabilities: { terminal: true } }) as unknown as TargetEndpoint;
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
const sockets = () => FakeSocket.all;

const targets = [target('web')];
const open = async () => {
  render(
    <ThemeProvider>
      <TerminalPane sessionId="s1" targets={targets} visible />
    </ThemeProvider>,
  );
  await settle();
};

beforeEach(() => {
  shown = [];
  FakeSocket.all = [];
  vi.stubGlobal('WebSocket', FakeSocket);
  vi.spyOn(apiClient, 'listTerminals').mockResolvedValue({ terminals: [] });
  vi.spyOn(apiClient, 'createTerminal').mockImplementation(async (_s, targetId, payload) => ({
    targetId,
    termId: payload?.termId ?? '',
    wsPath: '',
    ticket: 'one-use',
  }));
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('connects a shell, tells it the size, and passes keys and output', async () => {
  await open();
  expect(sockets()).toHaveLength(1);
  expect(sockets()[0].url).toMatch(/\/api\/sessions\/s1\/targets\/web\/pty\?termId=default&ticket=one-use$/);
  await sockets()[0].open();
  expect(sockets()[0].sent).toEqual([JSON.stringify({ type: 'resize', rows: 24, cols: 80 })]);
  typeKeys('ls\r');
  const keys = sockets()[0].sent[1];
  expect(typeof keys === 'string' ? keys : new TextDecoder().decode(keys)).toBe('ls\r');
  act(() => sockets()[0].onmessage?.({ data: 'README.txt' }));
  expect(shown).toEqual(['README.txt']);
});

it('says when the shell is gone, and connects again on request', async () => {
  await open();
  await sockets()[0].open();
  expect(screen.queryByText('Disconnected')).toBeNull();
  await sockets()[0].end(1006);
  expect(screen.getByText('Disconnected')).toBeInTheDocument();
  fireEvent.click(screen.getByText('Reconnect'));
  await settle();
  expect(sockets()).toHaveLength(2);
  await sockets()[1].open();
  expect(screen.queryByText('Disconnected')).toBeNull();
});

it('connects again by itself after it fell behind the output', async () => {
  await open();
  await sockets()[0].open();
  await sockets()[0].end(PTY_CLOSE_BEHIND);
  await settle();
  expect(sockets()).toHaveLength(2);
  expect(screen.queryByText('Disconnected')).toBeNull();
});

it('says why a terminal did not open, and can trust a new host key', async () => {
  vi.mocked(apiClient.createTerminal).mockRejectedValueOnce(
    new APIError(409, 'The host key changed.', { code: 'host_key_changed', fingerprint: 'SHA256:new' }),
  );
  const trust = vi.spyOn(apiClient, 'trustHostKey').mockResolvedValue({ trusted: true });
  await open();
  expect(screen.getByRole('alert')).toHaveTextContent('The host key changed.');
  expect(sockets()).toHaveLength(0);
  fireEvent.click(screen.getByText('Trust the new key'));
  await settle();
  expect(trust).toHaveBeenCalledWith('s1', 'web', 'SHA256:new');
  expect(sockets()).toHaveLength(1);
  expect(screen.queryByRole('alert')).toBeNull();
});

it('opens and closes tabs, and brings back the terminals that are still open', async () => {
  vi.mocked(apiClient.listTerminals).mockResolvedValue({ terminals: [{ targetId: 'web', termId: 'old' }] });
  const remove = vi.spyOn(apiClient, 'deleteTerminal').mockResolvedValue(undefined as never);
  await open();
  expect(screen.getByText('web #2')).toBeInTheDocument();
  fireEvent.click(screen.getByLabelText('New terminal tab'));
  await settle();
  expect(screen.getByText('web #3')).toBeInTheDocument();
  expect(sockets()).toHaveLength(3);

  fireEvent.click(screen.getAllByLabelText('Close web terminal')[1]);
  await settle();
  expect(remove).toHaveBeenCalledExactlyOnceWith('s1', 'web', 'old');
  expect(screen.queryByText('web #3')).toBeNull();
});
