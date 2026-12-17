import { themeColour } from '../../theme/themeColour';

export interface TerminalSize {
  cols: number;
  rows: number;
}

export interface TerminalEngine {
  readonly engineName: 'ghostty-web' | 'xterm';
  mount(container: HTMLElement): void;
  write(data: string | Uint8Array): void;
  onData(cb: (data: string) => void): () => void;
  onResize(cb: (size: TerminalSize) => void): () => void;
  focus(): void;
  setFontSize(size: number): void;
  fit(): TerminalSize | undefined;
  dispose(): void;
}

const ANSI_DARK = {
  black: '#0A0A0B',
  red: '#FF8A75',
  green: '#8FD9A0',
  yellow: '#EDAE2F',
  blue: '#8DBBE3',
  magenta: '#D9B3EE',
  cyan: '#86D3CC',
  white: '#F1EFEA',
  brightBlack: '#85827C',
  brightRed: '#FFB3A3',
  brightGreen: '#B5E8BF',
  brightYellow: '#FFD072',
  brightBlue: '#B5D4F0',
  brightMagenta: '#EACFF7',
  brightCyan: '#B0E6E1',
  brightWhite: '#FFFFFF',
};

// Programs print "white" and "yellow" text expecting a dark background, so these are dark enough to read on a light one.
const ANSI_LIGHT: typeof ANSI_DARK = {
  black: '#1C1A18',
  red: '#B3261A',
  green: '#1B6B40',
  yellow: '#7E5400',
  blue: '#2B57A8',
  magenta: '#7A3A94',
  cyan: '#0F666D',
  white: '#5C5851',
  brightBlack: '#6B6760',
  brightRed: '#C2331F',
  brightGreen: '#237A4B',
  brightYellow: '#8A5E00',
  brightBlue: '#3566BE',
  brightMagenta: '#8C4AA6',
  brightCyan: '#14747B',
  brightWhite: '#3A3733',
};

/** The terminal colours for the theme the page has now. */
export function terminalTheme() {
  return {
    ...(document.documentElement.dataset.theme === 'dark' ? ANSI_DARK : ANSI_LIGHT),
    background: themeColour('term'),
    foreground: themeColour('tink'),
    cursor: themeColour('tmark'),
    cursorAccent: themeColour('term'),
    selectionBackground: themeColour('tsel'),
    selectionForeground: themeColour('tink'),
  };
}
