/**
 * The value a colour token has on the page now, as #rrggbb. The build shortens colours such as #ffffff to #fff, which
 * the editor and the terminal can't read.
 */
export function themeColour(token: string): string {
  const value = getComputedStyle(document.documentElement).getPropertyValue(`--${token}`).trim();
  return value.replace(/^#([0-9a-f])([0-9a-f])([0-9a-f])$/i, '#$1$1$2$2$3$3');
}
