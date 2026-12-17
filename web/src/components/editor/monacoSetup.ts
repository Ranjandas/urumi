import * as monaco from 'monaco-editor';
import editorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import { themeColour } from '../../theme/themeColour';
import jsonWorker from 'monaco-editor/language/json/json.worker.js?worker';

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
      if (label === 'json') {
        return new jsonWorker();
      }
      return new editorWorker();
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
