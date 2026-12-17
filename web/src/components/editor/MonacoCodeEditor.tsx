import { useEffect, useRef } from 'react';
import * as monaco from 'monaco-editor';
import { useTheme } from '../../theme/ThemeProvider';
import { applyMonacoTheme, ensureMonacoConfigured } from './monacoSetup';

export interface CursorPosition {
  line: number;
  column: number;
}

export interface MonacoCodeEditorProps {
  value: string;
  language: string;
  path: string;
  readOnly?: boolean;
  onChange: (nextValue: string) => void;
  onSave: () => void;
  onCursorChange?: (pos: CursorPosition) => void;
}

export function MonacoCodeEditor({
  value,
  language,
  path,
  readOnly = false,
  onChange,
  onSave,
  onCursorChange,
}: MonacoCodeEditorProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const ignoreChangeRef = useRef(false);
  const onChangeRef = useRef(onChange);
  const onSaveRef = useRef(onSave);
  const onCursorRef = useRef(onCursorChange);
  const { theme, palette } = useTheme();

  onChangeRef.current = onChange;
  onSaveRef.current = onSave;
  onCursorRef.current = onCursorChange;

  useEffect(() => {
    ensureMonacoConfigured();
    const el = containerRef.current;
    if (!el) return;

    const editor = monaco.editor.create(el, {
      value,
      language,
      readOnly,
      fontFamily: '"JetBrains Mono", ui-monospace, Menlo, Consolas, monospace',
      fontSize: 13,
      lineHeight: 20,
      tabSize: 2,
      insertSpaces: true,
      automaticLayout: true,
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      padding: { top: 10, bottom: 10 },
      renderLineHighlight: 'line',
      smoothScrolling: true,
    });
    editorRef.current = editor;

    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
      onSaveRef.current();
    });

    const contentSub = editor.onDidChangeModelContent(() => {
      if (ignoreChangeRef.current) return;
      onChangeRef.current(editor.getValue());
    });

    const cursorSub = editor.onDidChangeCursorPosition((evt) => {
      onCursorRef.current?.({
        line: evt.position.lineNumber,
        column: evt.position.column,
      });
    });

    return () => {
      contentSub.dispose();
      cursorSub.dispose();
      editor.dispose();
      editorRef.current = null;
    };
    // Mount once cleanly and sync model/theme via dedicated effects below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    editorRef.current?.updateOptions({ readOnly });
  }, [readOnly]);

  useEffect(() => {
    applyMonacoTheme(theme);
  }, [theme, palette]);

  useEffect(() => {
    const editor = editorRef.current;
    if (!editor) return;
    const model = editor.getModel();
    if (!model) return;

    if (model.getLanguageId() !== language) {
      monaco.editor.setModelLanguage(model, language);
    }
    if (editor.getValue() !== value) {
      ignoreChangeRef.current = true;
      editor.setValue(value);
      ignoreChangeRef.current = false;
    }
    editor.setScrollTop(0);
    onCursorRef.current?.({ line: 1, column: 1 });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path, language]);

  useEffect(() => {
    const editor = editorRef.current;
    if (!editor) return;
    if (editor.getValue() !== value) {
      const pos = editor.getPosition();
      ignoreChangeRef.current = true;
      editor.setValue(value);
      ignoreChangeRef.current = false;
      if (pos) {
        editor.setPosition(pos);
      }
    }
  }, [value]);

  return <div ref={containerRef} className="h-full w-full" />;
}
