import { describe, expect, it } from 'vitest';
import { keyOfScenario, keyOfSession, scenarioKey } from './scenarioKey';

describe('scenario keys', () => {
  it('keeps the pack and the scenario apart', () => {
    expect(keyOfScenario({ id: 'intro', packId: 'ops' })).toBe('ops/intro');
    expect(keyOfScenario({ id: 'intro', packId: 'tofu' })).not.toBe(keyOfScenario({ id: 'intro', packId: 'ops' }));
  });

  it('gives a scenario that is its own pack the pack ID', () => {
    expect(keyOfScenario({ id: 'solo' })).toBe('solo/solo');
    expect(scenarioKey('solo')).toBe('solo/solo');
  });

  it('matches a session to its scenario, old sessions included', () => {
    expect(keyOfSession({ packId: 'ops', scenarioId: 'intro' })).toBe(keyOfScenario({ id: 'intro', packId: 'ops' }));
    expect(keyOfSession({ packId: 'solo' })).toBe(keyOfScenario({ id: 'solo', packId: 'solo' }));
  });
});
