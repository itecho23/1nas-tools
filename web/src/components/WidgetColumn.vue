<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { ArrowDown, ArrowUp, Cpu, HardDrive, Wifi } from "lucide-vue-next";
import { hostState } from "@/stores/host";
import { formatBytes, formatBytesPerSec, formatMenuBarDate, formatPercent, splitBytesPerSec } from "@/utils/format";

const now = ref(new Date());
let timer: ReturnType<typeof setInterval> | undefined;
/** 首帧绘制后再开启圆环与进度条的目标值，让首次加载和返回桌面都有平滑生长动画。 */
const gaugesReady = ref(false);
let gaugeRaf1 = 0;
let gaugeRaf2 = 0;
/** 网络图表按实际像素宽度绘制，圆点与线宽不会被拉伸变形。 */
const chartRef = ref<HTMLElement | null>(null);
const sparkW = ref(238);
const sparkH = ref(96);
let chartObserver: ResizeObserver | undefined;
onMounted(() => {
  timer = setInterval(() => (now.value = new Date()), 30_000);
  gaugeRaf1 = requestAnimationFrame(() => {
    gaugeRaf2 = requestAnimationFrame(() => {
      gaugesReady.value = true;
    });
  });
  chartObserver = new ResizeObserver(() => {
    const width = chartRef.value?.clientWidth ?? 0;
    const height = chartRef.value?.clientHeight ?? 0;
    if (width > 40) sparkW.value = Math.round(width);
    if (height > 30) sparkH.value = Math.round(height);
  });
  if (chartRef.value) chartObserver.observe(chartRef.value);
});
onBeforeUnmount(() => {
  if (timer) clearInterval(timer);
  if (gaugeRaf1) cancelAnimationFrame(gaugeRaf1);
  if (gaugeRaf2) cancelAnimationFrame(gaugeRaf2);
  chartObserver?.disconnect();
});

/** 首次主机数据尚未返回（且未报错）时展示毛玻璃微光骨架，避免闪现「不可用 / 未连接」。 */
const isInitialLoading = computed(() => !hostState.host && !hostState.error);

const timeText = computed(() =>
  now.value.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false }),
);
/** 与菜单栏使用同一日期格式（「11月30日 周一」），同屏不出现两种星期写法。 */
const dateText = computed(() => formatMenuBarDate(now.value));

const platform = computed(() => hostState.host?.platform ?? null);
const hostLine = computed(() => {
  const info = platform.value;
  if (!info) return "等待真实主机数据";
  const os = info.osName || info.name;
  return `${os} · Tier ${info.tier} · ${info.arch}`;
});

// Activity 风格同心圆环：外圈 CPU（绿），内圈内存（蓝）。
const RING_STROKE = 10;
const cpuRingR = 40;
const memRingR = 28;
const cpuCirc = 2 * Math.PI * cpuRingR;
const memCirc = 2 * Math.PI * memRingR;

const memoryPercent = computed(() => {
  const memory = hostState.host?.memory;
  if (!memory || memory.totalBytes <= 0) return null;
  const used = ((memory.totalBytes - memory.availableBytes) / memory.totalBytes) * 100;
  return Math.min(100, Math.max(0, used));
});

const cpuPercent = computed(() => {
  const cpu = hostState.host?.cpu;
  if (!cpu || !cpu.available || !Number.isFinite(cpu.usedPercent)) return null;
  return Math.min(100, Math.max(0, cpu.usedPercent));
});

const ramDash = computed(() => (gaugesReady.value ? ((memoryPercent.value ?? 0) / 100) * memCirc : 0));
const cpuDash = computed(() => (gaugesReady.value ? ((cpuPercent.value ?? 0) / 100) * cpuCirc : 0));
const storageBarWidth = computed(() => (gaugesReady.value ? storageUsedPercent.value : 0));

const docker = computed(() => hostState.host?.docker ?? null);
const dockerRunning = computed(() => docker.value?.containersRunning ?? 0);
const dockerStopped = computed(() => docker.value?.containersStopped ?? 0);
const dockerAbnormal = computed(() => docker.value?.containersAbnormal ?? 0);

const primaryDisk = computed(() => {
  const disks = hostState.host?.disks ?? [];
  if (!disks.length) return null;
  return [...disks].sort((a, b) => b.totalBytes - a.totalBytes)[0];
});
const storageUsedPercent = computed(() => {
  const disk = primaryDisk.value;
  return disk ? Math.min(100, Math.max(0, disk.usedPercent)) : 0;
});

const network = computed(() => hostState.host?.network ?? null);
const networkAvailable = computed(() => Boolean(network.value?.available));
const networkOnline = computed(() => {
  if (!networkAvailable.value) return false;
  return network.value?.status !== "down";
});
const networkInterface = computed(() => network.value?.interface?.trim() || "");
const networkIp = computed(() => network.value?.ip?.trim() || "");
/** 标题右侧状态胶囊：只放网卡名 / 状态，IP 单独作为副标题行。 */
const networkBadgeText = computed(() => {
  if (!hostState.host) return hostState.error ? "离线" : "连接中";
  if (!networkAvailable.value) return "未采集";
  if (!networkOnline.value) return "已断开";
  return networkInterface.value || "在线";
});
const networkCaption = computed(() => {
  if (!networkAvailable.value) return "";
  if (!networkOnline.value) return networkInterface.value ? `${networkInterface.value} 未连接` : "网络未连接";
  return networkIp.value ? `IP ${networkIp.value}` : "未分配 IP 地址";
});

const rxRate = computed(() =>
  networkAvailable.value ? splitBytesPerSec(network.value?.rxBytesPerSec ?? 0) : { value: "—", unit: "" },
);
const txRate = computed(() =>
  networkAvailable.value ? splitBytesPerSec(network.value?.txBytesPerSec ?? 0) : { value: "—", unit: "" },
);
/** 有真实采样才画图；否则显示文字占位，而不是一条空平线。 */
const networkCollected = computed(() => networkOnline.value && hostState.networkHistory.length > 0);
const networkPeakText = computed(() => {
  const peak = Math.max(0, ...hostState.networkHistory.map((item) => Math.max(item.rx, item.tx)));
  return peak > 0 ? `峰值 ${formatBytesPerSec(peak)}` : "";
});

// 单调三次样条实时流量图（Fritsch-Carlson Monotone Cubic Hermite）：
// 严格从左向右单调递增，绝不产生回折斜线、绝不冲出上下边界或跌破零基线。
// 宽高都跟随容器实测像素（sparkW / sparkH），矮屏下图表变矮也不会被裁切。
// 图表位于卡片内边距以内：曲线从内容左边缘起笔（与「下载」标签对齐），右侧和零基线下方按末端光晕半径留白，
// 顶部 18px 留给「峰值」文案（14px 行高 + 4px 间距）。
/** 末端圆点（白色实心 + 彩色描边）与外圈光晕的半径；右侧留白、零基线下方留白和圆点合并阈值都按下载光晕（最大）推算。 */
const SPARK_DOT_R = { rx: 3.2, tx: 2.8 };
const SPARK_HALO_R = { rx: 6.5, tx: 5.5 };
const SPARK_PAD_L = 0;
/** 右侧留白（8px）：最大光晕半径再加 1.5px，末端光晕完整画在图表框内。 */
const SPARK_PAD_R = SPARK_HALO_R.rx + 1.5;
const SPARK_TOP = 18;
/** 零基线下方的留白（7px）：最大光晕半径再加 0.5px，末端圆点落在零值时，圆点和光晕也完整画在图表框内。 */
const SPARK_BOTTOM = SPARK_HALO_R.rx + 0.5;
/** 零基线 y 坐标：由 networkSpark 在每次计算前按 sparkH 更新。 */
let SPARK_BASE = sparkH.value - SPARK_BOTTOM;
/** 纵轴下限 1 KB/s：几百 B/s 的底噪不会被放大成满幅波浪，0.6-1.7 KB/s 的日常流量也能撑开图表。 */
const SPARK_MIN_SPAN = 1024;
/** 纵轴顶部余量：窗口最大值落在绘图区约 85% 的高度（1 / 1.18）。 */
const SPARK_HEADROOM = 1.18;
/** 两个末端圆点的圆心距小于此值（6px，比下载光晕半径小 0.5px）时，上传终点已落在下载圆点的光晕里，只画下载圆点。 */
const SPARK_DOT_MERGE = SPARK_HALO_R.rx - 0.5;

type SparkPoint = { x: number; y: number };
type SparkShape = { line: string; area: string; dot: SparkPoint | null; active: boolean };

function clampY(y: number): number {
  return Math.min(SPARK_BASE, Math.max(SPARK_TOP, y));
}

function sparkY(value: number, peak: number): number {
  const ratio = Math.min(1, Math.max(0, value / peak));
  return clampY(SPARK_BASE - ratio * (SPARK_BASE - SPARK_TOP));
}

/** Fritsch-Carlson 单调保形三次贝塞尔曲线：柔和顺滑且严格不超调。 */
function monotoneCubicPath(points: SparkPoint[]): string {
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
    const cp1y = clampY(p0.y + tangents[i] * seg);
    const cp2x = p1.x - seg;
    const cp2y = clampY(p1.y - tangents[i + 1] * seg);
    d += ` C ${cp1x.toFixed(2)} ${cp1y.toFixed(2)}, ${cp2x.toFixed(2)} ${cp2y.toFixed(2)}, ${p1.x.toFixed(2)} ${p1.y.toFixed(2)}`;
  }
  return d;
}

function buildSparkShape(values: number[], peak: number, maxSlots: number, width: number): SparkShape {
  const rightX = width - SPARK_PAD_R;
  const flatLine = `M ${SPARK_PAD_L} ${SPARK_BASE} L ${rightX} ${SPARK_BASE}`;
  const count = values.length;
  if (count === 0) {
    return { line: flatLine, area: "", dot: null, active: false };
  }
  if (count === 1) {
    // 只有一个采样点：只画右端圆点，不画贯穿全宽的平线，避免伪造出一段「稳定历史」。
    const y = sparkY(values[0], peak);
    return { line: "", area: "", dot: { x: rightX, y }, active: values[0] > 0 };
  }
  const slots = Math.max(2, maxSlots);
  const stepX = (rightX - SPARK_PAD_L) / (slots - 1);
  const points: SparkPoint[] = values.map((value, idx) => ({
    x: Number((rightX - (count - 1 - idx) * stepX).toFixed(2)),
    y: Number(sparkY(value, peak).toFixed(2)),
  }));
  const line = monotoneCubicPath(points);
  const firstX = points[0].x.toFixed(2);
  const last = points[points.length - 1];
  const area = `${line} L ${last.x.toFixed(2)} ${SPARK_BASE} L ${firstX} ${SPARK_BASE} Z`;
  const hasSignal = values.some((v) => v > 0);
  return { line, area, dot: { x: last.x, y: last.y }, active: hasSignal };
}

const networkSpark = computed(() => {
  const history = hostState.networkHistory;
  const rxVals = history.map((item) => item.rx);
  const txVals = history.map((item) => item.tx);
  const maxVal = Math.max(0, ...rxVals, ...txVals);
  // 零基线纵轴，下载与上传共用同一刻度：窗口最大值约到绘图区 85% 高度，波形舒展又不贴顶、不碰「峰值」文案
  const peak = Math.max(SPARK_MIN_SPAN, maxVal * SPARK_HEADROOM);
  const slots = hostState.networkHistoryLimit;
  const width = sparkW.value;
  SPARK_BASE = sparkH.value - SPARK_BOTTOM;
  return {
    rx: buildSparkShape(rxVals, peak, slots, width),
    tx: buildSparkShape(txVals, peak, slots, width),
    base: SPARK_BASE,
    right: width - SPARK_PAD_R,
  };
});

/**
 * 上传末端圆点是否单独画出：两条曲线的终点几乎重合时只画下载圆点（画在最上层），
 * 上传曲线照常画到自己的终点并收进这个圆点的光晕，不会出现两个圆点和光晕糊成一团。
 */
const networkTxDot = computed(() => {
  const { rx, tx } = networkSpark.value;
  if (!tx.dot || !tx.active) return false;
  if (!rx.dot || !rx.active) return true;
  return Math.abs(rx.dot.y - tx.dot.y) >= SPARK_DOT_MERGE;
});
</script>

<template>
  <div class="widget-column" :class="{ 'is-loading': isInitialLoading }">
    <section class="widget-card clock-widget">
      <div class="clock-widget__date">{{ dateText }}</div>
      <div class="clock-widget__time">{{ timeText }}</div>
      <div v-if="isInitialLoading" class="clock-widget__host" aria-hidden="true">
        <span class="widget-skel widget-skel--host" />
      </div>
      <div v-else class="clock-widget__host widget-reveal">{{ hostLine }}</div>
    </section>

    <section class="widget-card system-widget">
      <div class="widget-head">
        <span class="widget-head__title"><Cpu class="widget-head__glyph widget-head__glyph--green" :size="14" />系统状态</span>
      </div>
      <div class="activity">
        <svg class="activity__rings" :class="{ 'is-loading': isInitialLoading }" viewBox="0 0 100 100" aria-hidden="true">
          <circle class="ring-svg__track ring-svg__track--green" cx="50" cy="50" :r="cpuRingR" :stroke-width="RING_STROKE" />
          <circle
            class="ring-svg__fill ring-svg__fill--green"
            :class="{ 'is-hidden': cpuDash <= 0 }"
            cx="50"
            cy="50"
            :r="cpuRingR"
            :stroke-width="RING_STROKE"
            :stroke-dasharray="cpuCirc"
            :stroke-dashoffset="cpuCirc - cpuDash"
          />
          <circle class="ring-svg__track ring-svg__track--blue" cx="50" cy="50" :r="memRingR" :stroke-width="RING_STROKE" />
          <circle
            class="ring-svg__fill ring-svg__fill--blue"
            :class="{ 'is-hidden': ramDash <= 0 }"
            cx="50"
            cy="50"
            :r="memRingR"
            :stroke-width="RING_STROKE"
            :stroke-dasharray="memCirc"
            :stroke-dashoffset="memCirc - ramDash"
          />
        </svg>
        <dl class="activity__legend">
          <div class="activity__row activity__row--green">
            <dt>CPU</dt>
            <dd v-if="isInitialLoading" aria-hidden="true"><span class="widget-skel widget-skel--metric" /></dd>
            <dd v-else class="widget-reveal" :class="{ 'is-empty': cpuPercent === null }">
              {{ cpuPercent === null ? "不可用" : formatPercent(cpuPercent) }}
            </dd>
          </div>
          <div class="activity__row activity__row--blue">
            <dt>内存</dt>
            <dd v-if="isInitialLoading" aria-hidden="true"><span class="widget-skel widget-skel--metric" /></dd>
            <dd v-else class="widget-reveal" :class="{ 'is-empty': memoryPercent === null }">
              {{ memoryPercent === null ? "不可用" : formatPercent(memoryPercent) }}
            </dd>
          </div>
        </dl>
      </div>

      <div class="docker-summary">
        <div class="docker-summary__head">
          <span>Docker</span>
          <span v-if="isInitialLoading" class="widget-skel widget-skel--pill" aria-hidden="true" />
          <span v-else class="docker-summary__ver widget-reveal" :class="{ 'is-offline': !docker?.available }">
            {{ docker?.available ? (docker.version ? `v${docker.version}` : "在线") : "未连接" }}
          </span>
        </div>
        <div v-if="isInitialLoading" class="docker-stats" aria-hidden="true">
          <span class="docker-stat docker-stat--skel"><span class="widget-skel widget-skel--stat" /></span>
          <span class="docker-stat docker-stat--skel"><span class="widget-skel widget-skel--stat" /></span>
          <span class="docker-stat docker-stat--skel"><span class="widget-skel widget-skel--stat" /></span>
        </div>
        <div v-else-if="docker?.available" class="docker-stats widget-reveal">
          <span class="docker-stat docker-stat--ok"><i /><strong>{{ dockerRunning }}</strong><span>运行</span></span>
          <span class="docker-stat docker-stat--stopped"><i /><strong>{{ dockerStopped }}</strong><span>停止</span></span>
          <span class="docker-stat docker-stat--error" :class="{ 'is-zero': dockerAbnormal === 0 }">
            <i /><strong>{{ dockerAbnormal }}</strong><span>异常</span>
          </span>
        </div>
        <div v-else class="docker-summary__empty widget-reveal">Docker 守护进程不可用</div>
      </div>
    </section>

    <section class="widget-card storage-widget">
      <div class="widget-head">
        <span class="widget-head__title"><HardDrive class="widget-head__glyph widget-head__glyph--gray" :size="14" />存储</span>
        <span v-if="isInitialLoading" class="widget-skel widget-skel--pill" aria-hidden="true" />
        <span
          v-else-if="primaryDisk"
          class="widget-tag widget-reveal"
          :class="storageUsedPercent >= 85 ? 'widget-tag--warning' : 'widget-tag--ok'"
        >{{ storageUsedPercent >= 85 ? "空间紧张" : "正常" }}</span>
      </div>
      <template v-if="isInitialLoading">
        <div class="storage-widget__headline" aria-hidden="true">
          <span class="widget-skel widget-skel--headline" />
        </div>
        <div class="widget-progress widget-progress--loading" aria-hidden="true">
          <i class="widget-progress__shimmer" />
        </div>
        <div class="storage-widget__caption" aria-hidden="true">
          <span class="widget-skel widget-skel--caption" />
        </div>
      </template>
      <template v-else-if="primaryDisk">
        <div class="storage-widget__headline widget-reveal">
          <strong>{{ formatBytes(primaryDisk.freeBytes) }}</strong>
          <span>可用</span>
        </div>
        <div class="widget-progress" :class="{ 'is-warning': storageUsedPercent >= 85 }">
          <i :style="{ width: `${storageBarWidth}%` }" />
        </div>
        <div class="storage-widget__caption widget-reveal" :title="primaryDisk.path">
          已用 {{ formatPercent(storageUsedPercent, 1) }} · 共 {{ formatBytes(primaryDisk.totalBytes) }}
        </div>
      </template>
      <div v-else class="widget-empty widget-reveal">尚未读取到磁盘信息</div>
    </section>

    <section class="widget-card network-widget">
      <div class="widget-head">
        <span class="widget-head__title"><Wifi class="widget-head__glyph widget-head__glyph--blue" :size="14" />网络</span>
        <span
          class="network-widget__link"
          :class="{ 'is-online': networkOnline, 'is-offline': networkAvailable && !networkOnline, 'is-connecting': isInitialLoading }"
          :title="networkBadgeText"
        >
          <i /><b>{{ networkBadgeText }}</b>
        </span>
      </div>
      <div v-if="isInitialLoading" class="network-widget__caption" aria-hidden="true">
        <span class="widget-skel widget-skel--caption" />
      </div>
      <div v-else-if="networkCaption" class="network-widget__caption widget-reveal" :title="networkCaption">{{ networkCaption }}</div>

      <div class="network-widget__readouts">
        <div class="net-readout net-readout--rx" title="实时下载速率">
          <span class="net-readout__label"><ArrowDown :size="11" :stroke-width="2.6" />下载</span>
          <span v-if="isInitialLoading" class="net-readout__value" aria-hidden="true"><span class="widget-skel widget-skel--net" /></span>
          <span v-else class="net-readout__value widget-reveal"><strong>{{ rxRate.value }}</strong><small>{{ rxRate.unit }}</small></span>
        </div>
        <div class="net-readout net-readout--tx" title="实时上传速率">
          <span class="net-readout__label"><ArrowUp :size="11" :stroke-width="2.6" />上传</span>
          <span v-if="isInitialLoading" class="net-readout__value" aria-hidden="true"><span class="widget-skel widget-skel--net" /></span>
          <span v-else class="net-readout__value widget-reveal"><strong>{{ txRate.value }}</strong><small>{{ txRate.unit }}</small></span>
        </div>
      </div>

      <div ref="chartRef" class="sparkline network-chart" :class="{ 'is-idle': !networkSpark.rx.active && !networkSpark.tx.active }">
        <template v-if="networkCollected">
          <span v-if="networkPeakText" class="network-chart__peak">{{ networkPeakText }}</span>
          <svg :viewBox="`0 0 ${sparkW} ${sparkH}`" :width="sparkW" :height="sparkH" aria-hidden="true">
            <defs>
              <linearGradient id="net-rx-fill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="var(--blue)" stop-opacity="0.36" />
                <stop offset="85%" stop-color="var(--blue)" stop-opacity="0" />
              </linearGradient>
              <linearGradient id="net-tx-fill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="var(--green)" stop-opacity="0.24" />
                <stop offset="85%" stop-color="var(--green)" stop-opacity="0" />
              </linearGradient>
            </defs>
            <line class="grid-line grid-line--base" :x1="SPARK_PAD_L" :x2="networkSpark.right" :y1="networkSpark.base" :y2="networkSpark.base" />
            <path v-if="networkSpark.rx.area && networkSpark.rx.active" class="spark-area spark-area--rx" :d="networkSpark.rx.area" />
            <path v-if="networkSpark.tx.area && networkSpark.tx.active" class="spark-area spark-area--tx" :d="networkSpark.tx.area" />
            <path v-if="networkSpark.rx.line" class="spark-line spark-line--rx" :d="networkSpark.rx.line" />
            <path v-if="networkSpark.tx.line" class="spark-line spark-line--tx" :d="networkSpark.tx.line" />
            <g v-if="networkSpark.tx.dot && networkTxDot">
              <circle class="spark-dot__halo spark-dot__halo--tx" :cx="networkSpark.tx.dot.x" :cy="networkSpark.tx.dot.y" :r="SPARK_HALO_R.tx" />
              <circle class="spark-dot spark-dot--tx" :cx="networkSpark.tx.dot.x" :cy="networkSpark.tx.dot.y" :r="SPARK_DOT_R.tx" />
            </g>
            <g v-if="networkSpark.rx.dot && networkSpark.rx.active">
              <circle class="spark-dot__halo" :cx="networkSpark.rx.dot.x" :cy="networkSpark.rx.dot.y" :r="SPARK_HALO_R.rx" />
              <circle class="spark-dot" :cx="networkSpark.rx.dot.x" :cy="networkSpark.rx.dot.y" :r="SPARK_DOT_R.rx" />
            </g>
          </svg>
        </template>
        <div v-else-if="isInitialLoading" class="network-chart__skel" aria-hidden="true">
          <span class="network-chart__wave" />
        </div>
        <div v-else class="network-chart__placeholder widget-reveal">
          {{ networkAvailable && !networkOnline ? "网卡已断开，暂无流量" : "暂未采集网络数据" }}
        </div>
      </div>
    </section>
  </div>
</template>
