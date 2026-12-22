import { APIError } from '../../api/client';
import type { AnswerRecord } from '../../api/types';

const TYPING_DELAY_MS = 350;
const RETRY_DELAYS_MS = [1000, 2000, 4000, 8000, 15000];

export interface SaveState {
  /** "saving" from the first unsaved key press. "failed" until a save works, also while Urumi tries again. */
  status: 'saving' | 'saved' | 'failed';
  /** Why the last save failed. */
  reason?: string;
  /** Urumi tries again by itself. */
  retrying?: boolean;
}

interface Entry {
  /** The latest edit that the server hasn't confirmed. */
  unsaved: AnswerRecord | null;
  sending: Promise<void> | null;
  timer: number | null;
  failures: number;
}

export interface AnswerSaverOptions {
  save: (record: AnswerRecord) => Promise<AnswerRecord>;
  /** Gets what the server stored. The person may have typed more since, so don't show its text. */
  onSaved: (saved: AnswerRecord) => void;
  onStates: (states: Record<string, SaveState>) => void;
}

/** Errors that another try can't fix: the session isn't running, or the request itself is wrong. */
function isFinal(err: unknown): boolean {
  return err instanceof APIError && err.status >= 400 && err.status < 500;
}

function reasonFor(err: unknown): string {
  if (!(err instanceof APIError)) return "Urumi can't be reached. Check that it is still running.";
  if (err.status === 409) return "The session isn't running, so answers can't be changed.";
  return err.message;
}

/**
 * Saves answers as the person works. Each question has one save under way at a time, and always ends with its
 * latest edit, so an older one can't win. An edit is kept until the server confirms it.
 */
export class AnswerSaver {
  private entries = new Map<string, Entry>();
  private states: Record<string, SaveState> = {};
  private running = true;
  private stopped = false;

  constructor(private readonly options: AnswerSaverOptions) {}

  edit(record: AnswerRecord, immediate: boolean) {
    const id = record.questionId;
    let entry = this.entries.get(id);
    if (!entry) {
      entry = { unsaved: null, sending: null, timer: null, failures: 0 };
      this.entries.set(id, entry);
    }
    entry.unsaved = record;
    if (this.states[id]?.status !== 'failed') this.setState(id, { status: 'saving' });
    if (immediate) {
      this.send(id, entry).catch(() => undefined);
    } else {
      this.sendLater(id, entry, TYPING_DELAY_MS);
    }
  }

  /** Saves every unsaved edit now. Rejects if one of them can't be saved. */
  async flush(): Promise<void> {
    const sends = [...this.entries]
      .filter(([, entry]) => entry.unsaved || entry.sending)
      .map(([id, entry]) => this.send(id, entry));
    const failed = (await Promise.allSettled(sends)).find((r) => r.status === 'rejected');
    if (failed) throw failed.reason;
  }

  /** Says whether the session accepts answers. Edits that failed are tried again when it does. */
  setRunning(running: boolean) {
    if (running === this.running) return;
    this.running = running;
    if (running) {
      this.flush().catch(() => undefined);
      return;
    }
    for (const [id, entry] of this.entries) {
      if (this.states[id]?.status !== 'failed') continue;
      this.clearTimer(entry);
      this.setState(id, { ...this.states[id], retrying: false });
    }
  }

  start() {
    this.stopped = false;
  }

  /** Sends what is left once, for when the page is left. */
  stop() {
    this.stopped = true;
    for (const entry of this.entries.values()) this.clearTimer(entry);
    if (this.running) this.flush().catch(() => undefined);
  }

  private send(id: string, entry: Entry): Promise<void> {
    this.clearTimer(entry);
    entry.sending ??= this.sendLatest(id, entry).finally(() => {
      entry.sending = null;
    });
    return entry.sending;
  }

  private async sendLatest(id: string, entry: Entry) {
    while (entry.unsaved) {
      const record = entry.unsaved;
      let saved: AnswerRecord;
      try {
        saved = await this.options.save(record);
      } catch (err) {
        const retrying = !isFinal(err) && this.running && !this.stopped;
        this.setState(id, { status: 'failed', reason: reasonFor(err), retrying });
        if (retrying) {
          const delay = RETRY_DELAYS_MS[Math.min(entry.failures, RETRY_DELAYS_MS.length - 1)];
          this.sendLater(id, entry, delay);
        }
        entry.failures++;
        throw err;
      }
      entry.failures = 0;
      this.options.onSaved(saved);
      // The person may have typed more while this was on its way.
      if (entry.unsaved === record) entry.unsaved = null;
    }
    this.clearTimer(entry);
    this.setState(id, { status: 'saved' });
  }

  private sendLater(id: string, entry: Entry, delay: number) {
    this.clearTimer(entry);
    entry.timer = window.setTimeout(() => {
      this.send(id, entry).catch(() => undefined);
    }, delay);
  }

  private clearTimer(entry: Entry) {
    if (entry.timer !== null) window.clearTimeout(entry.timer);
    entry.timer = null;
  }

  private setState(id: string, state: SaveState) {
    this.states = { ...this.states, [id]: state };
    if (!this.stopped) this.options.onStates(this.states);
  }
}
