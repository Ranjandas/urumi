import '@testing-library/jest-dom/vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { SessionRecord } from '../api/types';
import { BuildingLab } from './BuildingLab';

const session = {
  id: 's1',
  profile: 'docker',
  driver: 'docker-compose',
  mode: 'practice',
  state: 'provisioning',
} as unknown as SessionRecord;

let sendLog: (line: string) => void;

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          sendLog = (line) =>
            controller.enqueue(
              new TextEncoder().encode(`event: log\ndata: ${JSON.stringify({ line })}\n\n`),
            );
        },
      });
      return new Response(body, { status: 200 });
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('follows the build log, but not while the reader has scrolled up', async () => {
  render(
    <BuildingLab session={session} packTitle="Pack" onEnterSession={vi.fn()} onCancelled={vi.fn()} />,
  );
  const log = screen.getByRole('region', { name: 'Build log' });
  // jsdom has no layout, so give the pane a size.
  let scrollHeight = 1000;
  Object.defineProperty(log, 'clientHeight', { value: 200 });
  Object.defineProperty(log, 'scrollHeight', { get: () => scrollHeight });

  await waitFor(() => expect(sendLog).toBeDefined());
  const add = async (line: string) => {
    act(() => sendLog(line));
    await screen.findByText(line);
  };

  await add('first');
  expect(log.scrollTop).toBe(1000);

  log.scrollTop = 100;
  fireEvent.scroll(log);
  scrollHeight = 1200;
  await add('second');
  expect(log.scrollTop).toBe(100);

  log.scrollTop = 1000;
  fireEvent.scroll(log);
  scrollHeight = 1400;
  await add('third');
  expect(log.scrollTop).toBe(1400);
});
