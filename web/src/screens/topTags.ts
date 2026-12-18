const MAX_TAG_FILTERS = 8;

/** topTags returns All and the most used tags, most used first, then by name. */
export function topTags(items: { tags?: string[] }[]): string[] {
  const counts = new Map<string, number>();
  for (const p of items) {
    for (const tag of new Set(p.tags ?? [])) counts.set(tag, (counts.get(tag) ?? 0) + 1);
  }
  const ranked = [...counts.entries()]
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .slice(0, MAX_TAG_FILTERS)
    .map(([tag]) => tag);
  return ['All', ...ranked];
}
