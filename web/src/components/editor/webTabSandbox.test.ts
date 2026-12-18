import { describe, expect, it } from 'vitest';
import { WEB_TAB_SANDBOX } from './EditorWorkspace';

describe('WEB_TAB_SANDBOX', () => {
  const allowed = WEB_TAB_SANDBOX.split(' ');

  it("doesn't let a lab page navigate the Urumi page", () => {
    expect(allowed.some((a) => a.startsWith('allow-top-navigation'))).toBe(false);
  });

  it('keeps what lab consoles need, including signing in', () => {
    for (const a of ['allow-scripts', 'allow-same-origin', 'allow-forms', 'allow-popups']) {
      expect(allowed).toContain(a);
    }
  });
});
