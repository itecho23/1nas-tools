export interface SparkPoint {
  x: number;
  y: number;
}

export interface SparkShape {
  line: string;
  area: string;
  dot: SparkPoint | null;
  active: boolean;
}

export interface NetworkSparkInput {
  rx: readonly number[];
  tx: readonly number[];
  maxSlots: number;
  width: number;
  height: number;
}

export interface NetworkSparkLayout {
  rx: SparkShape;
  tx: SparkShape;
  padLeft: number;
  right: number;
  top: number;
  mid: number;
  base: number;
  showRxDot: boolean;
  showTxDot: boolean;
}

export const SPARK_DOT_R = { rx: 3.1, tx: 2.6 } as const;
export const SPARK_HALO_R = { rx: 6.5, tx: 5.4 } as const;
export const SPARK_PAD_L = 8;
export const SPARK_PAD_R = SPARK_HALO_R.rx + 4;

const SPARK_MIN_SPAN = 1024;
const SPARK_HEADROOM = 1.18;
const SPARK_DOT_MERGE = SPARK_HALO_R.rx - 0.5;

function clampY(y: number, topY: number, baseY: number): number {
  return Math.min(baseY, Math.max(topY, y));
}

function sparkY(value: number, peak: number, topY: number, baseY: number): number {
  const safeVal = Number.isFinite(value) && value > 0 ? value : 0;
  const ratio = Math.min(1, Math.max(0, safeVal / peak));
  return clampY(baseY - ratio * (baseY - topY), topY, baseY);
}

/** Fritsch-Carlson 单调三次样条：在严格不越过峰谷边界的前提下生成平滑折线。 */
function monotoneCubicPath(points: SparkPoint[], topY: number, baseY: number): string {
  const n = points.length;
  if (n < 2) return "";
  const dx = new Array<number>(n - 1);
  const dy = new Array<number>(n - 1);
  const slopes = new Array<number>(n - 1);
  for (let i = 0; i < n - 1; i += 1) {
    dx[i] = Math.max(0.001, points[i + 1].x - points[i].x);
    dy[i] = points[i + 1].y - points[i].y;
    slopes[i] = dy[i] / dx[i];
  }
  const tangents = new Array<number>(n);
  tangents[0] = slopes[0];
  tangents[n - 1] = slopes[n - 2];
  for (let i = 1; i < n - 1; i += 1) {
    if (slopes[i - 1] * slopes[i] <= 0) {
      tangents[i] = 0;
    } else {
      const w1 = 2 * dx[i] + dx[i - 1];
      const w2 = dx[i] + 2 * dx[i - 1];
      tangents[i] = (w1 + w2) / (w1 / slopes[i - 1] + w2 / slopes[i]);
    }
  }
  for (let i = 0; i < n - 1; i += 1) {
    if (Math.abs(slopes[i]) < 1e-6) {
      tangents[i] = 0;
      tangents[i + 1] = 0;
      continue;
    }
    const a = tangents[i] / slopes[i];
    const b = tangents[i + 1] / slopes[i];
    const h = Math.hypot(a, b);
    if (h > 3) {
      const scale = 3 / h;
      tangents[i] = scale * a * slopes[i];
      tangents[i + 1] = scale * b * slopes[i];
    }
  }
  let d = `M ${points[0].x.toFixed(2)} ${points[0].y.toFixed(2)}`;
  for (let i = 0; i < n - 1; i += 1) {
    const p0 = points[i];
    const p1 = points[i + 1];
    const seg = dx[i] / 3;
    const cp1x = p0.x + seg;
    const cp1y = clampY(p0.y + tangents[i] * seg, topY, baseY);
    const cp2x = p1.x - seg;
    const cp2y = clampY(p1.y - tangents[i + 1] * seg, topY, baseY);
    d += ` C ${cp1x.toFixed(2)} ${cp1y.toFixed(2)}, ${cp2x.toFixed(2)} ${cp2y.toFixed(2)}, ${p1.x.toFixed(2)} ${p1.y.toFixed(2)}`;
  }
  return d;
}

function buildSparkShape(
  values: readonly number[],
  peak: number,
  maxSlots: number,
  rightX: number,
  topY: number,
  baseY: number,
): SparkShape {
  const flatLine = `M ${SPARK_PAD_L} ${baseY} L ${rightX} ${baseY}`;
  const count = values.length;
  if (count === 0) {
    return { line: flatLine, area: "", dot: null, active: false };
  }
  if (count === 1) {
    const val = Number.isFinite(values[0]) && values[0] > 0 ? values[0] : 0;
    const y = Number(sparkY(val, peak, topY, baseY).toFixed(2));
    return { line: "", area: "", dot: { x: rightX, y }, active: val > 0 };
  }
  const slots = Math.max(2, maxSlots);
  const stepX = (rightX - SPARK_PAD_L) / (slots - 1);
  const points: SparkPoint[] = values.map((value, idx) => ({
    x: Number((rightX - (count - 1 - idx) * stepX).toFixed(2)),
    y: Number(sparkY(value, peak, topY, baseY).toFixed(2)),
  }));
  const line = monotoneCubicPath(points, topY, baseY);
  const firstX = points[0].x.toFixed(2);
  const last = points[points.length - 1];
  const area = `${line} L ${last.x.toFixed(2)} ${baseY} L ${firstX} ${baseY} Z`;
  const hasSignal = values.some((v) => Number.isFinite(v) && v > 0);
  return { line, area, dot: { x: last.x, y: last.y }, active: hasSignal };
}

/**
 * 纯函数计算实时网络双折线图几何，保证在不同卡片宽高（含矮屏 60px / 74px / 90px）下
 * 基线、波形与末端光晕始终完整落在视口内部不被裁剪。
 */
export function buildNetworkSpark(input: NetworkSparkInput): NetworkSparkLayout {
  const safeWidth = Math.max(60, Math.round(input.width));
  const safeHeight = Math.max(40, Math.round(input.height));
  const rightX = Number((safeWidth - SPARK_PAD_R).toFixed(2));
  const topY = safeHeight <= 64 ? 19 : 21;
  const bottomPad = safeHeight <= 64 ? SPARK_HALO_R.rx + 1 : SPARK_HALO_R.rx + 2;
  const baseY = Math.max(topY + 12, Number((safeHeight - bottomPad).toFixed(1)));
  const midY = Number(((baseY + topY) / 2).toFixed(1));

  let maxVal = 0;
  for (const v of input.rx) {
    if (Number.isFinite(v) && v > maxVal) maxVal = v;
  }
  for (const v of input.tx) {
    if (Number.isFinite(v) && v > maxVal) maxVal = v;
  }
  const peak = Math.max(SPARK_MIN_SPAN, maxVal * SPARK_HEADROOM);

  const rx = buildSparkShape(input.rx, peak, input.maxSlots, rightX, topY, baseY);
  const tx = buildSparkShape(input.tx, peak, input.maxSlots, rightX, topY, baseY);

  const rxActive = Boolean(rx.dot && rx.active);
  const txActive = Boolean(tx.dot && tx.active);
  let showRxDot = rxActive;
  let showTxDot = txActive;

  if (rxActive && txActive && rx.dot && tx.dot && Math.abs(rx.dot.y - tx.dot.y) < SPARK_DOT_MERGE) {
    const latestRx = input.rx[input.rx.length - 1] ?? 0;
    const latestTx = input.tx[input.tx.length - 1] ?? 0;
    if (latestTx > latestRx) {
      showRxDot = false;
      showTxDot = true;
    } else {
      showRxDot = true;
      showTxDot = false;
    }
  }

  return {
    rx,
    tx,
    padLeft: SPARK_PAD_L,
    right: rightX,
    top: topY,
    mid: midY,
    base: baseY,
    showRxDot,
    showTxDot,
  };
}
