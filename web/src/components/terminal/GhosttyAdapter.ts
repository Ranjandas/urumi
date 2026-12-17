import { FitAddon, Ghostty, Terminal } from 'ghostty-web';
import {
  terminalTheme,
  type TerminalEngine,
  type TerminalSize,
} from './TerminalEngine';

export class GhosttyAdapter implements TerminalEngine {
  readonly engineName = 'ghostty-web' as const;
  private term: Terminal;
  private fitAddon: FitAddon;
  private disposables: Array<{ dispose: () => void }> = [];

  private constructor(ghostty: Ghostty, fontSize: number) {
    this.term = new Terminal({
      ghostty,
      fontFamily: '"JetBrains Mono", ui-monospace, Menlo, Consolas, monospace',
      fontSize,
      cursorBlink: true,
      theme: terminalTheme(),
      scrollback: 5000,
    });
    this.fitAddon = new FitAddon();
    this.term.loadAddon(this.fitAddon);
  }

  static async create(fontSize: number): Promise<GhosttyAdapter> {
    // One instance for each terminal. Terminals that share one can show the text and colours of a closed terminal.
    return new GhosttyAdapter(await Ghostty.load(), fontSize);
  }

  mount(container: HTMLElement): void {
    this.term.open(container);
    // ghostty-web makes the container editable, so the browser would draw its own
    // text cursor next to the one the terminal draws.
    container.style.caretColor = 'transparent';
    this.fitAddon.observeResize();
    this.fitAddon.fit();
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
