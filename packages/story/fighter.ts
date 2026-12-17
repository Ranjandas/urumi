/*
 * The man with the urumi: a shadow against the light of the lamps, in a low lunge to the right.
 *
 * He is 8 heads tall, and a head is 30 units. The bones have the usual share of that height: 41 for the upper arm, 39
 * from the elbow to the palm, 53 for the thigh and 52 for the shin. The point between his hips is (0, 0), and the ground
 * is at FLOOR. Each limb is an outline around a bone: how far the flesh reaches on each side, from one joint to the next.
 */
export type Point = [number, number];

export const FLOOR = 88;
export const FOREARM = 39;
export const UPPER_ARM = 41;

/** The joints of his sword arm, as we see them. */
export type Arm = { shoulder: Point; elbow: Point; hand: Point };

const body = '#120A0C';
const lamplight = '#E08A4A';
const cloth = { light: '#FFFBF2', base: '#EBE2D2', dark: '#A99A88', line: '#9A8B79' };
const red = { light: '#EE5A41', base: '#CF3623', dark: '#7F1A10', line: '#6B140C' };

/** [place along the bone from 0 to 1, flesh on the back of the limb, flesh on the front] */
type Flesh = Array<[number, number, number]>;

const upperArm: Flesh = [[-0.24, 4, 4], [-0.12, 8.6, 8.6], [0.08, 10.8, 10.2], [0.26, 9.8, 9], [0.45, 9.2, 8.6], [0.6, 8.6, 9.2], [0.78, 7, 8.2], [0.92, 6.3, 6.4], [1.06, 5.6, 5.4], [1.14, 2.4, 2.4]];
const forearm: Flesh = [[-0.15, 2.6, 2.4], [-0.07, 5.4, 5], [0.1, 7.2, 6.8], [0.28, 7.9, 7.4], [0.5, 6.6, 6], [0.75, 4.6, 4.5], [1, 3.9, 3.9]];
const thigh: Flesh = [[0, 13, 13], [0.3, 13.5, 14], [0.6, 11, 12.5], [0.82, 8.8, 9.8], [0.96, 7.8, 8.2], [1.08, 6.6, 6.6], [1.14, 3, 3]];
const shin: Flesh = [[-0.13, 3.2, 3.6], [-0.06, 6.4, 7], [0.06, 7.6, 7.4], [0.24, 10.4, 6.4], [0.4, 10, 5.8], [0.6, 6.4, 4.9], [0.82, 4, 4], [0.98, 4.3, 4.2], [1.05, 4, 4.2]];
/** The wrap is loose at the hip and tight above the knee. */
const wrap: Flesh = [[-0.06, 14, 15], [0.2, 16.5, 16], [0.45, 14.5, 15], [0.66, 11, 12.4], [0.78, 9.7, 10.8], [0.83, 9.2, 10.3], [0.85, 7.6, 8.6], [0.858, 3, 4]];

const foot: Point[] = [[-4.4, -5], [-5.6, 2], [-7, 7], [-5, 10], [6, 9.6], [14, 10], [24, 10], [27.5, 8.2], [25, 5.6], [17, 3.4], [9, 0], [4.4, -5]];
const neck: Point[] = [[-5, -90], [-6, -80], [-13, -71], [2, -66], [15, -70], [10, -78], [11, -86]];
/** The first points go from the neck over the shoulder of his sword arm to the ribs. They move with that shoulder. */
const trunk: Point[] = [
  [-7, -77], [-15, -74], [-26, -70], [-31, -60], [-30, -48], [-27, -38], [-21.5, -25], [-18, -14], [-19, -4], [0, -1],
  [17, -4], [16, -14], [18.5, -26], [23, -40], [27, -50], [28, -62], [23, -69], [14, -73], [9, -77], [1, -73],
];
const follow = [0, 0.5, 1, 1, 0.45, 0.1];
const REST: Point = [-23, -65];
const head: Point[] = [
  [-2.5, -85], [-6, -92], [-6.9, -101], [-1.5, -109], [7.5, -111.4], [14.5, -109], [17.5, -104.4], [17.1, -97.2], [16.7, -95.2],
  [18.5, -92.4], [20.1, -89.8], [18.1, -88.4], [18.1, -87], [18.9, -85.8], [17.9, -84.6], [18.5, -83.4], [17.3, -82], [17.5, -80],
  [14.9, -78], [10.1, -79], [4.9, -82],
];

/**
 * Draws him. `shift` moves his hips over his feet, and `lean` turns his upper body at the waist, in radians.
 * `sword` draws the sword and the fist around it.
 */
export function drawFighter(ctx: CanvasRenderingContext2D, arm: Arm, shift: Point, lean: number, sway: number, sword: () => void) {
  const trace = (points: Point[], closed = true) => {
    const n = points.length;
    const at = (i: number) => points[closed ? (i + n) % n : Math.max(0, Math.min(n - 1, i))];
    ctx.beginPath();
    ctx.moveTo(...points[0]);
    for (let i = 0; i < (closed ? n : n - 1); i++) {
      const [a, b, c, d] = [at(i - 1), at(i), at(i + 1), at(i + 2)];
      ctx.bezierCurveTo(
        b[0] + (c[0] - a[0]) / 6, b[1] + (c[1] - a[1]) / 6,
        c[0] - (d[0] - b[0]) / 6, c[1] - (d[1] - b[1]) / 6,
        c[0], c[1],
      );
    }
    if (closed) ctx.closePath();
  };
  const fill = (points: Point[], colour: string | CanvasGradient) => {
    trace(points);
    ctx.fillStyle = colour;
    ctx.fill();
  };
  const line = (points: Point[], colour: string, thick: number, alpha = 1) => {
    ctx.globalAlpha = alpha;
    trace(points, false);
    ctx.strokeStyle = colour;
    ctx.lineWidth = thick;
    ctx.stroke();
    ctx.globalAlpha = 1;
  };
  const inside = (points: Point[], draw: () => void) => {
    ctx.save();
    trace(points);
    ctx.clip();
    draw();
    ctx.restore();
  };
  const blend = (from: Point, to: Point, ...colours: string[]) => {
    const g = ctx.createLinearGradient(...from, ...to);
    colours.forEach((c, i) => g.addColorStop(i / (colours.length - 1), c));
    return g;
  };
  /** Skin is the colour of shadow. A copy moved towards the lamps leaves a thin bright edge. */
  const skin = (...shapes: Point[][]) => lit(lamplight, ...shapes);
  const lit = (edge: string | CanvasGradient, ...shapes: Point[][]) => {
    ctx.save();
    ctx.translate(0.9, -0.9);
    for (const s of shapes) fill(s, edge);
    ctx.restore();
    for (const s of shapes) fill(s, body);
  };

  /** The outline of a limb, and a way to find a point on it: along the bone, then towards its back. */
  const limb = (from: Point, to: Point, flesh: Flesh, side: 1 | -1 = 1) => {
    const dx = to[0] - from[0];
    const dy = to[1] - from[1];
    const long = Math.hypot(dx, dy) || 1;
    const back: Point = [(-dy / long) * side, (dx / long) * side];
    const on = (t: number, out: number): Point => [from[0] + dx * t + back[0] * out, from[1] + dy * t + back[1] * out];
    const outline = [...flesh.map(([t, b]) => on(t, b)), ...flesh.map(([t, , f]) => on(t, -f)).reverse()];
    return { on, outline };
  };

  const leg = (hip: Point, knee: Point, ankle: Point) => {
    skin(foot.map(([x, y]): Point => [ankle[0] + x, ankle[1] + y]), limb(hip, knee, thigh).outline, limb(knee, ankle, shin).outline);
    const { on, outline } = limb(hip, knee, wrap);
    fill(outline, blend(on(0.5, -16), on(0.5, 16), cloth.light, cloth.base, cloth.dark));
    inside(outline, () => {
      for (const [a, b, c] of [[-10, -9, -7], [-5, -3, -3.4], [1, 2.4, 1], [7, 7.6, 5]]) {
        line([on(0.02, a * 0.5), on(0.4, b), on(0.8, c)], cloth.line, 1.1, 0.4);
      }
      const hem = (t: number, colour: string, thick: number) =>
        line([on(t - 0.025, 13), on(t + 0.02, 4), on(t + 0.02, -4), on(t - 0.025, -14)], colour, thick);
      hem(0.812, red.base, 5);
      hem(0.73, body, 2.4);
    });
  };

  ctx.lineCap = 'round';
  ctx.lineJoin = 'round';

  const leaning = (draw: () => void) => {
    ctx.save();
    ctx.translate(...shift);
    ctx.rotate(lean);
    draw();
    ctx.restore();
  };

  // --- The far arm, with the shield held out in front ---
  ctx.save();
  ctx.translate(...shift);
  ctx.rotate(lean);
  skin(limb([22, -62], [45, -38], upperArm).outline, limb([45, -38], [74, -58], forearm).outline);
  const oval = (x: number, y: number, rx: number, ry: number) => {
    ctx.beginPath();
    ctx.ellipse(x, y, rx, ry, 0.1, 0, Math.PI * 2);
  };
  oval(79, -58, 8.5, 29);
  ctx.fillStyle = '#5A340C';
  ctx.fill();
  oval(82, -58, 8.5, 28.5);
  ctx.fillStyle = blend([74, -86], [90, -30], '#FBD67C', '#D9962A', '#6E420E');
  ctx.fill();
  ctx.strokeStyle = '#7A4A10';
  ctx.lineWidth = 1.2;
  for (const k of [0.8, 0.5]) {
    oval(82.6, -58, 8.5 * k, 28.5 * k);
    ctx.stroke();
  }
  oval(85, -58, 4, 6);
  ctx.fillStyle = red.base;
  ctx.fill();
  ctx.restore();

  // --- Legs: the far one in front, the near one stretched back ---
  const [x, y] = shift;
  leg([9 + x, 4 + y], [57 + x * 0.6, 27 + y * 0.4], [59, 78]);
  leg([-9 + x, 5 + y], [-45 + x * 0.5, 41 + y * 0.7], [-85, 77]);

  ctx.save();
  ctx.translate(...shift);
  // --- The cloth over the hips, with its loose end folded over at the front ---
  fill([[-19, -7], [0, -9], [18, -7], [21, 5], [15, 16], [4, 15], [-8, 19], [-21, 12]], blend([-20, 18], [18, -8], cloth.dark, cloth.base, cloth.light));
  const flap: Point[] = [[-3, -4], [8, -6], [18, -4], [23, 6], [22, 18], [17, 29], [9, 24], [2, 14]];
  fill(flap, blend([0, 12], [22, 2], cloth.light, cloth.base, cloth.dark));
  inside(flap, () => {
    line([[4, -4], [10, 10], [17, 29]], cloth.line, 1.1, 0.45);
    line([[-4, -6], [1.4, 13], [9, 24.6], [18, 31]], red.base, 4.4);
    line([[0, -6], [5, 11.6], [12, 21.6], [20, 27]], body, 1.6);
  });

  ctx.restore();

  // The shoulder is one shape with the body: the round muscle over the joint, and the folds above and below the arm.
  const { shoulder, elbow, hand } = arm;
  const ball = ([x, y]: Point, r: number) =>
    Array.from({ length: 8 }, (_, i): Point => [x + r * Math.cos((i * Math.PI) / 4), y + r * Math.sin((i * Math.PI) / 4)]);
  const turned = ([x, y]: Point): Point => [
    shift[0] + x * Math.cos(lean) - y * Math.sin(lean),
    shift[1] + x * Math.sin(lean) + y * Math.cos(lean),
  ];
  const rest = turned(REST);
  const moved: Point = [shoulder[0] - rest[0], shoulder[1] - rest[1]];
  const chest = trunk.map((p, i): Point => {
    const [x, y] = turned(p);
    return [x + moved[0] * (follow[i] ?? 0), y + moved[1] * (follow[i] ?? 0)];
  });
  const upper = limb(shoulder, elbow, upperArm);
  const between = (a: Point, b: Point, t: number): Point => [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t];
  const fold = (body: Point): Point[] => {
    const out = upper.on(0.55, 0);
    return [shoulder, out, between(between(out, body, 0.5), shoulder, 0.42), body];
  };
  const joint = [upper.outline, ball(shoulder, 10.6), fold(chest[5]), fold(chest[1])];
  leaning(() => skin(neck, head));
  skin(chest, ...joint);

  ctx.save();
  ctx.translate(...shift);
  // --- The red cloth, wound round the waist ---
  const tail = (x: number, long: number, swing: number, tone: string) => {
    const at = (t: number, side: number): Point => [x + swing * t * t + side * (1 + t * 0.35), -2 + long * t];
    fill([at(0, -3), at(0.35, -3.6), at(0.7, -4), at(1, -4.4), at(1.03, 0), at(0.98, 4.4), at(0.7, 4), at(0.35, 3.4), at(0, 3)], tone);
    line([at(0.1, 0), at(0.5, -0.6), at(0.95, 0.6)], red.line, 0.9, 0.6);
  };
  tail(14, 46, sway + 3, red.dark);
  tail(10, 36, sway * 0.7 - 1, red.base);
  const belt: Point[] = [[-19.6, -14], [-8, -11.4], [4, -10.8], [17.4, -13.6], [18.6, -8], [18.2, -2.4], [5, 1], [-8, 0.8], [-20.4, -2.6], [-20.6, -8]];
  fill(belt, blend([-20, 0], [19, -8], red.dark, red.base, red.light));
  inside(belt, () => {
    for (const y of [-10, -6.4, -3]) line([[-20, y - 1], [-6, y + 1.8], [6, y + 2], [19, y - 0.6]], red.line, 1, 0.6);
  });
  fill([[8, -10], [13, -11], [17, -7], [16, -1], [11, 1], [7.4, -3]], red.light);
  line([[9, -3], [12, -5], [15.6, -2]], red.line, 1, 0.7);

  ctx.restore();

  // --- The near arm, with the sword. Two bones that meet at the elbow ---
  // Over the chest its bright edge fades in from the shoulder, so there is no seam at the joint.
  const fade = ctx.createRadialGradient(...shoulder, 13, ...shoulder, 36);
  fade.addColorStop(0, 'rgba(224,138,74,0)');
  fade.addColorStop(1, lamplight);
  lit(fade, upper.outline);
  const reach = Math.atan2(hand[1] - elbow[1], hand[0] - elbow[0]);
  lit(fade, ball(elbow, 5.6), limb(elbow, [hand[0] - Math.cos(reach) * 4, hand[1] - Math.sin(reach) * 4], forearm).outline);
  sword();
}
