import { describe, expect, it, vi } from 'vitest';

vi.mock('monaco-editor', () => ({}));
vi.mock('monaco-editor/editor/editor.worker.js?worker', () => ({ default: class {} }));
vi.mock('monaco-editor/language/css/css.worker.js?worker', () => ({ default: class {} }));
vi.mock('monaco-editor/language/html/html.worker.js?worker', () => ({ default: class {} }));
vi.mock('monaco-editor/language/json/json.worker.js?worker', () => ({ default: class {} }));
vi.mock('monaco-editor/language/typescript/ts.worker.js?worker', () => ({ default: class {} }));

const { workerFor } = await import('./monacoSetup');

describe('workerFor', () => {
  it('sends each language to its own worker', () => {
    expect(workerFor('html')).toBe('html');
    expect(workerFor('css')).toBe('css');
    expect(workerFor('scss')).toBe('css');
    expect(workerFor('javascript')).toBe('ts');
    expect(workerFor('typescript')).toBe('ts');
    expect(workerFor('json')).toBe('json');
  });

  it('sends everything else to the general worker', () => {
    expect(workerFor('editorWorkerService')).toBe('editor');
    expect(workerFor('yaml')).toBe('editor');
  });
});
