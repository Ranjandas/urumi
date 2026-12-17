import { afterEach, expect, it } from 'vitest';
import { themeColour } from './themeColour';

afterEach(() => document.documentElement.removeAttribute('style'));

it('writes shortened colours out in full', () => {
  document.documentElement.style.setProperty('--surface', '#fFa');
  document.documentElement.style.setProperty('--ink', '#161b29');
  expect(themeColour('surface')).toBe('#ffFFaa');
  expect(themeColour('ink')).toBe('#161b29');
});
