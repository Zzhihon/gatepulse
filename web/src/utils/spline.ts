export interface Point2D {
  x: number;
  y: number;
}

interface CubicSeg {
  cp1x: number;
  cp1y: number;
  cp2x: number;
  cp2y: number;
  x: number;
  y: number;
}

/**
 * Fritsch-Carlson / Steffen weighted monotone cubic Hermite spline.
 * Produces smooth C1 cubic Bezier segments with zero overshoot at extrema.
 */
function computeMonotoneSegments(pts: Point2D[]): CubicSeg[] {
  const n = pts.length;
  if (n < 2) return [];
  if (n === 2) {
    const [p0, p1] = pts;
    const dx = p1.x - p0.x;
    const dy = p1.y - p0.y;
    return [
      {
        cp1x: p0.x + dx / 3,
        cp1y: p0.y + dy / 3,
        cp2x: p1.x - dx / 3,
        cp2y: p1.y - dy / 3,
        x: p1.x,
        y: p1.y,
      },
    ];
  }

  const h: number[] = new Array(n - 1);
  const d: number[] = new Array(n - 1);
  for (let i = 0; i < n - 1; i++) {
    const dx = pts[i + 1].x - pts[i].x;
    h[i] = dx === 0 ? 1e-6 : dx;
    d[i] = (pts[i + 1].y - pts[i].y) / h[i];
  }

  const m: number[] = new Array(n).fill(0);
  m[0] = d[0];
  m[n - 1] = d[n - 2];

  for (let i = 1; i < n - 1; i++) {
    if (d[i - 1] * d[i] <= 0) {
      m[i] = 0;
    } else {
      const w1 = 2 * h[i] + h[i - 1];
      const w2 = h[i] + 2 * h[i - 1];
      m[i] = (w1 + w2) / (w1 / d[i - 1] + w2 / d[i]);
    }
  }

  // Clamp endpoints to preserve monotonicity on boundary intervals
  if (d[0] === 0) {
    m[0] = 0;
  } else if (Math.abs(m[0]) > 3 * Math.abs(d[0])) {
    m[0] = 3 * d[0];
  }
  if (d[n - 2] === 0) {
    m[n - 1] = 0;
  } else if (Math.abs(m[n - 1]) > 3 * Math.abs(d[n - 2])) {
    m[n - 1] = 3 * d[n - 2];
  }

  // Fritsch-Carlson radius-3 constraint
  for (let i = 0; i < n - 1; i++) {
    if (Math.abs(d[i]) < 1e-12) {
      m[i] = 0;
      m[i + 1] = 0;
    } else {
      const a = m[i] / d[i];
      const b = m[i + 1] / d[i];
      const s = a * a + b * b;
      if (s > 9) {
        const tau = 3 / Math.sqrt(s);
        m[i] = tau * a * d[i];
        m[i + 1] = tau * b * d[i];
      }
    }
  }

  const segs: CubicSeg[] = [];
  for (let i = 0; i < n - 1; i++) {
    const dx = h[i];
    segs.push({
      cp1x: pts[i].x + dx / 3,
      cp1y: pts[i].y + (m[i] * dx) / 3,
      cp2x: pts[i + 1].x - dx / 3,
      cp2y: pts[i + 1].y - (m[i + 1] * dx) / 3,
      x: pts[i + 1].x,
      y: pts[i + 1].y,
    });
  }
  return segs;
}

const fmt = (n: number) => n.toFixed(2);

/** Open monotone cubic SVG path for a contiguous point run. */
export function buildSplinePath(pts: Point2D[]): string {
  if (pts.length === 0) return '';
  if (pts.length === 1) return `M ${fmt(pts[0].x)},${fmt(pts[0].y)}`;
  const segs = computeMonotoneSegments(pts);
  let d = `M ${fmt(pts[0].x)},${fmt(pts[0].y)}`;
  for (const s of segs) {
    d += ` C ${fmt(s.cp1x)},${fmt(s.cp1y)} ${fmt(s.cp2x)},${fmt(s.cp2y)} ${fmt(s.x)},${fmt(s.y)}`;
  }
  return d;
}

/** Closed area fill path bounded below by baseY using the exact same monotone cubic curve. */
export function buildSplineAreaPath(pts: Point2D[], baseY: number): string {
  if (pts.length < 2) return '';
  const curve = buildSplinePath(pts);
  const first = pts[0];
  const last = pts[pts.length - 1];
  return `${curve} L ${fmt(last.x)},${fmt(baseY)} L ${fmt(first.x)},${fmt(baseY)} Z`;
}

/** Smooth closed min-max volatility band between matching upper and lower point runs. */
export function buildSplineBandPath(upper: Point2D[], lower: Point2D[]): string {
  if (upper.length < 2 || upper.length !== lower.length) return '';
  const topCurve = buildSplinePath(upper);
  const lowSegs = computeMonotoneSegments(lower);
  const lastLow = lower[lower.length - 1];
  let d = `${topCurve} L ${fmt(lastLow.x)},${fmt(lastLow.y)}`;
  for (let i = lowSegs.length - 1; i >= 0; i--) {
    const seg = lowSegs[i];
    const target = lower[i];
    d += ` C ${fmt(seg.cp2x)},${fmt(seg.cp2y)} ${fmt(seg.cp1x)},${fmt(seg.cp1y)} ${fmt(target.x)},${fmt(target.y)}`;
  }
  return `${d} Z`;
}

/** SVG bar path with rounded top corners only and crisp flat bottom sitting on the baseline. */
export function roundedTopBarPath(x: number, y: number, w: number, h: number, radius = 4): string {
  if (h <= 0 || w <= 0) return '';
  const r = Math.max(0, Math.min(radius, w / 2, h));
  const x2 = x + w;
  const y2 = y + h;
  return [
    `M ${fmt(x)},${fmt(y2)}`,
    `L ${fmt(x)},${fmt(y + r)}`,
    `Q ${fmt(x)},${fmt(y)} ${fmt(x + r)},${fmt(y)}`,
    `L ${fmt(x2 - r)},${fmt(y)}`,
    `Q ${fmt(x2)},${fmt(y)} ${fmt(x2)},${fmt(y + r)}`,
    `L ${fmt(x2)},${fmt(y2)}`,
    'Z',
  ].join(' ');
}

export interface NiceScaleResult {
  min: number;
  max: number;
  ticks: number[];
}

const RATIO_STEPS = [0.005, 0.01, 0.02, 0.025, 0.05, 0.1, 0.2, 0.25];
const LATENCY_STEPS = [
  25, 50, 100, 200, 250, 500, 1000, 2000, 2500, 5000, 10000, 15000, 20000, 30000,
  60000, 120000, 300000, 600000, 900000, 1800000, 3600000,
];
const USD_STEPS = [
  0.001, 0.002, 0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.25, 0.5, 1, 2, 2.5, 5, 10, 20, 25, 50, 100,
];
const RPM_STEPS = [0.5, 1, 2, 5, 10, 20, 25, 50, 100, 200, 250, 500, 1000, 2000, 5000];

/**
 * Computes clean human-rounded Y-axis min/max bounds and ticks around valid data.
 * Avoids wasting chart height on empty space (e.g. cache hovering 92%-97% scales to ~90%-100%).
 */
export function computeNiceScale(
  values: number[],
  mode: 'ratio' | 'latency' | 'usd' | 'rpm',
  tickIntervals = 4,
): NiceScaleResult {
  const finite = values.filter((v) => Number.isFinite(v));

  if (mode === 'rpm') {
    if (finite.length === 0) {
      return { min: 0, max: 10, ticks: [0, 2.5, 5, 7.5, 10] };
    }
    const hiRaw = Math.max(...finite);
    if (hiRaw <= 0) {
      return { min: 0, max: 10, ticks: [0, 2.5, 5, 7.5, 10] };
    }
    const hi = hiRaw * 1.15;
    const rawStep = hi / tickIntervals;
    let step = RPM_STEPS.find((s) => s >= rawStep);
    if (!step) {
      const mag = Math.pow(10, Math.floor(Math.log10(rawStep)));
      step = Math.ceil(rawStep / mag) * mag;
    }
    const min = 0;
    const max = Math.max(step * 2, Math.ceil(hi / step) * step);
    const count = Math.max(2, Math.min(5, Math.round(max / step)));
    const actualStep = max / count;
    const ticks: number[] = [];
    for (let i = 0; i <= count; i++) {
      ticks.push(Number((actualStep * i).toFixed(1)));
    }
    return { min, max, ticks };
  }

  if (mode === 'usd') {
    if (finite.length === 0) {
      return { min: 0, max: 1, ticks: [0, 0.25, 0.5, 0.75, 1] };
    }
    const hiRaw = Math.max(...finite);
    if (hiRaw <= 0) {
      return { min: 0, max: 1, ticks: [0, 0.25, 0.5, 0.75, 1] };
    }
    const hi = hiRaw * 1.15;
    const rawStep = hi / tickIntervals;
    let step = USD_STEPS.find((s) => s >= rawStep);
    if (!step) {
      const mag = Math.pow(10, Math.floor(Math.log10(rawStep)));
      step = Math.ceil(rawStep / mag) * mag;
    }
    const min = 0;
    const max = Math.max(step * 2, Math.ceil(hi / step) * step);
    const count = Math.max(2, Math.min(5, Math.round(max / step)));
    const actualStep = max / count;
    const ticks: number[] = [];
    for (let i = 0; i <= count; i++) {
      ticks.push(Number((actualStep * i).toFixed(4)));
    }
    return { min, max, ticks };
  }

  if (mode === 'ratio') {
    if (finite.length === 0) {
      return { min: 0, max: 1, ticks: [0, 0.25, 0.5, 0.75, 1] };
    }
    let lo = Math.max(0, Math.min(...finite));
    let hi = Math.min(1, Math.max(...finite));

    if (hi - lo < 0.015) {
      if (hi <= 0.02) {
        lo = 0;
        hi = 0.08;
      } else if (lo >= 0.96) {
        lo = 0.90;
        hi = 1.0;
      } else {
        lo = Math.max(0, lo - 0.04);
        hi = Math.min(1, hi + 0.04);
      }
    } else {
      const span = hi - lo;
      const padLo = lo <= 0.02 ? 0 : Math.max(0.01, span * 0.18);
      const padHi = Math.max(0.01, span * 0.18);
      lo = Math.max(0, lo - padLo);
      hi = Math.min(1, hi + padHi);
      if (lo < 0.04) lo = 0;
    }

    const rawStep = (hi - lo) / tickIntervals;
    const step = RATIO_STEPS.find((s) => s >= rawStep) ?? 0.25;

    let min = Math.max(0, Math.floor(lo / step) * step);
    let max = Math.min(1, Math.ceil(hi / step) * step);

    // Ensure exact clean span of at least 2 steps
    while (max - min < step * 2) {
      if (min >= step) min = Math.max(0, min - step);
      else if (max + step <= 1) max = Math.min(1, max + step);
      else break;
    }

    // Build 4 or 5 evenly spaced rounded ticks
    const count = Math.max(2, Math.min(5, Math.round((max - min) / step)));
    const actualStep = (max - min) / count;
    const ticks: number[] = [];
    for (let i = 0; i <= count; i++) {
      ticks.push(Number((min + actualStep * i).toFixed(4)));
    }
    return { min, max, ticks };
  }

  // Latency mode (ms, >= 0)
  if (finite.length === 0) {
    return { min: 0, max: 1000, ticks: [0, 250, 500, 750, 1000] };
  }
  let lo = Math.max(0, Math.min(...finite));
  let hi = Math.max(...finite);
  if (hi <= 0) {
    return { min: 0, max: 1000, ticks: [0, 250, 500, 750, 1000] };
  }

  const span = Math.max(200, hi - lo);
  lo = lo <= hi * 0.28 ? 0 : Math.max(0, lo - span * 0.18);
  hi = hi + Math.max(120, span * 0.18);

  const rawStep = (hi - lo) / tickIntervals;
  let step = LATENCY_STEPS.find((s) => s >= rawStep);
  if (!step) {
    const mag = Math.pow(10, Math.floor(Math.log10(rawStep)));
    step = Math.ceil(rawStep / mag) * mag;
  }

  const min = Math.max(0, Math.floor(lo / step) * step);
  const max = Math.max(min + step * 2, Math.ceil(hi / step) * step);
  const count = Math.max(2, Math.min(5, Math.round((max - min) / step)));
  const actualStep = (max - min) / count;
  const ticks: number[] = [];
  for (let i = 0; i <= count; i++) {
    ticks.push(Math.round(min + actualStep * i));
  }
  return { min, max, ticks };
}
