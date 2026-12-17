import { Hilt } from './Hilt';

export interface BladeLayer {
  id: string;
  label: string;
  value: number;
  color: string;
}

export interface BladeGaugeProps {
  /** Points or scores, shown as bands along the blade from the hilt to the tip. */
  layers?: BladeLayer[];
  /** The value at the tip of the blade. */
  maxTotal?: number;
  /** A single band, as a percentage, used when there are no layers. */
  fillPercent?: number;
  fillColor?: string;
  /** The pass mark, on the same scale as maxTotal. */
  passLine?: number;
  passLabel?: string;
  className?: string;
}

const CENTER = 160;
const OUTER_RADIUS = 130;
const INNER_RADIUS = 54;
const TURNS = 1.9;
const BLADE_WIDTH = 25;
const STEPS = 240;

interface Point {
  x: number;
  y: number;
  /** Distance from the hilt as a share of the blade's length. */
  at: number;
}

/** The centre line of the blade: a spiral from the hilt at the bottom, inwards to the tip. */
const SPINE: Point[] = (() => {
  const points = Array.from({ length: STEPS + 1 }, (_, i) => {
    const t = i / STEPS;
    const angle = Math.PI / 2 - t * TURNS * 2 * Math.PI;
    const radius = OUTER_RADIUS - t * (OUTER_RADIUS - INNER_RADIUS);
    return { x: CENTER + radius * Math.cos(angle), y: CENTER + radius * Math.sin(angle), at: 0 };
  });
  let length = 0;
  points.forEach((p, i) => {
    const prev = points[i - 1];
    if (prev) length += Math.hypot(p.x - prev.x, p.y - prev.y);
    p.at = length;
  });
  return points.map((p) => ({ ...p, at: p.at / length }));
})();

const BLADE_PATH = SPINE.map(
  (p, i) => `${i === 0 ? 'M' : 'L'}${p.x.toFixed(1)} ${p.y.toFixed(1)}`,
).join(' ');

/** A short line across the blade at a share of its length. */
function crossLine(share: number) {
  const i = Math.min(
    Math.max(
      SPINE.findIndex((p) => p.at >= share),
      1,
    ),
    STEPS - 1,
  );
  const [a, p, b] = [SPINE[i - 1], SPINE[i], SPINE[i + 1]];
  const length = Math.hypot(b.x - a.x, b.y - a.y);
  const half = BLADE_WIDTH / 2 + 5;
  const nx = (-(b.y - a.y) / length) * half;
  const ny = ((b.x - a.x) / length) * half;
  return { x1: p.x - nx, y1: p.y - ny, x2: p.x + nx, y2: p.y + ny };
}

const share = (value: number, total: number) => Math.max(0, Math.min(1, value / total));

/** A coiled urumi that fills from the hilt to the tip. Made for the dark teal panels. */
export function BladeGauge({
  layers,
  maxTotal = 100,
  fillPercent,
  fillColor = 'var(--topic1)',
  passLine,
  passLabel,
  className = '',
}: BladeGaugeProps) {
  const total = maxTotal > 0 ? maxTotal : 100;
  const source =
    layers && layers.length > 0
      ? layers
      : [{ id: 'fill', label: '', value: ((fillPercent ?? 0) / 100) * total, color: fillColor }];

  let used = 0;
  const bands = source.map((layer) => {
    const start = used;
    used = Math.min(1, used + share(layer.value, total));
    return { ...layer, start, length: used - start };
  });
  const tick = passLine !== undefined ? crossLine(share(passLine, total)) : undefined;

  return (
    <svg
      viewBox="0 12 320 322"
      fill="none"
      role="img"
      aria-label={
        layers ? 'Points by topic' : `${Math.round(share(fillPercent ?? 0, 100) * 100)}% done`
      }
      className={className}
    >
      <path d={BLADE_PATH} stroke="color-mix(in srgb, var(--onhero) 16%, transparent)" strokeWidth={BLADE_WIDTH} />
      {bands.map(
        (band) =>
          band.length > 0 && (
            <path
              key={band.id}
              d={BLADE_PATH}
              pathLength={100}
              stroke={band.color}
              strokeWidth={BLADE_WIDTH}
              strokeDasharray={`${Math.max(0.2, band.length * 100 - 0.4)} 200`}
              strokeDashoffset={-band.start * 100}
              className="transition-all duration-500 ease-out motion-reduce:transition-none"
            />
          ),
      )}

      {/* The hilt is drawn with the blade on its left, so it is mirrored to meet the blade. */}
      <g transform={`translate(${CENTER + 121} ${CENTER + OUTER_RADIUS - 198}) scale(-2.2 2.2)`}>
        <Hilt corded />
      </g>

      {tick && <line {...tick} stroke="var(--shade)" strokeWidth="9" strokeLinecap="round" />}
      {tick && <line {...tick} stroke="#FFFFFF" strokeWidth="4" strokeLinecap="round" />}
      {tick && passLabel && (
        <text
          x={CENTER}
          y={CENTER + 5}
          textAnchor="middle"
          fill="var(--onhero)"
          fontSize="15"
          fontWeight="600"
          fontFamily="JetBrains Mono, monospace"
        >
          {passLabel}
        </text>
      )}
    </svg>
  );
}
