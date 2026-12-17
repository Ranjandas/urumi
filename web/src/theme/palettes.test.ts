import { describe, expect, it } from 'vitest';
import { palettes } from '@urumi/tokens';
import css from '@urumi/tokens/tokens.css?raw';

function valuesOf(block: string): Record<string, string> {
  return Object.fromEntries(
    [...block.matchAll(/--([a-z0-9]+): (#[0-9A-F]{6});/gi)].map((m) => [m[1], m[2]]),
  );
}

function rule(selector: string): Record<string, string> {
  const start = css.indexOf(`${selector} {`);
  if (start < 0) throw new Error(`no rule for ${selector}`);
  return valuesOf(css.slice(start, css.indexOf('}', start)));
}

function colours(palette: string, theme: string): Record<string, string> {
  return {
    ...rule(':root'),
    ...rule(`[data-theme="${theme}"]`),
    ...(palette === palettes[0].id
      ? {}
      : rule(`[data-theme="${theme}"][data-palette="${palette}"]`)),
  };
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5]
    .map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (high + 0.05) / (low + 0.05);
}

const TEXT_ON: Record<string, string[]> = {
  ink: ['ground', 'surface', 'well'],
  ink2: ['ground', 'surface', 'well'],
  ink3: ['ground', 'surface', 'well'],
  accent: ['ground', 'surface', 'tint'],
  pass: ['surface', 'passt'],
  fail: ['surface', 'failt'],
  flag: ['surface', 'flagt'],
  onhero: ['hero'],
  heroink: ['hero'],
  hero: ['onhero'],
  heropass: ['hero', 'heropasst'],
  herofail: ['hero', 'herofailt'],
  herofail2: ['hero', 'herofailt'],
  heroflag: ['heroflagt'],
  herowarn: ['hero', 'heroflagt'],
  sk: ['surface'],
  ss: ['surface'],
  sn: ['surface'],
  sc: ['surface'],
  sp: ['surface'],
  st: ['surface'],
  onfill: ['fill', 'fill2'],
  tink: ['term', 'tbar', 'tsel'],
  tdim: ['term', 'tbar'],
  tmark: ['term', 'tbar'],
  tpass: ['term', 'tbar'],
  tfail: ['term', 'tbar'],
};

const combinations = palettes.flatMap((p) => ['light', 'dark'].map((theme) => [p.id, theme]));

describe.each(combinations)('%s %s', (palette, theme) => {
  const c = colours(palette, theme);

  it('has readable text', () => {
    const weak = Object.entries(TEXT_ON).flatMap(([text, backgrounds]) =>
      backgrounds
        .filter((bg) => contrast(c[text], c[bg]) < 4.5)
        .map((bg) => `${text} on ${bg}: ${contrast(c[text], c[bg]).toFixed(1)}`),
    );
    expect(weak).toEqual([]);
  });

  it('has topic colours that stand out on the brand panel', () => {
    const weak = [1, 2, 3, 4, 5, 6].filter((n) => contrast(c[`topic${n}`], c.hero) < 3);
    expect(weak).toEqual([]);
  });
});
