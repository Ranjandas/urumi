import { Tabs as BaseTabs } from '@base-ui/react/tabs';
import type { ReactNode } from 'react';

export const TabsRoot = BaseTabs.Root;

export function TabsList({
  children,
  className = '',
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <BaseTabs.List
      className={`relative flex items-center gap-1 border-b border-[var(--line)] bg-[var(--surface)] px-2 ${className}`}
    >
      {children}
      <BaseTabs.Indicator className="absolute bottom-0 h-0.5 bg-[var(--fill)] transition-all duration-200" />
    </BaseTabs.List>
  );
}

export function TabTrigger({
  value,
  children,
  className = '',
}: {
  value: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <BaseTabs.Tab
      value={value}
      className={`px-3 py-2 text-xs font-medium text-[var(--ink2)] hover:text-[var(--ink)] data-[selected]:text-[var(--ink)] cursor-pointer select-none transition-colors ${className}`}
    >
      {children}
    </BaseTabs.Tab>
  );
}

export function TabsPanel({
  value,
  children,
  className = '',
}: {
  value: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <BaseTabs.Panel value={value} className={className}>
      {children}
    </BaseTabs.Panel>
  );
}
