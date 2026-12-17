import { forwardRef, type ButtonHTMLAttributes } from 'react';

export type ButtonVariant =
  | 'primary'
  | 'hero-invert'
  | 'hero-outline'
  | 'secondary'
  | 'ghost'
  | 'danger';

export type ButtonSize = 'sm' | 'md' | 'lg';

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
}

const VARIANT_CLASSES: Record<ButtonVariant, string> = {
  primary:
    'bg-[var(--fill)] text-[var(--onfill)] hover:bg-[var(--fill2)] border border-transparent shadow-xs',
  'hero-invert':
    'bg-on-hero text-[var(--hero)] hover:bg-[var(--heroink)] border border-transparent font-semibold shadow-xs',
  'hero-outline':
    'bg-transparent text-on-hero border border-on-hero/35 hover:bg-on-hero/10',
  secondary:
    'bg-[var(--surface)] text-[var(--ink)] border border-[var(--line)] hover:border-[var(--line2)] hover:bg-[var(--well)]',
  ghost:
    'bg-transparent text-[var(--ink2)] border border-transparent hover:bg-[var(--well)] hover:text-[var(--ink)]',
  danger:
    'bg-[var(--fail)] text-[var(--surface)] hover:opacity-90 border border-transparent',
};

const SIZE_CLASSES: Record<ButtonSize, string> = {
  sm: 'h-7 px-2.5 text-xs rounded-md gap-1.5',
  md: 'h-9 px-3.5 text-sm rounded-md gap-2',
  lg: 'h-10 px-4 text-sm rounded-md gap-2',
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = 'secondary', size = 'md', className = '', type = 'button', ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type={type}
      className={`inline-flex items-center justify-center font-medium transition-colors cursor-pointer disabled:opacity-45 disabled:pointer-events-none select-none ${VARIANT_CLASSES[variant]} ${SIZE_CLASSES[size]} ${className}`}
      {...rest}
    />
  );
});
