export type QuestionShieldState = 'unanswered' | 'answered' | 'active' | 'passed' | 'failed' | 'error';

export interface QuestionShieldProps {
  index: number;
  state?: QuestionShieldState;
  flagged?: boolean;
  points?: number;
  className?: string;
}

const STATE_STYLES: Record<
  QuestionShieldState,
  { fill: string; ring: string; stroke: string; text: string }
> = {
  unanswered: {
    fill: 'transparent',
    ring: 'transparent',
    stroke: 'var(--line2)',
    text: 'var(--ink2)',
  },
  answered: {
    fill: 'var(--tint)',
    ring: 'var(--accent)',
    stroke: 'var(--accent)',
    text: 'var(--accent)',
  },
  active: {
    fill: 'var(--fill)',
    ring: 'var(--onfill)',
    stroke: 'var(--fill)',
    text: 'var(--onfill)',
  },
  passed: {
    fill: 'var(--passt)',
    ring: 'var(--pass)',
    stroke: 'var(--pass)',
    text: 'var(--pass)',
  },
  failed: {
    fill: 'var(--failt)',
    ring: 'var(--fail)',
    stroke: 'var(--fail)',
    text: 'var(--fail)',
  },
  error: {
    fill: 'var(--flagt)',
    ring: 'var(--flag)',
    stroke: 'var(--flag)',
    text: 'var(--flag)',
  },
};

/**
 * A round kalari shield with the question number, and a pennant if the question is flagged.
 */
export function QuestionShield({
  index,
  state = 'unanswered',
  flagged = false,
  className = '',
}: QuestionShieldProps) {
  const palette = STATE_STYLES[state];

  return (
    <svg
      width="40"
      height="38"
      viewBox="0 0 40 38"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <circle cx="20" cy="20" r="16" fill={palette.fill} stroke={palette.stroke} strokeWidth="1.8" />
      <circle cx="20" cy="20" r="12" stroke={palette.ring} strokeWidth="1.2" />
      <text
        x="20"
        y="24"
        textAnchor="middle"
        fill={palette.text}
        fontSize="11"
        fontWeight="600"
        fontFamily="JetBrains Mono, monospace"
      >
        {index}
      </text>

      {flagged && (
        <path
          d="M 32 2 L 39 5.5 L 32 9 Z"
          fill="var(--flagf)"
          stroke="var(--flagline)"
          strokeWidth="0.8"
        />
      )}
    </svg>
  );
}
