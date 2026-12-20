import type { SVGProps } from 'react';

const SIDE_PETALS = (
  <>
    <path d="M14.9 6.5C15.7 5.6 16.8 4.9 18 4.6C18.5 7.3 18.6 10.2 18 12.2C17.6 13.5 16.8 14.4 15.4 15C15.9 14 15.9 12.4 15.9 11C15.9 9.4 15.6 7.8 14.9 6.5Z" />
    <path d="M18.9 8.1C20 7.7 21.2 7.5 22.3 7.5C21.9 10.3 20.8 12.8 19.2 14.3C18.4 15 17.5 15.4 16.6 15.5C17.8 14.6 18.6 13.6 18.9 12.4Z" />
    <path d="M14.9 16.4C17 16.1 19.6 15.8 22.2 15.8C21.4 17.6 19.6 19 17.6 19.4C16.1 19.7 15.3 18.8 14.9 16.4Z" />
  </>
);

/**
 * A filled lotus on a 24 grid: a centre petal, two pairs of side petals, and
 * low leaves with a drop beneath. It marks Zen Mode, so that it never reads as
 * the full screen corners. The gaps between petals are wide enough to stay
 * open at 16px.
 */
export function ZenIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
      {...props}
    >
      <path d="M12 3.4C13.8 5.8 15 8.4 15 11C15 13.1 13.7 14.6 12 14.6C10.3 14.6 9 13.1 9 11C9 8.4 10.2 5.8 12 3.4Z" />
      <path d="M12 15.7C13.5 15.7 14.1 16.8 13.8 17.8C13.4 18.9 12.7 19.7 12 20.6C11.3 19.7 10.6 18.9 10.2 17.8C9.9 16.8 10.5 15.7 12 15.7Z" />
      {SIDE_PETALS}
      <g transform="matrix(-1 0 0 1 24 0)">{SIDE_PETALS}</g>
    </svg>
  );
}
