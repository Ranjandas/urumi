import type { SVGProps } from 'react';

/**
 * A person seated cross-legged in Padmasana, hands resting on the knees, drawn
 * like the lucide icons around it (24 grid, 2px round stroke). It marks Zen
 * Mode, so that it never reads as the full screen corners.
 */
export function ZenIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...props}
    >
      <circle cx="12" cy="4" r="2" />
      <path d="M3 16.8c1.7-.8 2.6-1.8 2.9-2.9l.8-3C7.3 9.8 8.9 9.3 12 9.3s4.7.5 5.3 1.6l.8 3c.3 1.1 1.2 2.1 2.9 2.9" />
      <path d="M9.7 13c-.2 1.6-.4 2.9-.9 4.2" />
      <path d="M14.3 13c.2 1.6.4 2.9.9 4.2" />
      <path d="M12 19.9c-2-1.5-4-2.3-5.6-2.3-1.5 0-2.4.8-2.4 1.95S5 21.5 6.4 21.5c1.9 0 3.7-.6 5.6-1.6 1.9 1 3.7 1.6 5.6 1.6 1.4 0 2.4-.8 2.4-1.95s-.9-1.95-2.4-1.95c-1.6 0-3.6.8-5.6 2.3z" />
    </svg>
  );
}
