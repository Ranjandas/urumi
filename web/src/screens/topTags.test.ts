import { describe, expect, it } from 'vitest';
import { topTags } from './ExamLibrary';

describe('topTags', () => {
  it('starts with All and lists the most used tags first, then by name', () => {
    expect(
      topTags([
        { tags: ['linux', 'git'] },
        { tags: ['linux', 'mock-exam'] },
        { tags: ['kubernetes', 'mock-exam', 'linux'] },
        {},
      ]),
    ).toEqual(['All', 'linux', 'mock-exam', 'git', 'kubernetes']);
  });

  it('counts a tag once per scenario', () => {
    expect(topTags([{ tags: ['a', 'a', 'a'] }, { tags: ['b'] }, { tags: ['b'] }])).toEqual(['All', 'b', 'a']);
  });

  it('keeps the row short', () => {
    const many = Array.from({ length: 20 }, (_, i) => ({ tags: [`t${String(i).padStart(2, '0')}`] }));
    expect(topTags(many)).toHaveLength(9);
  });

  it('shows only All when nothing has tags', () => {
    expect(topTags([{}, { tags: [] }])).toEqual(['All']);
  });
});
