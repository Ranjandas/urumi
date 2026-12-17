import { Menu } from '@base-ui/react/menu';
import { Check, Moon, Palette, Sun } from 'lucide-react';
import { palettes } from '@urumi/tokens';
import { Button, type ButtonVariant } from '../components/ui/Button';
import { useTheme, type PaletteId, type Theme } from './ThemeProvider';

const ITEM_CLASS =
  'flex items-center gap-3 rounded-md px-2.5 py-2 cursor-pointer border border-transparent outline-none data-[highlighted]:border-[var(--line2)]';

const MODES = [
  { id: 'light', label: 'Light', Icon: Sun },
  { id: 'dark', label: 'Dark', Icon: Moon },
] as const;

export function ThemeMenu({ variant = 'ghost' }: { variant?: ButtonVariant }) {
  const { theme, palette, setTheme, setPalette } = useTheme();

  return (
    <Menu.Root modal={false}>
      <Menu.Trigger
        render={
          <Button variant={variant} size="sm" aria-label="Change theme" title="Change theme" />
        }
      >
        <Palette className="w-4 h-4" />
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner sideOffset={6} align="end" className="z-50">
          <Menu.Popup className="w-80 rounded-lg border border-[var(--line)] bg-[var(--surface)] p-1.5 text-sm text-[var(--ink)] shadow-xl focus:outline-none">
            <Menu.RadioGroup
              aria-label="Theme"
              value={palette}
              onValueChange={(next: PaletteId) => setPalette(next)}
            >
              {palettes.map((p) => (
                <Menu.RadioItem key={p.id} value={p.id} className={ITEM_CLASS}>
                  {/* These attributes give the sample the colours of its own theme. */}
                  <span
                    data-theme={theme}
                    data-palette={p.id}
                    aria-hidden="true"
                    className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border border-[var(--line2)] bg-[var(--hero)]"
                  >
                    <span className="h-4 w-4 rounded-full border-[3px] border-[var(--herobrass)]" />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="font-medium">{p.name}</span>{' '}
                    <span lang="ml" className="text-xs text-[var(--ink3)]">
                      {p.nativeName}
                    </span>
                    <span className="block text-xs text-[var(--ink2)]">{p.description}</span>
                  </span>
                  <Menu.RadioItemIndicator>
                    <Check className="w-4 h-4 text-[var(--accent)]" />
                  </Menu.RadioItemIndicator>
                </Menu.RadioItem>
              ))}
            </Menu.RadioGroup>
            <Menu.Separator className="my-1.5 h-px bg-[var(--line)]" />
            <Menu.RadioGroup
              aria-label="Light or dark"
              value={theme}
              onValueChange={(next: Theme) => setTheme(next)}
              className="grid grid-cols-2 gap-1"
            >
              {MODES.map(({ id, label, Icon }) => (
                <Menu.RadioItem
                  key={id}
                  value={id}
                  className={`${ITEM_CLASS} justify-center data-[checked]:bg-[var(--fill)] data-[checked]:text-[var(--onfill)]`}
                >
                  <Icon className="w-4 h-4" />
                  {label}
                </Menu.RadioItem>
              ))}
            </Menu.RadioGroup>
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}
