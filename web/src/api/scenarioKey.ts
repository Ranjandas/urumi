// A scenario is identified by its pack and its own ID together: two packs may each have a scenario called "intro".
// A scenario that is its own pack has the pack's ID.

export function scenarioKey(packId: string, scenarioId?: string): string {
  return `${packId}/${scenarioId || packId}`;
}

/** The key of a scenario in the Library. */
export function keyOfScenario(s: { id: string; packId?: string }): string {
  return scenarioKey(s.packId || s.id, s.id);
}

/** The key of the scenario a session or report runs. Older ones have only the pack's ID. */
export function keyOfSession(s: { packId: string; scenarioId?: string }): string {
  return scenarioKey(s.packId, s.scenarioId);
}
