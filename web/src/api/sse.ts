import { authHeaders, clearAuthToken, notifyAuthRequired } from './auth';

export type SSEHandlers = Record<string, (data: string) => void>;

export interface StreamSSEOptions {
  signal: AbortSignal;
  onOpen?: () => void;
  onAuthError?: () => void;
}

function sleepWithSignal(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const onAbort = () => {
      window.clearTimeout(timer);
      resolve();
    };
    const timer = window.setTimeout(() => {
      signal.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

function dispatchFrame(rawFrame: string, handlers: SSEHandlers): void {
  let eventName = 'message';
  const dataLines: string[] = [];

  for (const line of rawFrame.split('\n')) {
    if (line === '' || line.startsWith(':')) {
      continue;
    }
    const colon = line.indexOf(':');
    const field = colon >= 0 ? line.slice(0, colon) : line;
    let value = colon >= 0 ? line.slice(colon + 1) : '';
    if (value.startsWith(' ')) {
      value = value.slice(1);
    }
    if (field === 'event') {
      eventName = value || 'message';
    } else if (field === 'data') {
      dataLines.push(value);
    }
  }

  if (dataLines.length === 0) return;
  const handler = handlers[eventName];
  if (handler) {
    handler(dataLines.join('\n'));
  }
}

/**
 * Streams Server-Sent Events over fetch() so bearer auth headers work without cookies.
 */
export async function streamSSE(
  url: string,
  handlers: SSEHandlers,
  options: StreamSSEOptions,
): Promise<void> {
  let attempt = 0;

  while (!options.signal.aborted) {
    try {
      const res = await fetch(url, {
        method: 'GET',
        credentials: 'omit',
        headers: {
          Accept: 'text/event-stream',
          ...authHeaders(),
        },
        signal: options.signal,
      });

      if (res.status === 401) {
        clearAuthToken();
        notifyAuthRequired();
        options.onAuthError?.();
        return;
      }

      if (!res.ok || !res.body) {
        return;
      }

      attempt = 0;
      options.onOpen?.();

      const reader = res.body.getReader();
      const decoder = new TextDecoder('utf-8');
      let buffer = '';

      while (!options.signal.aborted) {
        const { value, done } = await reader.read();
        if (done) {
          buffer += decoder.decode();
          break;
        }
        buffer += decoder.decode(value, { stream: true }).replace(/\r\n|\r/g, '\n');

        let sepIdx = buffer.indexOf('\n\n');
        while (sepIdx >= 0) {
          const frame = buffer.slice(0, sepIdx);
          buffer = buffer.slice(sepIdx + 2);
          if (frame.trim().length > 0) {
            dispatchFrame(frame, handlers);
          }
          sepIdx = buffer.indexOf('\n\n');
        }
      }

      if (buffer.trim().length > 0 && !options.signal.aborted) {
        dispatchFrame(buffer.replace(/\r\n|\r/g, '\n'), handlers);
      }
    } catch {
      if (options.signal.aborted) {
        return;
      }
    }

    if (options.signal.aborted) {
      return;
    }
    const backoffMs = Math.min(500 * 2 ** attempt, 5000);
    attempt += 1;
    await sleepWithSignal(backoffMs, options.signal);
  }
}
