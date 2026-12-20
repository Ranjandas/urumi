import type { SVGProps } from 'react';

/**
 * A line lotus on a 24 grid: a centre petal, two side petals and the water
 * line, drawn with the same 2px round stroke as the Lucide icons beside it.
 * It marks Zen Mode, so that it never reads as the full screen corners. Three
 * open shapes stay clear at 16px, where a filled lotus turns into a blob.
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
      <path d="M12 4c2.2 2.6 3 5 3 7.5S13.6 16 12 16s-3-2-3-4.5S9.8 6.6 12 4Z" />
      <path d="M9.2 9.3C7 8.4 5 8.2 3 8.6c.3 4.6 3.6 7.4 9 7.4" />
      <path d="M14.8 9.3C17 8.4 19 8.2 21 8.6c-.3 4.6-3.6 7.4-9 7.4" />
      <path d="M8 20h8" />
    </svg>
  );
}
