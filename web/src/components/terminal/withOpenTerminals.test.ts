import { describe, expect, it } from 'vitest';
import { withOpenTerminals, type TerminalTab } from './TerminalPane';

const defaultTab: TerminalTab = { key: 'ws:default', termId: 'default', targetId: 'ws', label: 'Workstation' };
const targets = [{ id: 'ws', label: 'Workstation' }, { id: 'db' }];

describe('withOpenTerminals', () => {
  it('adds a tab for each open terminal a returning page has lost, in order', () => {
    const tabs = withOpenTerminals(
      [defaultTab],
      [
        { targetId: 'ws', termId: 'default' },
        { targetId: 'ws', termId: 'term-1' },
        { targetId: 'db', termId: 'term-2' },
      ],
      targets,
    );
    expect(tabs.map((t) => t.key)).toEqual(['ws:default', 'ws:term-1', 'db:term-2']);
    expect(tabs[2].label).toBe('db');
  });

  it('keeps the same tabs when nothing is missing, and skips unknown targets', () => {
    const tabs = [defaultTab];
    expect(withOpenTerminals(tabs, [{ targetId: 'ws', termId: 'default' }], targets)).toBe(tabs);
    expect(withOpenTerminals(tabs, [{ targetId: 'gone', termId: 'x' }], targets)).toBe(tabs);
  });
});
