import { FitAddon } from '@xterm/addon-fit';
import { Terminal } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import {
  terminalTheme,
  type TerminalEngine,
  type TerminalSize,
} from './TerminalEngine';

export class XtermAdapter implements TerminalEngine {
  readonly engineName = 'xterm' as const;
  private term: Terminal;
  private fitAddon: FitAddon;
  private observer: ResizeObserver | null = null;
  private disposables: Array<{ dispose: () => void }> = [];

  constructor(fontSize: number) {
    this.term = new Terminal({
      fontFamily: '"JetBrains Mono", ui-monospace, Menlo, Consolas, monospace',
      fontSize,
      cursorBlink: true,
      theme: terminalTheme(),
      scrollback: 5000,
    });
    this.fitAddon = new FitAddon();
    this.term.loadAddon(this.fitAddon);
  }

  mount(container: HTMLElement): void {
    this.term.open(container);
    this.fitAddon.fit();
    this.observer = new ResizeObserver(() => {
      try {
        this.fitAddon.fit();
      } catch {
        // Container may temporarily report zero size during layout shifts.
      }
    });
    this.observer.observe(container);
  }

  write(data: string | Uint8Array): void {
    this.term.write(data);
  }

  onData(cb: (data: string) => void): () => void {
    const sub = this.term.onData(cb);
    this.disposables.push(sub);
    return () => sub.dispose();
  }

  onResize(cb: (size: TerminalSize) => void): () => void {
    const sub = this.term.onResize((sz) => cb({ cols: sz.cols, rows: sz.rows }));
    this.disposables.push(sub);
    return () => sub.dispose();
  }

  focus(): void {
    this.term.focus();
  }

  setFontSize(size: number): void {
    this.term.options.fontSize = size;
    this.fitAddon.fit();
  }

  fit(): TerminalSize | undefined {
    this.fitAddon.fit();
    const dims = this.fitAddon.proposeDimensions();
    if (!dims) return undefined;
    return { cols: dims.cols, rows: dims.rows };
  }

  dispose(): void {
    if (this.observer) {
      this.observer.disconnect();
      this.observer = null;
    }
    for (const d of this.disposables) {
      try {
        d.dispose();
      } catch {
        // Ignore duplicate disposal.
      }
    }
    this.disposables = [];
    this.fitAddon.dispose();
    this.term.dispose();
  }
}
