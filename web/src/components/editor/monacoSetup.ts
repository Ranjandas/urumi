import * as monaco from 'monaco-editor';
import editorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import cssWorker from 'monaco-editor/language/css/css.worker.js?worker';
import htmlWorker from 'monaco-editor/language/html/html.worker.js?worker';
import jsonWorker from 'monaco-editor/language/json/json.worker.js?worker';
import tsWorker from 'monaco-editor/language/typescript/ts.worker.js?worker';
import { themeColour } from '../../theme/themeColour';

/**
 * Which worker answers each language's requests. Monaco asks with the language's
 * label, and a language sent to the general worker logs errors there.
 */
export function workerFor(label: string): 'css' | 'html' | 'json' | 'ts' | 'editor' {
  switch (label) {
    case 'css':
    case 'scss':
    case 'less':
      return 'css';
    case 'html':
    case 'handlebars':
    case 'razor':
      return 'html';
    case 'json':
      return 'json';
    case 'typescript':
    case 'javascript':
      return 'ts';
    default:
      return 'editor';
  }
}

const workers = {
  css: cssWorker,
  html: htmlWorker,
  json: jsonWorker,
  ts: tsWorker,
  editor: editorWorker,
};

let initialized = false;

export function ensureMonacoConfigured(): void {
  if (initialized) return;
  initialized = true;

  (
    self as unknown as {
      MonacoEnvironment?: { getWorker: (id: string, label: string) => Worker };
    }
  ).MonacoEnvironment = {
    getWorker(_moduleId: string, label: string) {
      return new workers[workerFor(label)]();
    },
  };
}

/** Gives the editor the colours the page has now. Call it again when the theme changes. */
export function applyMonacoTheme(theme: 'light' | 'dark'): void {
  const rule = (token: string, name: string, fontStyle?: string) => ({
    token,
    foreground: themeColour(name).replace('#', ''),
    fontStyle,
  });

  monaco.editor.defineTheme('urumi', {
    base: theme === 'dark' ? 'vs-dark' : 'vs',
    inherit: true,
    rules: [
      rule('', 'ink'),
      rule('keyword', 'sk', 'bold'),
      rule('string', 'ss'),
      rule('number', 'sn'),
      rule('comment', 'sc', 'italic'),
      rule('type', 'st'),
      rule('identifier', 'sp'),
    ],
    colors: {
      'editor.background': themeColour('surface'),
      'editor.foreground': themeColour('ink'),
      'editorLineNumber.foreground': themeColour('ink3'),
      'editorLineNumber.activeForeground': themeColour('ink'),
      'editor.lineHighlightBackground': themeColour('well'),
      'editorCursor.foreground': themeColour('accent'),
      'editor.selectionBackground': themeColour('tint'),
      'editorIndentGuide.background': themeColour('line'),
    },
  });
  monaco.editor.setTheme('urumi');
}
