import { type Arm, drawFighter, FLOOR, FOREARM, type Point, UPPER_ARM } from './fighter';

/** Right, up and towards the reader. */
type Space = [number, number, number];

/** Starts the moving parts of storyHtml inside root. Returns a function that stops them. */
export function mountStory(root: ParentNode): () => void {
  const still = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
  const stops = [uncoil(root, still), swing(root, still)];
  return () => stops.forEach((stop) => stop());
}

const clamp = (v: number) => Math.min(1, Math.max(0, v));
const ease = (v: number) => v * v * (3 - 2 * v);
const mix = (a: Space, b: Space, t: number): Space => [a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, a[2] + (b[2] - a[2]) * t];
const unit = (v: Space): Space => {
  const long = Math.hypot(...v) || 1;
  return [v[0] / long, v[1] / long, v[2] / long];
};
/** The part of v that is at a right angle to n. */
const across = (v: Space, n: Space): Space => {
  const along = v[0] * n[0] + v[1] * n[1] + v[2] * n[2];
  return unit([v[0] - n[0] * along, v[1] - n[1] * along, v[2] - n[2] * along]);
};
const cross = (a: Space, b: Space): Space => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]];

/** The blade that goes from a belt to a sword. It keeps its length: only its bend changes. */
function uncoil(root: ParentNode, still: boolean): () => void {
  const find = <T extends Element>(name: string) => root.querySelector<T>(`[data-${name}]`);
  const scale = find<SVGGElement>('scale');
  const edge = find('edge');
  const ridge = find('ridge');
  const hilt = find('hilt');
  const slider = find<HTMLInputElement>('draw');
  if (!scale || !edge || !ridge || !hilt || !slider) return () => {};

  const steps = 180;
  const length = 560;
  const left = 70;

  let ticks = `<path d="M${left} 222H${left + length}"/>`;
  for (let foot = 0; foot <= 5; foot++) {
    const x = left + (foot * length) / 5;
    ticks += `<path d="M${x} 222v8"/><text x="${x}" y="246" text-anchor="middle" stroke="none">${foot} ft</text>`;
  }
  scale.innerHTML = ticks;

  const draw = (drawn: number) => {
    const e = ease(drawn);
    const spine: Array<[number, number, number]> = [[0, 0, 0]];
    let [x, y, angle] = [0, 0, 0];
    for (let i = 1; i <= steps; i++) {
      const s = i / steps;
      // The blade straightens from the grip outwards, so the coil rolls along it.
      const open = ease(clamp((e * 1.16 - s) / 0.16));
      const coil = -Math.PI * 3.5 * (0.78 + 0.44 * s);
      const wave = 1.5 * Math.cos(s * 9.4 + 0.4) * (0.5 + s);
      angle += (coil * (1 - open) + wave * open) / steps;
      x += (Math.cos(angle) * length) / steps;
      y += (Math.sin(angle) * length) / steps;
      spine.push([x, y, angle]);
    }
    const ox = left + 190 * (1 - e);
    const oy = Math.max(118 + 80 * (1 - e), 10 - Math.min(...spine.map((p) => p[1])));
    const at = (px: number, py: number) => `${(px + ox).toFixed(1)} ${(py + oy).toFixed(1)}`;
    const upper: string[] = [];
    const lower: string[] = [];
    spine.forEach(([px, py, a], i) => {
      const s = i / steps;
      const half = 4.25 * (s > 0.9 ? ((1 - s) / 0.1) ** 0.6 : 1);
      upper.push(at(px - Math.sin(a) * half, py + Math.cos(a) * half));
      lower.push(at(px + Math.sin(a) * half, py - Math.cos(a) * half));
    });
    edge.setAttribute('d', `M${upper.join('L')}L${lower.reverse().join('L')}Z`);
    ridge.setAttribute('d', `M${spine.slice(0, -12).map(([px, py]) => at(px, py)).join('L')}`);
    hilt.setAttribute('transform', `translate(${ox} ${oy})`);
    scale.style.opacity = String(clamp((e - 0.75) * 4));
  };

  const show = (drawn: number) => {
    slider.value = String(drawn * 1000);
    draw(drawn);
  };

  let frame = 0;
  const onInput = () => {
    cancelAnimationFrame(frame);
    draw(Number(slider.value) / 1000);
  };
  slider.addEventListener('input', onInput);

  if (still) {
    show(1);
  } else {
    show(0);
    let start: number | undefined;
    const play = (now: number) => {
      start ??= now;
      const t = clamp((now - start - 700) / 2400);
      show(t);
      if (t < 1) frame = requestAnimationFrame(play);
    };
    frame = requestAnimationFrame(play);
  }

  return () => {
    cancelAnimationFrame(frame);
    slider.removeEventListener('input', onInput);
  };
}

/**
 * The fighter. His sword hand follows the pointer, and the blade trails behind it. When the pointer wiggles fast, he swings
 * a figure of eight from the shoulder: the hand cuts down through the middle and comes up at the
 * side, first on one side of him and then on the other. The fist stays in line with the forearm, and the wrist only gives
 * a little. The sword follows behind the arm, and the tip is far behind the grip. The blade is looser than a real one: each
 * turn of the hand runs along it as a wave, and the thin end whips past and swings back.
 *
 * He only moves while the pointer moves over him.
 */
function swing(root: ParentNode, still: boolean): () => void {
  const canvas = root.querySelector<HTMLCanvasElement>('[data-swing]');
  const ctx = canvas?.getContext('2d');
  if (!canvas || !ctx) return () => {};

  const links = 40;
  // 1 is the speed of a real fight. Slower lets the eye follow the blade.
  const tempo = 0.6;
  // How many steps the tip is behind the hand.
  const lag = Math.round(14 / tempo);
  const height = 420;
  const link = 208 / links;
  // How far the wrist can bend, in radians.
  const wrist = 0.7;
  // How far the hand can get from the shoulder.
  const REACH = 74;
  let width = 0;
  let time = 0;
  // How far he is in the figure of eight. One full turn is both sides.
  let turn = 0;
  let lean = 0;
  let shift: Point = [0, 0];
  let pointer: Point | null = null;
  // Where the hand goes when it follows the pointer, from his shoulder, and where it is on its way there.
  let goal: Point = [0, 0];
  let reach: Point = [0, 0];
  // How much the pointer goes to and fro. Each sharp turn adds to it. At 1 he swings the figure of eight.
  let wiggle = 1;
  // 0 is a hand that follows the pointer, and 1 is the figure of eight.
  let wild = 1;
  // The last movement of the pointer.
  let course: Point = [0, 0];
  // 0 is rest and 1 is full speed. Pointer movement adds to it, and it runs out in about a second.
  let energy = 1;
  // Steps since he ran out of energy. The blade needs some time to come to rest.
  let quiet = 0;
  // 0 is the figure of eight on both sides of him, and 1 is a smaller one in front of him.
  let front = 0;
  let arm: Arm = { shoulder: [0, 0], elbow: [0, 0], hand: [0, 0] };
  let fist: { at: Space; along: Space; axis: Space } = { at: [0, 0, 0], along: [1, 0, 0], axis: [0, -1, 0] };
  // The directions of the sword in the last steps. Newest first.
  const pulls: Space[] = [];
  const blade: Array<{ at: Space; axis: Space }> = [];
  // The direction of each link of the blade as we see it, in radians, and how fast it turns.
  const bends: number[] = [];
  const speeds: number[] = [];
  const trail: Point[][] = [];

  // All the points below are in the fighter's own units. This is where he stands on the canvas.
  const size = () => Math.min(0.98, Math.max(0.8, width / 620));
  const origin = (): Point => [width / 2, height - 34 - FLOOR * size()];
  /** Things closer to the reader look a little larger. */
  const flat = ([x, y, z]: Space): Point => {
    const near = 1 + z / 2600;
    return [x * near, -80 - (y - 80) * near];
  };

  const resize = () => {
    const ratio = Math.min(2, window.devicePixelRatio || 1);
    width = canvas.clientWidth;
    canvas.width = width * ratio;
    canvas.height = height * ratio;
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
  };

  /**
   * A point on the figure of eight, as a direction from his shoulder. In the middle it points at the reader. When he swings
   * in front, the middle is `ahead` of him and the figure is `small`.
   */
  const eight = (at: number, wide: number, high: number, lift: number, ahead: number, small: number): Space => {
    const x = (wide + (small - wide) * front) * Math.sin(at) + ahead * front;
    const y = lift - high * Math.sin(2 * at) * (1 - 0.35 * front);
    return unit([x, y, Math.sqrt(Math.max(0.02, 1 - x * x - y * y))]);
  };
  /** A blade that points at the reader would look like a dot. This turns it aside, so most of its length is always seen. */
  const aside = ([x, y, z]: Space): Space => {
    const turned = 0.16 + 0.29 * front;
    const seen = Math.max(0.02, Math.hypot(x, y));
    const more = Math.sqrt(seen * seen + turned * (1 - seen * seen)) / seen;
    return unit([x * more, y * more, z * Math.sqrt(1 - turned)]);
  };

  /** The nearest way to turn from one direction to another. */
  const off = (from: number, to: number) => Math.atan2(Math.sin(to - from), Math.cos(to - from));
  /** Turns every link a little: towards its place in the swing, and towards its neighbours, because steel wants to be straight. */
  const whip = (aims: number[]) => {
    for (let i = bends.length; i < links; i++) {
      bends.push(i ? bends[i - 1] + off(bends[i - 1], aims[i]) : aims[i]);
      speeds.push(0);
    }
    const waves = 2;
    // Speed holds the blade out. At rest it hangs.
    const weight = 0.0012 + 0.009 * (1 - energy) ** 2;
    for (let wave = 0; wave < waves; wave++) {
      bends[0] += Math.max(-0.16, Math.min(0.16, off(bends[0], aims[0]) / waves));
      const was = [...bends];
      for (let i = 1; i < links; i++) {
        const s = i / links;
        const next = was[Math.min(i + 1, links - 1)];
        const guide = 0.005 + 0.03 * (1 - s) ** 3;
        speeds[i] += off(was[i], aims[i]) * guide + (was[i - 1] + next - 2 * was[i]) * 0.5 - Math.cos(was[i]) * weight * s;
        speeds[i] *= 0.97;
        bends[i] += speeds[i];
      }
    }
  };

  const step = () => {
    time += energy / 60;
    if (pointer) front += (ease(clamp((pointer[0] / width - 0.5) / 0.22)) - front) * 0.05 * energy;
    // Each cut down through the middle is faster than the way up.
    wiggle *= 0.982;
    wild += (ease(clamp((wiggle - 0.35) / 0.4)) - wild) * 0.09;
    turn += 0.058 * tempo * energy * wild * (1 + 0.2 * front) * (1 + 0.35 * Math.cos(2 * turn));

    const last = reach;
    reach = [reach[0] + (goal[0] - reach[0]) * 0.2, reach[1] + (goal[1] - reach[1]) * 0.2];
    // A hand close to the shoulder is in front of his chest, with the arm towards the reader.
    const far = Math.hypot(...reach);
    const straight = 60 + (15 * far) / REACH;
    const follow: Space = [reach[0] / straight, reach[1] / straight, Math.sqrt(Math.max(0.02, 1 - (far / straight) ** 2))];
    // The figure of eight starts on the side where the hand is.
    if (wild < 0.03) turn = Math.asin(Math.max(-1, Math.min(1, follow[0])));
    const arc = unit(mix(follow, eight(turn, 0.93, 0.58, 0, 0.25, 0.65), wild));
    // His body starts each cut: the hips move over his feet and sink, and the shoulder follows.
    const effort = Math.sin(2 * turn + 0.7) * wild;
    lean += (0.09 * arc[0] + 0.05 * front - lean) * 0.12;
    shift = [shift[0] + (9 * arc[0] + 5 * front - shift[0]) * 0.1, shift[1] + (1 + 4 * effort - shift[1]) * 0.15];
    const [sx, sy] = [-23 + 8 * arc[0], -65 - 7 * arc[1]];
    const shoulder: Space = [
      shift[0] + sx * Math.cos(lean) - sy * Math.sin(lean),
      -shift[1] - sx * Math.sin(lean) - sy * Math.cos(lean),
      10,
    ];
    // The arm reaches out in the cut, and folds to lift the sword for the next one.
    const long = straight + (60 + 15 * effort - straight) * wild;
    const hand = shoulder.map((v, i) => v + arc[i] * long) as Space;
    const along = (UPPER_ARM ** 2 + long ** 2 - FOREARM ** 2) / (2 * long);
    // The elbow points down and away from his body, and turns past the reader where it has to change sides.
    const under = across([-0.7, -0.8, 0.45], arc);
    const out = Math.sqrt(UPPER_ARM ** 2 - along ** 2);
    const elbow = shoulder.map((v, i) => v + arc[i] * along + under[i] * out) as Space;
    arm = { shoulder: flat(shoulder), elbow: flat(elbow), hand: flat(hand) };

    // The sword makes the same figure, wider and a little later.
    const swung = aside(eight(turn - 0.4, 0.98, 0.64, 0.1, 0.51, 0.44));
    // When the hand follows the pointer, the sword points away from him and is left behind by a fast hand.
    const away = far || 1;
    const led = unit([
      reach[0] / away - (reach[0] - last[0]) * 0.14,
      reach[1] / away - (reach[1] - last[1]) * 0.14,
      0.25,
    ]);
    pulls.unshift(unit(mix(led, swung, wild)));
    while (pulls.length <= lag + 1) pulls.push(pulls[0]);
    pulls.length = lag + 2;

    const forearm = unit([hand[0] - elbow[0], hand[1] - elbow[1], hand[2] - elbow[2]]);
    const bend = Math.acos(Math.min(1, forearm[0] * pulls[0][0] + forearm[1] * pulls[0][1] + forearm[2] * pulls[0][2]));
    const held = unit(mix(forearm, pulls[0], Math.min(1, wrist / Math.max(bend, 0.01))));
    fist = { at: hand, along: held, axis: across([0, -1, 0], held) };

    const aims: number[] = [];
    for (let i = 0; i < links; i++) {
      const s = i / (links - 1);
      // Stiff near the grip and loose at the tip.
      const late = lag * s ** 1.35;
      const n = Math.floor(late);
      // It leaves the hilt in the direction of the grip.
      const way = mix(held, mix(pulls[n], pulls[n + 1], late - n), ease(clamp(i / 7)));
      aims.push(Math.atan2(way[1], way[0]));
    }
    whip(aims);

    let [x, y] = flat(hand.map((v, i) => v + held[i] * 9) as Space);
    blade.length = 0;
    for (const bend of bends) {
      // What would go into the ground curves over, and lies on it.
      const level = clamp(1 - (FLOOR - 2 - y) / 34);
      const down = Math.min(-Math.sin(bend), Math.sqrt(1 - level * level));
      const aside = Math.sqrt(1 - down * down) * (Math.cos(bend) < 0 ? -1 : 1);
      blade.push({ at: [x, -y, 0], axis: across([0.3, 0.5, 0.81], [aside, -down, 0]) });
      x += aside * link;
      y += down * link;
    }
    trail.push(blade.map((p) => flat(p.at)));
    if (trail.length > 96 / tempo) trail.shift();
  };

  const stroke = (colour: string, thick: number, ...points: Point[]) => {
    ctx.beginPath();
    points.forEach((p, i) => (i ? ctx.lineTo(...p) : ctx.moveTo(...p)));
    ctx.strokeStyle = colour;
    ctx.lineWidth = thick;
    ctx.stroke();
  };
  const disc = (colour: string, x: number, y: number, rx: number, ry = rx) => {
    ctx.beginPath();
    ctx.ellipse(x, y, rx, ry, 0, 0, Math.PI * 2);
    ctx.fillStyle = colour;
    ctx.fill();
  };

  /** The blade is a flatstrip, so it shows its face or its edge. */
  const steel = () => {
    const edges = blade.map(({ at, axis }, i): [Point, Point] => {
      const half = 3.4 * Math.min(1, (links - 1 - i) / 7);
      const side = (sign: number) => flat([at[0] + axis[0] * half * sign, at[1] + axis[1] * half * sign, at[2] + axis[2] * half * sign]);
      return [side(1), side(-1)];
    });
    ctx.lineWidth = 1.1;
    for (let i = 1; i < links; i++) {
      const { at, axis } = blade[i];
      const before = blade[i - 1].at;
      const dir = unit([at[0] - before[0], at[1] - before[1], at[2] - before[2]]);
      // The face of the strip looks this way. It shines when it turns to the light.
      const face = cross(dir, axis);
      const shine = Math.abs(face[0] * 0.35 + face[1] * 0.55 + face[2] * 0.76) ** 2;
      const colour = `rgb(${Math.round(178 + 77 * shine)},${Math.round(188 + 65 * shine)},${Math.round(212 + 40 * shine)})`;
      ctx.beginPath();
      ctx.moveTo(...edges[i - 1][0]);
      ctx.lineTo(...edges[i][0]);
      ctx.lineTo(...edges[i][1]);
      ctx.lineTo(...edges[i - 1][1]);
      ctx.closePath();
      ctx.fillStyle = colour;
      ctx.strokeStyle = colour;
      ctx.fill();
      ctx.stroke();
    }
  };

  /** The bow goes round the knuckles, and always stays on the same side of the arm. */
  const hilt = () => {
    const { at, along, axis } = fist;
    const on = (d: number, out: number): Point =>
      flat([at[0] + along[0] * d + axis[0] * out, at[1] + along[1] * d + axis[1] * out, at[2] + along[2] * d + axis[2] * out]);
    ctx.lineCap = 'round';
    stroke('#D63A27', 5.5, on(-9, 0), on(9, 0));
    disc('#120A0C', ...arm.hand, 6);
    // The fist, with the fingers closed over the grip.
    ctx.lineWidth = 5;
    ctx.beginPath();
    [on(-5, -3), on(5, -3), on(5.4, 3), on(-5.4, 3)].forEach((p, i) => (i ? ctx.lineTo(...p) : ctx.moveTo(...p)));
    ctx.closePath();
    ctx.fillStyle = '#120A0C';
    ctx.strokeStyle = '#120A0C';
    ctx.fill();
    ctx.stroke();
    stroke('#EDAE2F', 2.6, on(9, -5), on(9, 6));
    stroke('#EDAE2F', 2.6, on(-9, -4), on(-9, 6));
    ctx.beginPath();
    ctx.moveTo(...on(9, 6));
    ctx.bezierCurveTo(...on(8, 12), ...on(-8, 12), ...on(-9, 6));
    ctx.strokeStyle = '#EDAE2F';
    ctx.lineWidth = 2.2;
    ctx.stroke();
  };

  // [link, strength]: the points on the blade that leave an arc of light.
  const arcs: Point[] = [[links - 1, 0.8], [links - 5, 0.45], [links - 10, 0.35], [links - 16, 0.25]];

  const paint = () => {
    const glow = ctx.createRadialGradient(width / 2, height * 0.62, 10, width / 2, height * 0.62, Math.max(width * 0.6, 260));
    glow.addColorStop(0, '#5B2A22');
    glow.addColorStop(0.5, '#2A1A28');
    glow.addColorStop(1, '#0F1426');
    ctx.fillStyle = glow;
    ctx.fillRect(0, 0, width, height);

    ctx.save();
    ctx.translate(...origin());
    ctx.scale(size(), size());
    disc('#150C10', 0, FLOOR, 190, 17);
    for (const x of [-76, 70]) disc('#080507', x, FLOOR + 1, 30, 5);
    ctx.lineJoin = 'round';
    ctx.lineCap = 'butt';
    for (const [at, strength] of arcs) {
      for (let i = 1; i < trail.length; i++) {
        const k = i / trail.length;
        const colour = `rgba(255,${Math.round(190 + k * 50)},${Math.round(90 + k * 110)},${k * k * strength})`;
        stroke(colour, 0.5 + k * (at === links - 1 ? 2.2 : 1.2), trail[i - 1][at], trail[i][at]);
      }
    }

    drawFighter(ctx, arm, shift, lean, still ? 2 : Math.sin(time * 3.1) * 4, () => {
      steel();
      hilt();
    });
    ctx.restore();
  };

  resize();
  // Start in mid-swing.
  for (let i = 0; i < 300; i++) step();
  paint();
  // This picture stays until the pointer moves.
  goal = [arm.hand[0] - arm.shoulder[0], arm.shoulder[1] - arm.hand[1]];
  reach = goal;
  wiggle = 0;
  energy = 0;
  quiet = Infinity;

  const sized = new ResizeObserver(() => {
    if (canvas.clientWidth === width || canvas.clientWidth === 0) return;
    resize();
    paint();
  });
  sized.observe(canvas);
  if (still) return () => sized.disconnect();

  const onMove = (e: PointerEvent) => {
    const box = canvas.getBoundingClientRect();
    const now: Point = [e.clientX - box.left, e.clientY - box.top];
    if (pointer) {
      const [dx, dy] = [now[0] - pointer[0], now[1] - pointer[1]];
      energy = Math.min(1, energy + Math.hypot(dx, dy) / 90);
      // A sharp turn at speed is a wiggle. A slow one, or a round path, is not.
      if (dx * course[0] + dy * course[1] < 0 && Math.hypot(...course) > 12) {
        wiggle = Math.min(1.2, wiggle + 0.3);
        course = [0, 0];
      }
      course = [course[0] * 0.8 + dx, course[1] * 0.8 + dy];
    }
    pointer = now;
    const [ox, oy] = origin();
    const [gx, gy] = [(now[0] - ox) / size() - arm.shoulder[0], arm.shoulder[1] - (now[1] - oy) / size()];
    const within = Math.min(1, REACH / (Math.hypot(gx, gy) || 1));
    goal = [gx * within, gy * within];
    quiet = 0;
  };
  // Coming back at another place is not movement over him.
  const onLeave = () => {
    pointer = null;
    course = [0, 0];
  };
  canvas.addEventListener('pointermove', onMove);
  canvas.addEventListener('pointerleave', onLeave);
  canvas.addEventListener('pointercancel', onLeave);

  let frame = 0;
  let last = 0;
  // Steps that are due but not taken yet.
  let owed = 0;
  const loop = (now: number) => {
    // The swing follows the clock: 60 steps a second on every screen. After a pause it goes on from where it was.
    owed = Math.min(owed + (now - last) * 0.06, 4);
    last = now;
    if (owed >= 0.9) {
      for (; owed >= 0.9; owed--) {
        if (quiet > 300) continue;
        step();
        energy = energy < 0.02 ? 0 : energy * 0.965;
        quiet = energy ? 0 : quiet + 1;
      }
      if (quiet <= 300) paint();
    }
    frame = requestAnimationFrame(loop);
  };
  const seen = new IntersectionObserver(([entry]) => {
    cancelAnimationFrame(frame);
    if (entry.isIntersecting) frame = requestAnimationFrame(loop);
  });
  seen.observe(canvas);

  return () => {
    cancelAnimationFrame(frame);
    seen.disconnect();
    sized.disconnect();
    canvas.removeEventListener('pointermove', onMove);
    canvas.removeEventListener('pointerleave', onLeave);
    canvas.removeEventListener('pointercancel', onLeave);
  };
}
