import { createContext, useContext, useState, type ReactNode } from 'react';
import { palettes, type Palette } from '@urumi/tokens';

export type Theme = 'light' | 'dark';
export type PaletteId = Palette['id'];

interface Look {
  theme: Theme;
  palette: PaletteId;
}

interface ThemeContextValue extends Look {
  setTheme: (theme: Theme) => void;
  setPalette: (palette: PaletteId) => void;
}

const COOKIE = 'urumi-theme';

const ThemeContext = createContext<ThemeContextValue | null>(null);

function readLook(): Look {
  const saved = document.cookie.match(new RegExp(`(?:^|; )${COOKIE}=([a-z]+)\\.([a-z]+)`));
  const prefersDark = window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false;
  return {
    palette: palettes.find((p) => p.id === saved?.[1])?.id ?? palettes[0].id,
    theme:
      saved?.[2] === 'light' || saved?.[2] === 'dark' ? saved[2] : prefersDark ? 'dark' : 'light',
  };
}

// Set on the page before React renders, so anything that reads the CSS variables sees the new colours.
function showLook(look: Look): Look {
  document.documentElement.dataset.theme = look.theme;
  document.documentElement.dataset.palette = look.palette;
  return look;
}

// A cookie, because the app uses a different port on each start and localStorage is separate for each port.
function saveLook(look: Look) {
  document.cookie = `${COOKIE}=${look.palette}.${look.theme}; path=/; max-age=31536000; samesite=strict`;
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [look, setLook] = useState<Look>(() => showLook(readLook()));

  const change = (part: Partial<Look>) => {
    const next = showLook({ ...look, ...part });
    saveLook(next);
    setLook(next);
  };

  return (
    <ThemeContext.Provider
      value={{
        ...look,
        setTheme: (theme) => change({ theme }),
        setPalette: (palette) => change({ palette }),
      }}
    >
      {children}
    </ThemeContext.Provider>
  );
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) {
    throw new Error('useTheme must be used within a ThemeProvider');
  }
  return ctx;
}
