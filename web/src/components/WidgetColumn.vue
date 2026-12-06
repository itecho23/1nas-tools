<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId } from "vue";
import { ArrowDown, ArrowUp, Cpu, HardDrive, Wifi } from "lucide-vue-next";
import { hostState } from "@/stores/host";
import { formatBytes, formatBytesPerSec, formatMenuBarDate, formatPercent, splitBytesPerSec } from "@/utils/format";

const gid = useId();

const now = ref(new Date());
let timer: ReturnType<typeof setInterval> | undefined;
/** 首帧绘制后再开启圆环与进度条的目标值，让首次加载和返回桌面都有平滑生长动画。 */
const gaugesReady = ref(false);
let gaugeRaf1 = 0;
let gaugeRaf2 = 0;
/** 网络图表按实际像素宽度绘制，圆点与线宽不会被拉伸变形。 */
const chartRef = ref<HTMLElement | null>(null);
const sparkW = ref(238);
const sparkH = ref(92);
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

// Activity 风格同心圆环：外圈 CPU（绿 / 高负载转橙红），内圈内存（蓝 / 高占用转橙）。
const RING_STROKE = 9.5;
const cpuRingR = 40;
const memRingR = 27.5;
const cpuCirc = 2 * Math.PI * cpuRingR;
const memCirc = 2 * Math.PI * memRingR;

const memoryPercent = computed(() => {
  const memory = hostState.host?.memory;
  if (!memory || memory.totalBytes <= 0) return null;
  const used = ((memory.totalBytes - memory.availableBytes) / memory.totalBytes) * 100;
  return Math.min(100, Math.max(0, used));
});

const memoryCompact = computed(() => {
  const memory = hostState.host?.memory;
  if (!memory || memory.totalBytes <= 0) return "";
  const used = Math.max(0, memory.totalBytes - memory.availableBytes);
  return `${formatCompactBytes(used)}/${formatCompactBytes(memory.totalBytes)}`;
});

const cpuPercent = computed(() => {
  const cpu = hostState.host?.cpu;
  if (!cpu || !cpu.available || !Number.isFinite(cpu.usedPercent)) return null;
  return Math.min(100, Math.max(0, cpu.usedPercent));
});

const cpuCores = computed(() => {
  const cores = hostState.host?.cpu?.cores;
  return typeof cores === "number" && cores > 0 ? cores : 0;
});

const cpuHot = computed(() => (cpuPercent.value ?? 0) >= 85);
const memHot = computed(() => (memoryPercent.value ?? 0) >= 88);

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
const storageUsedBytes = computed(() => {
  const disk = primaryDisk.value;
  if (!disk) return 0;
  return Math.max(0, disk.totalBytes - disk.freeBytes);
});
const storageLevel = computed<"ok" | "warn" | "danger">(() => {
  const pct = storageUsedPercent.value;
  if (pct >= 90) return "danger";
  if (pct >= 80) return "warn";
  return "ok";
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
const networkTotals = computed(() => {
  const net = network.value;
  if (!net || !net.available) return "";
  const rx = Number.isFinite(net.rxBytes) && net.rxBytes > 0 ? net.rxBytes : 0;
  const tx = Number.isFinite(net.txBytes) && net.txBytes > 0 ? net.txBytes : 0;
  if (rx === 0 && tx === 0) return "";
  return `↓${formatCompactBytes(rx)} ↑${formatCompactBytes(tx)}`;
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

/** 紧凑字节格式化（小组件行内标注用，如 1.4G / 512M），避免撑宽列宽。 */
function formatCompactBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0B";
  const units = ["B", "K", "M", "G", "T"];
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return `${value >= 10 || idx === 0 ? value.toFixed(0) : value.toFixed(1)}${units[idx]}`;
}

// 单调三次样条实时流量图（Fritsch-Carlson Monotone Cubic Hermite）：
// 严格从左向右单调递增，绝不产生回折斜线、绝不冲出上下边界或跌破零基线。
// 宽高都跟随容器实测像素（sparkW / sparkH），矮屏下图表变矮也不会被裁切。
const SPARK_DOT_R = { rx: 3.1, tx: 2.6 };
const SPARK_HALO_R = { rx: 6.5, tx: 5.4 };
const SPARK_PAD_L = 8;
const SPARK_PAD_R = SPARK_HALO_R.rx + 4;
const SPARK_TOP = 20;
const SPARK_BOTTOM = SPARK_HALO_R.rx + 2;
let SPARK_BASE = sparkH.value - SPARK_BOTTOM;
const SPARK_MIN_SPAN = 1024;
const SPARK_HEADROOM = 1.18;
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
  const peak = Math.max(SPARK_MIN_SPAN, maxVal * SPARK_HEADROOM);
  const slots = hostState.networkHistoryLimit;
  const width = sparkW.value;
  SPARK_BASE = sparkH.value - SPARK_BOTTOM;
  const mid = Number(((SPARK_BASE + SPARK_TOP) / 2).toFixed(1));
  return {
    rx: buildSparkShape(rxVals, peak, slots, width),
    tx: buildSparkShape(txVals, peak, slots, width),
    base: SPARK_BASE,
    mid,
    right: width - SPARK_PAD_R,
  };
});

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
        <span class="widget-head__title">
          <span class="widget-head__icon widget-head__icon--green" aria-hidden="true">
            <Cpu :size="12.5" :stroke-width="2.2" />
          </span>
          系统状态
        </span>
        <span v-if="!isInitialLoading && cpuCores" class="widget-pill widget-reveal">{{ cpuCores }} 核</span>
      </div>

      <div class="activity">
        <div class="activity__dial">
          <svg class="activity__rings" :class="{ 'is-loading': isInitialLoading }" viewBox="0 0 100 100" aria-hidden="true">
            <defs>
              <linearGradient :id="`${gid}-ring-cpu`" x1="0%" y1="0%" x2="100%" y2="100%">
                <stop offset="0%" stop-color="var(--green)" />
                <stop offset="100%" stop-color="var(--success-text)" />
              </linearGradient>
              <linearGradient :id="`${gid}-ring-cpu-hot`" x1="0%" y1="0%" x2="100%" y2="100%">
                <stop offset="0%" stop-color="var(--amber)" />
                <stop offset="100%" stop-color="var(--red)" />
              </linearGradient>
              <linearGradient :id="`${gid}-ring-mem`" x1="0%" y1="0%" x2="100%" y2="100%">
                <stop offset="0%" stop-color="var(--teal)" />
                <stop offset="100%" stop-color="var(--blue)" />
              </linearGradient>
              <linearGradient :id="`${gid}-ring-mem-hot`" x1="0%" y1="0%" x2="100%" y2="100%">
                <stop offset="0%" stop-color="var(--warning-text)" />
                <stop offset="100%" stop-color="var(--amber)" />
              </linearGradient>
            </defs>
            <circle class="ring-svg__track ring-svg__track--green" cx="50" cy="50" :r="cpuRingR" :stroke-width="RING_STROKE" />
            <circle
              class="ring-svg__fill ring-svg__fill--green"
              :class="{ 'is-hidden': cpuDash <= 0, 'is-hot': cpuHot }"
              cx="50"
              cy="50"
              :r="cpuRingR"
              :stroke-width="RING_STROKE"
              :stroke="cpuHot ? `url(#${gid}-ring-cpu-hot)` : `url(#${gid}-ring-cpu)`"
              :stroke-dasharray="cpuCirc"
              :stroke-dashoffset="cpuCirc - cpuDash"
            />
            <circle class="ring-svg__track ring-svg__track--blue" cx="50" cy="50" :r="memRingR" :stroke-width="RING_STROKE" />
            <circle
              class="ring-svg__fill ring-svg__fill--blue"
              :class="{ 'is-hidden': ramDash <= 0, 'is-hot': memHot }"
              cx="50"
              cy="50"
              :r="memRingR"
              :stroke-width="RING_STROKE"
              :stroke="memHot ? `url(#${gid}-ring-mem-hot)` : `url(#${gid}-ring-mem)`"
              :stroke-dasharray="memCirc"
              :stroke-dashoffset="memCirc - ramDash"
            />
          </svg>
          <span v-if="!isInitialLoading && cpuCores" class="activity__center widget-reveal" aria-hidden="true">
            <b>{{ cpuCores }}</b><small>C</small>
          </span>
        </div>

        <dl class="activity__legend">
          <div class="activity__row activity__row--green" :class="{ 'is-hot': cpuHot }">
            <dt><i class="activity__dot" />CPU</dt>
            <dd v-if="isInitialLoading" aria-hidden="true"><span class="widget-skel widget-skel--metric" /></dd>
            <dd v-else class="widget-reveal" :class="{ 'is-empty': cpuPercent === null }">
              {{ cpuPercent === null ? "不可用" : formatPercent(cpuPercent) }}
            </dd>
          </div>
          <div class="activity__row activity__row--blue" :class="{ 'is-hot': memHot }">
            <dt>
              <i class="activity__dot" />内存
              <em v-if="!isInitialLoading && memoryCompact" class="activity__sub">{{ memoryCompact }}</em>
            </dt>
            <dd v-if="isInitialLoading" aria-hidden="true"><span class="widget-skel widget-skel--metric" /></dd>
            <dd v-else class="widget-reveal" :class="{ 'is-empty': memoryPercent === null }">
              {{ memoryPercent === null ? "不可用" : formatPercent(memoryPercent) }}
            </dd>
          </div>
        </dl>
      </div>

      <div class="docker-summary">
        <div class="docker-summary__head">
          <span class="docker-summary__label">
            <i class="docker-summary__dot" :class="{ 'is-online': docker?.available, 'is-loading': isInitialLoading }" />
            Docker
          </span>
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
          <span class="docker-stat docker-stat--ok" :class="{ 'is-active': dockerRunning > 0 }">
            <i /><strong>{{ dockerRunning }}</strong><span>运行</span>
          </span>
          <span class="docker-stat docker-stat--stopped">
            <i /><strong>{{ dockerStopped }}</strong><span>停止</span>
          </span>
          <span class="docker-stat docker-stat--error" :class="{ 'is-zero': dockerAbnormal === 0, 'is-alert': dockerAbnormal > 0 }">
            <i /><strong>{{ dockerAbnormal }}</strong><span>异常</span>
          </span>
        </div>
        <div v-else class="docker-summary__empty widget-reveal">Docker 守护进程不可用</div>
      </div>
    </section>

    <section class="widget-card storage-widget" :class="`storage-widget--${storageLevel}`">
      <div class="widget-head">
        <span class="widget-head__title">
          <span class="widget-head__icon widget-head__icon--teal" aria-hidden="true">
            <HardDrive :size="12.5" :stroke-width="2.2" />
          </span>
          存储
        </span>
        <span v-if="isInitialLoading" class="widget-skel widget-skel--pill" aria-hidden="true" />
        <span
          v-else-if="primaryDisk"
          class="widget-tag widget-reveal"
          :class="storageLevel === 'ok' ? 'widget-tag--ok' : storageLevel === 'warn' ? 'widget-tag--warning' : 'widget-tag--danger'"
        >{{ storageLevel === "ok" ? "正常" : storageLevel === "warn" ? "偏高" : "空间紧张" }}</span>
      </div>
      <template v-if="isInitialLoading">
        <div class="storage-widget__headline" aria-hidden="true">
          <span class="widget-skel widget-skel--headline" />
          <span class="widget-skel widget-skel--pct" />
        </div>
        <div class="widget-progress widget-progress--loading" aria-hidden="true">
          <i class="widget-progress__shimmer" />
        </div>
        <div class="storage-widget__foot" aria-hidden="true">
          <span class="widget-skel widget-skel--caption" />
        </div>
      </template>
      <template v-else-if="primaryDisk">
        <div class="storage-widget__headline widget-reveal">
          <div class="storage-widget__free">
            <strong>{{ formatBytes(primaryDisk.freeBytes) }}</strong>
            <span>可用</span>
          </div>
          <span class="storage-widget__pct" :class="`is-${storageLevel}`">{{ formatPercent(storageUsedPercent, 0) }}</span>
        </div>
        <div class="widget-progress" :class="`is-${storageLevel}`">
          <i :style="{ width: `${storageBarWidth}%` }" />
        </div>
        <div class="storage-widget__foot widget-reveal" :title="primaryDisk.path">
          <span>已用 {{ formatBytes(storageUsedBytes) }} / {{ formatBytes(primaryDisk.totalBytes) }}</span>
          <code class="storage-widget__mount">{{ primaryDisk.path }}</code>
        </div>
      </template>
      <div v-else class="widget-empty widget-reveal">尚未读取到磁盘信息</div>
    </section>

    <section class="widget-card network-widget">
      <div class="widget-head">
        <span class="widget-head__title">
          <span class="widget-head__icon widget-head__icon--blue" aria-hidden="true">
            <Wifi :size="12.5" :stroke-width="2.2" />
          </span>
          网络
        </span>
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
      <div v-else-if="networkCaption || networkTotals" class="network-widget__meta widget-reveal">
        <span class="network-widget__caption" :title="networkCaption">{{ networkCaption }}</span>
        <span v-if="networkTotals" class="network-widget__totals" title="开机累计收发流量">{{ networkTotals }}</span>
      </div>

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
              <linearGradient :id="`${gid}-net-rx`" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="var(--blue)" stop-opacity="0.34" />
                <stop offset="65%" stop-color="var(--teal)" stop-opacity="0.1" />
                <stop offset="100%" stop-color="var(--blue)" stop-opacity="0" />
              </linearGradient>
              <linearGradient :id="`${gid}-net-tx`" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="var(--green)" stop-opacity="0.26" />
                <stop offset="100%" stop-color="var(--green)" stop-opacity="0" />
              </linearGradient>
            </defs>
            <line class="grid-line grid-line--mid" :x1="SPARK_PAD_L" :x2="networkSpark.right" :y1="networkSpark.mid" :y2="networkSpark.mid" />
            <line class="grid-line grid-line--base" :x1="SPARK_PAD_L" :x2="networkSpark.right" :y1="networkSpark.base" :y2="networkSpark.base" />
            <path v-if="networkSpark.rx.area && networkSpark.rx.active" class="spark-area spark-area--rx" :fill="`url(#${gid}-net-rx)`" :d="networkSpark.rx.area" />
            <path v-if="networkSpark.tx.area && networkSpark.tx.active" class="spark-area spark-area--tx" :fill="`url(#${gid}-net-tx)`" :d="networkSpark.tx.area" />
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
