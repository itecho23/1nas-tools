<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { useRouter } from "vue-router";
import { NDrawer, useMessage } from "naive-ui";
import { AlertCircle, LayoutGrid, Lock, LogIn, RefreshCw, Search } from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import WidgetColumn from "@/components/WidgetColumn.vue";
import type { InstanceDetail } from "@/api/client";
import { isExternalInstance, resolveInstanceWebTarget, shouldShowOnDesktop } from "@/lib/externalInstances";
import { authState } from "@/stores/auth";
import { catalogState, refreshCatalog } from "@/stores/catalog";
import { hostState, refreshHostData, resetHostState } from "@/stores/host";

interface SystemTile {
  id: string;
  name: string;
  meta: string;
  to: string;
  /** 改名前的旧称等搜索别名（Spotlight 仍能用「应用商城 / 我的应用 / 文件」找到）。 */
  keywords?: string;
}

/** 桌面瓦片的统一形态：已部署实例与系统入口合并成同一套布局。 */
interface DesktopTile {
  key: string;
  kind: "instance" | "system";
  name: string;
  meta: string;
  status: string;
  /** iOS 约定：运行中不加标记；部署中橙点、失败红点；停止类图标降低不透明度。 */
  tone: "running" | "warning" | "failed" | "muted" | "system";
  appId: string;
  instanceId?: string;
  iconSrc?: string;
  iconColor?: string;
  custom?: boolean;
  external?: boolean;
  useCatalogIcon?: boolean;
  to?: string;
  keywords?: string;
  instance?: InstanceDetail;
}

const router = useRouter();
const message = useMessage();
const query = ref("");
const searchRef = ref<HTMLInputElement | null>(null);
const widgetsOpen = ref(false);
/** 与 responsive.css 的 899px 断点一致：窄屏隐藏左侧小组件列，改由抽屉入口打开。 */
const narrowQuery = window.matchMedia("(max-width: 899px)");
const isNarrow = ref(narrowQuery.matches);
function syncNarrow(event: MediaQueryListEvent) {
  isNarrow.value = event.matches;
  void nextTick(() => measureStage());
}

const systemTiles = computed<SystemTile[]>(() => [
  {
    id: "app-store",
    name: "App Store",
    meta: catalogState.error ? "目录读取失败" : `${catalogState.count} 个应用`,
    to: "/store",
    keywords: "应用商城 商店",
  },
  {
    id: "my-apps",
    name: "启动台",
    meta: `${hostState.instances.filter((item) => !item.external?.hidden).length} 个实例`,
    to: "/apps",
    keywords: "我的应用 实例 外部容器 docker",
  },
  { id: "files", name: "访达", meta: "浏览与上传", to: "/files", keywords: "文件 finder" },
  { id: "backup", name: "备份", meta: "配置备份", to: "/backups" },
  { id: "settings", name: "设置", meta: "系统与存储", to: "/settings" },
]);

const keyword = computed(() => query.value.trim().toLowerCase());

function instanceTone(instance: InstanceDetail): DesktopTile["tone"] {
  if (instance.status === "failed") return "failed";
  if (instance.status === "deploying") return "warning";
  if (instance.status === "stopped" || instance.status === "uninstalled" || instance.status === "pending") return "muted";
  return "running";
}

function toInstanceTile(instance: InstanceDetail): DesktopTile {
  const custom = isCustomInstance(instance);
  const external = isExternalInstance(instance);
  return {
    key: `instance-${instance.id}`,
    kind: "instance",
    name: instance.name,
    meta: instanceMeta(instance),
    status: instance.status,
    tone: instanceTone(instance),
    appId: instance.appId,
    instanceId: instance.id,
    instance,
    iconSrc: custom || external ? instance.iconUrl || "" : "",
    iconColor: instance.custom?.iconColor || instance.external?.iconColor || "",
    custom,
    external,
    useCatalogIcon: !external || Boolean(instance.iconUrl),
    keywords: external ? `${instance.external?.image ?? ""} ${instance.external?.composeProject ?? ""} 外部 docker` : undefined,
  };
}

/** 全部未隐藏实例（用于 Spotlight 搜索）。 */
const allInstanceTiles = computed<DesktopTile[]>(() =>
  hostState.instances.filter((instance) => !instance.external?.hidden).map(toInstanceTile),
);

/** 桌面主网格展示的实例：托管实例全部展示；外部容器按规则（有映射端口 / 自定义 URL / 手动开启桌面展示）展示。 */
const instanceTiles = computed<DesktopTile[]>(() =>
  hostState.instances
    .filter((instance) => !instance.external?.hidden && shouldShowOnDesktop(instance))
    .map(toInstanceTile),
);

const dockTiles = computed<DesktopTile[]>(() =>
  systemTiles.value.map((tile) => ({
    key: `system-${tile.id}`,
    kind: "system",
    name: tile.name,
    meta: tile.meta,
    status: "system",
    tone: "system",
    appId: tile.id,
    to: tile.to,
    keywords: tile.keywords,
  })),
);

function matchesKeyword(tile: DesktopTile, kw: string): boolean {
  return `${tile.name} ${tile.meta} ${tile.appId} ${tile.keywords ?? ""}`.toLowerCase().includes(kw);
}

/** 无关键字：网格只显示桌面实例；有关键字：全部未隐藏实例（含后台外部容器）与系统入口一起搜索。 */
const filteredTiles = computed(() => {
  const kw = keyword.value;
  if (!kw) return instanceTiles.value;
  return [...allInstanceTiles.value, ...dockTiles.value].filter((tile) => matchesKeyword(tile, kw));
});
const hasVisibleTiles = computed(() => filteredTiles.value.length > 0);
/** 首次读取实例列表期间展示轻量的毛玻璃图标骨架，避免桌面主区短暂留白。 */
const isInstancesLoading = computed(() => !keyword.value && hostState.instancesStatus === "idle");
const skeletonTileCount = computed(() => Math.min(6, Math.max(4, layout.cols)));
/**
 * 未搜索且网格为空时的提示类型：
 * - install：实例列表已成功读取且确实为空，引导前往 App Store；
 * - error / unsupported：读取失败或面板不支持实例接口，只给中性说明，不误导用户「没有应用」；
 * - null：首次读取尚未返回（idle），保持空白，避免空状态卡片闪现。
 */
const isSessionExpired = computed(
  () =>
    hostState.errorStatus === 401 ||
    hostState.errorCode === "E_UNAUTHORIZED" ||
    hostState.error.includes("未登录") ||
    hostState.error.includes("会话已过期"),
);

async function relogin() {
  authState.user = null;
  authState.csrfToken = "";
  resetHostState();
  await router.replace({ path: "/login" });
}

const emptyHint = computed<"install" | "error" | "unsupported" | null>(() => {
  if (keyword.value || instanceTiles.value.length > 0) return null;
  switch (hostState.instancesStatus) {
    case "ready": return "install";
    case "error": return hostState.error ? null : "error";
    case "unsupported": return "unsupported";
    default: return null;
  }
});

function isDockDimmed(tile: DesktopTile): boolean {
  return Boolean(keyword.value) && !matchesKeyword(tile, keyword.value);
}

function statusText(status: string): string {
  switch (status) {
    case "running": return "运行中";
    case "stopped": return "已停止";
    case "deploying": return "部署中";
    case "pending": return "等待部署";
    case "failed": return "失败";
    case "uninstalled": return "已卸载";
    default: return status || "未知";
  }
}

/** 自定义部署实例：图标走实例接口，并显示「自定义」标识。 */
function isCustomInstance(instance: InstanceDetail): boolean {
  return instance.source === "custom" || Boolean(instance.custom);
}

/** 瓦片副信息只保留一行极简内容：端口号优先，其次状态。 */
function instanceMeta(instance: InstanceDetail): string {
  const port = instance.ports?.[0];
  if (port && instance.status === "running") return `:${port.hostPort}`;
  return statusText(instance.status);
}

/** 悬停提示用的完整端口摘要。 */
function instancePortSummary(instance: InstanceDetail): string {
  const ports = instance.ports ?? [];
  if (!ports.length) return "无端口";
  return ports.map((port) => `${port.hostPort}/${port.protocol.replace(/6$/, "")}`).join(" · ");
}

function tileTitle(tile: DesktopTile): string {
  if (tile.kind === "system") return `${tile.name}\n${tile.meta}`;
  const instance = tile.instance;
  if (!instance) return tile.name;
  return `${instance.name}\n${statusText(instance.status)} · ${instancePortSummary(instance)}`;
}

function openTile(tile: DesktopTile) {
  if (tile.kind === "system" && tile.to) {
    void router.push(tile.to);
    return;
  }
  if (tile.instance) openInstance(tile.instance);
}

function openInstance(instance: InstanceDetail) {
  const target = resolveInstanceWebTarget(instance, window.location.hostname);
  if (target.url) {
    window.open(target.url, "_blank", "noopener,noreferrer");
    return;
  }
  if (target.loopbackOnly && target.port) {
    message.info(`「${instance.name}」仅监听本机 127.0.0.1:${target.port.hostPort}，已打开启动台详情`);
    void router.push({ path: "/apps", query: { focus: instance.id } });
    return;
  }
  if (isExternalInstance(instance)) {
    void router.push({ path: "/apps", query: { focus: instance.id } });
    return;
  }
  message.info("该实例尚未暴露访问端口");
}

/* ------------------------------------------------------------------
 * OS 桌面横向分页（Launchpad / iPadOS 风格）
 * 通过 ResizeObserver 测量 .apps-stage 的实际可用宽高，按「图标 + 名称」单元格
 * 精确算出「一页能完整放下的 列数 × 行数」，绝不留半截行。
 * ------------------------------------------------------------------ */
/** 单元格：宽度在 MIN~IDEAL 之间，高度 = 68px 图标 + 名称行 + 内边距。 */
const CELL_MIN = 96;
const CELL_IDEAL = 112;
const CELL_H = 112;
const COL_GAP = 12;
const ROW_GAP = 22;
/** iPadOS 主屏最多 8 列，宽屏下多余宽度均分给列间距，避免图标挤在左侧。 */
const MAX_COLS = 8;
/** 舞台放不下任何多列布局时（极窄 / 未测量）的保守兜底。 */
const FALLBACK_GRID = { cols: 4, rows: 1 };

const stageRef = ref<HTMLElement | null>(null);
const layout = reactive({ width: 0, height: 0, cols: FALLBACK_GRID.cols, rows: FALLBACK_GRID.rows, size: 0, rowSize: 0 });

const isMobileViewport = computed(() => isNarrow.value);

/**
 * 列数由「理想列宽」决定（上限 MAX_COLS），列宽向下不低于 CELL_MIN；
 * 行数只由可用高度 floor 得出 —— 不会出现半截行或横向溢出。
 */
function computeGrid(width: number, height: number) {
  const fitIdeal = Math.floor((width + COL_GAP) / (CELL_IDEAL + COL_GAP));
  const fitMin = Math.floor((width + COL_GAP) / (CELL_MIN + COL_GAP));
  const cols = Math.max(1, Math.min(MAX_COLS, Math.max(fitIdeal, Math.min(fitMin, 4))));
  const size = Math.floor((width - (cols - 1) * COL_GAP) / cols);
  const rows = Math.max(1, Math.floor((height + ROW_GAP) / (CELL_H + ROW_GAP)));
  return { cols, rows, size, rowSize: CELL_H };
}

function measureStage() {
  const stage = stageRef.value;
  if (!stage) return;
  const width = stage.clientWidth;
  const height = stage.clientHeight;
  if (width < 48 || height < 48) {
    layout.width = 0;
    layout.height = 0;
    layout.cols = FALLBACK_GRID.cols;
    layout.rows = FALLBACK_GRID.rows;
    layout.size = 0;
    layout.rowSize = 0;
    return;
  }
  const grid = computeGrid(width, height);
  layout.width = width;
  layout.height = height;
  layout.cols = grid.cols;
  layout.rows = grid.rows;
  layout.size = grid.size;
  layout.rowSize = grid.rowSize;
}

const pageSize = computed(() => Math.max(1, layout.cols * layout.rows));
/** 窄屏（≤899px）是竖向滚动的单页网格：页数恒为 1，滚轮 / 拖拽 / 方向键翻页全部自然失效。 */
const pageCount = computed(() =>
  isMobileViewport.value ? 1 : Math.max(1, Math.ceil(filteredTiles.value.length / pageSize.value)),
);
const page = ref(0);
/** 缓存上一组瓦片与分页结果：host 每次轮询都会产生新数组，这里复用旧引用避免整页重渲染。 */
let cachedTiles: DesktopTile[] = [];
let cachedGroups: DesktopTile[][] = [];
const pages = computed(() => {
  const size = isMobileViewport.value ? Number.POSITIVE_INFINITY : pageSize.value;
  const groups: DesktopTile[][] = [];
  const tiles = filteredTiles.value;
  if (!Number.isFinite(size)) return tiles.length ? [tiles] : [];
  const reusable =
    cachedTiles.length === tiles.length && cachedTiles.every((tile, index) => tile.key === tiles[index]?.key && tile === tiles[index]);
  if (reusable && cachedGroups.length === Math.ceil(tiles.length / size)) return cachedGroups;
  for (let index = 0; index < tiles.length; index += size) groups.push(tiles.slice(index, index + size));
  cachedTiles = tiles;
  cachedGroups = groups;
  return groups;
});
/**
 * 可见页数只允许「平滑增减」：搜索结果 / 轮询导致总页数突变时，旧页在过渡期间仍然保留，
 * 既不会卡在半截空白页，也避免底部指示条闪烁。
 */
const settledPageCount = ref(1);
watch([pageCount, pages], () => {
  const latest = Math.max(pageCount.value, pages.value.length);
  if (latest > settledPageCount.value) settledPageCount.value = latest;
}, { flush: "post" });
const showPager = computed(() => settledPageCount.value > 1 && !isMobileViewport.value);

/** 页数 / 尺寸变化时收敛当前页码，避免落在空白页。 */
watch([pageCount, pageSize], () => {
  if (page.value > pageCount.value - 1) page.value = Math.max(0, pageCount.value - 1);
});
watch(keyword, () => {
  page.value = 0;
});

function goToPage(target: number) {
  page.value = Math.min(Math.max(0, target), pageCount.value - 1);
}
/**
 * 按钮点击：键盘 Enter / Space 会在 click 上携带 detail === 0；若焦点落在会被禁用的
 * 翻页箭头上，焦点会退回 body，下一次方向键会再次派发 click —— 所以统一在这里拦截，
 * 方向键翻页只走 window 上的 keydown。
 */
function handlePagerClick(event: MouseEvent, target: number, absolute = false) {
  if (event.detail === 0) {
    event.preventDefault();
    return;
  }
  if (absolute) goToPage(target);
  else shiftPage(target);
}

function shiftPage(delta: number) {
  if (pageCount.value <= 1) return;
  const next = page.value + delta;
  if (next < 0 || next > pageCount.value - 1) return;
  goToPage(next);
}

/* 滚轮 / 触控板横向翻页：360ms 冷却，一次滑动只翻一页；
   触控板惯性事件累积超过阈值直接吞掉，不会连跳多页。 */
const WHEEL_COOLDOWN = 360;
let wheelLockedAt = 0;
let wheelAccum = 0;
let wheelResetTimer: ReturnType<typeof setTimeout> | undefined;
let wheelBurst = 0;

function onStageWheel(event: WheelEvent) {
  // 窄屏交给浏览器原生竖向滚动，绝不 preventDefault。
  if (isMobileViewport.value || pageCount.value <= 1 || event.ctrlKey) return;
  const delta = Math.abs(event.deltaX) > Math.abs(event.deltaY) ? event.deltaX : event.deltaY;
  if (!delta) return;
  event.preventDefault();
  const now = Date.now();
  if (wheelBurst > 24) return;
  wheelBurst += 1;
  if (now < wheelLockedAt) return;
  wheelAccum += delta;
  if (wheelResetTimer) clearTimeout(wheelResetTimer);
  wheelResetTimer = setTimeout(() => {
    wheelAccum = 0;
    wheelBurst = 0;
  }, 140);
  if (Math.abs(wheelAccum) < 36) return;
  shiftPage(wheelAccum > 0 ? 1 : -1);
  wheelAccum = 0;
  wheelLockedAt = now + WHEEL_COOLDOWN;
}

/* 指针横向拖拽翻页 */
const drag = reactive({ active: false, startX: 0, startY: 0, dx: 0, locked: false, pointerId: -1 });
const trackOffset = computed(() => {
  const base = -page.value * 100;
  if (!drag.active || !layout.width || !drag.locked) return base;
  const pct = (Math.max(-120, Math.min(120, drag.dx)) / layout.width) * 100;
  return base + pct;
});
function onPointerDown(event: PointerEvent) {
  if (isMobileViewport.value || pageCount.value <= 1 || event.button !== 0) return;
  drag.active = true;
  drag.locked = false;
  drag.startX = event.clientX;
  drag.startY = event.clientY;
  drag.dx = 0;
  drag.pointerId = event.pointerId;
}
function onPointerMove(event: PointerEvent) {
  if (!drag.active || event.pointerId !== drag.pointerId) return;
  const dx = event.clientX - drag.startX;
  const dy = event.clientY - drag.startY;
  if (!drag.locked) {
    if (Math.abs(dx) < 8 && Math.abs(dy) < 8) return;
    if (Math.abs(dx) <= Math.abs(dy)) {
      endDrag();
      return;
    }
    drag.locked = true;
    stageRef.value?.setPointerCapture?.(event.pointerId);
  }
  drag.dx = dx;
}
function endDrag() {
  if (!drag.active) return;
  const dx = drag.dx;
  const locked = drag.locked;
  drag.active = false;
  drag.locked = false;
  drag.dx = 0;
  if (!locked) return;
  const threshold = Math.max(48, Math.min(120, (layout.width || 480) * 0.14));
  if (dx <= -threshold) shiftPage(1);
  else if (dx >= threshold) shiftPage(-1);
}

function handleKeydown(event: KeyboardEvent) {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
    event.preventDefault();
    searchRef.value?.focus();
  }
  if (event.key === "Escape") {
    widgetsOpen.value = false;
  }
  if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
  // 搜索框聚焦 / 输入法组合中不拦截方向键，保证光标移动正常。
  if (event.isComposing || event.metaKey || event.ctrlKey || event.altKey) return;
  const target = event.target as HTMLElement | null;
  if (document.activeElement?.matches("input, textarea, select, [contenteditable='true']")) return;
  if (target && target !== document.body && target.closest("input, textarea, select, [contenteditable='true']")) return;
  if (isMobileViewport.value || pageCount.value <= 1) return;
  event.preventDefault();
  shiftPage(event.key === "ArrowRight" ? 1 : -1);
}

let stageObserver: ResizeObserver | undefined;

async function syncStageLayout() {
  await nextTick();
  measureStage();
}

onMounted(() => {
  window.addEventListener("keydown", handleKeydown);
  narrowQuery.addEventListener("change", syncNarrow);
  stageObserver = new ResizeObserver(() => measureStage());
  if (stageRef.value) stageObserver.observe(stageRef.value);
  void syncStageLayout();
  void refreshCatalog().catch(() => undefined);
});
onBeforeUnmount(() => {
  window.removeEventListener("keydown", handleKeydown);
  narrowQuery.removeEventListener("change", syncNarrow);
  stageObserver?.disconnect();
  if (wheelResetTimer) clearTimeout(wheelResetTimer);
});
</script>

<template>
  <div class="casa-page casa-page--overview">
    <h1 class="sr-only">桌面</h1>
    <!-- 移动端的小组件只在右侧抽屉里展示，避免同一份小组件被渲染两遍 -->
    <WidgetColumn v-if="!isNarrow" />

    <div class="desktop-main">
      <div class="desktop-topline">
        <button class="mobile-widgets-trigger" type="button" @click="widgetsOpen = true">
          <LayoutGrid :size="14" />
          小组件
        </button>

        <label class="desktop-search">
          <Search :size="15" />
          <input ref="searchRef" v-model="query" type="search" placeholder="搜索" aria-label="搜索应用与系统入口" />
          <kbd>⌘K</kbd>
        </label>
      </div>

      <Transition name="host-alert">
        <div
          v-if="hostState.error"
          class="host-error"
          :class="isSessionExpired ? 'host-error--auth' : 'host-error--danger'"
          role="alert"
        >
          <span class="host-error__icon" aria-hidden="true">
            <Lock v-if="isSessionExpired" :size="16" :stroke-width="2.1" />
            <AlertCircle v-else :size="16" :stroke-width="2.1" />
          </span>

          <div class="host-error__body">
            <div class="host-error__head">
              <strong>{{ isSessionExpired ? "登录会话已过期" : "无法读取真实主机数据" }}</strong>
              <em class="host-error__pill">{{ isSessionExpired ? "需重新验证" : "连接异常" }}</em>
            </div>
            <p class="host-error__desc">
              {{
                isSessionExpired
                  ? "当前登录凭据已失效，请重新登录以恢复主机实时数据。"
                  : hostState.error
              }}
            </p>
          </div>

          <div class="host-error__actions">
            <template v-if="isSessionExpired">
              <button type="button" class="host-error__btn host-error__btn--primary" @click="relogin">
                <LogIn :size="13" :stroke-width="2.2" />
                <span>重新登录</span>
              </button>
              <button
                type="button"
                class="host-error__btn host-error__btn--icon"
                :disabled="hostState.loading"
                aria-label="重新检测会话"
                title="重新检测会话"
                @click="refreshHostData"
              >
                <RefreshCw :size="13" :class="{ spin: hostState.loading }" />
              </button>
            </template>
            <button
              v-else
              type="button"
              class="host-error__btn host-error__btn--glass"
              :disabled="hostState.loading"
              @click="refreshHostData"
            >
              <RefreshCw :size="13" :class="{ spin: hostState.loading }" />
              <span>{{ hostState.loading ? "重试中…" : "重试" }}</span>
            </button>
          </div>
        </div>
      </Transition>

      <section class="apps-section" :class="{ 'is-unpaged': !showPager }">
        <h2 class="sr-only">应用</h2>
        <div
          ref="stageRef"
          class="apps-stage"
          :class="{ 'is-dragging': drag.active && drag.locked, 'is-single': !showPager, 'is-mobile': isMobileViewport }"
          role="region"
          aria-label="应用桌面"
          @wheel="onStageWheel"
          @pointerdown="onPointerDown"
          @pointermove="onPointerMove"
          @pointerup="endDrag"
          @pointercancel="endDrag"
          @pointerleave="endDrag"
        >
          <div
            v-if="isInstancesLoading"
            class="apps-page apps-page--skeleton"
            :style="{
              '--cols': layout.cols,
              '--rows': layout.rows,
              '--tile-size': layout.size > 0 ? `${layout.size}px` : undefined,
              '--tile-row': layout.rowSize > 0 ? `${layout.rowSize}px` : undefined,
            }"
            aria-hidden="true"
          >
            <div
              v-for="idx in skeletonTileCount"
              :key="idx"
              class="app-tile app-tile--skeleton"
              :style="{ '--tile-i': idx - 1 }"
            >
              <span class="app-tile__icon app-tile__icon--skel" />
              <span class="app-tile__name-skel" />
            </div>
          </div>

          <div
            v-else
            :key="`apps-${keyword}`"
            class="apps-track"
            :style="{
              '--cols': layout.cols,
              '--rows': layout.rows,
              '--tile-size': layout.size > 0 ? `${layout.size}px` : undefined,
              '--tile-row': layout.rowSize > 0 ? `${layout.rowSize}px` : undefined,
              transform: `translate3d(${trackOffset}%, 0, 0)`,
            }"
          >
            <div v-for="(group, pageIndex) in pages" :key="pageIndex" class="apps-page" :aria-hidden="pageIndex !== page">
              <button
                v-for="(tile, tileIndex) in group"
                :key="tile.key"
                class="app-tile"
                :class="`app-tile--${tile.tone}`"
                :style="{ '--tile-i': Math.min(tileIndex, 12) }"
                type="button"
                :title="tileTitle(tile)"
                :aria-label="tileTitle(tile)"
                @click="openTile(tile)"
              >
                <span class="app-tile__icon">
                  <AppIcon
                    :id="tile.appId"
                    :instance="tile.custom ? tile.instanceId || '' : ''"
                    :src="tile.iconSrc || ''"
                    :catalog="tile.useCatalogIcon !== false"
                    :color="tile.iconColor || ''"
                    :size="64"
                    :alt="tile.name"
                  />
                  <i v-if="tile.tone === 'warning' || tile.tone === 'failed'" class="app-tile__alert" aria-hidden="true" />
                  <i v-if="tile.custom" class="app-tile__badge" title="自定义部署">⌁</i>
                  <i v-else-if="tile.external" class="app-tile__badge" title="外部 Docker 容器">外</i>
                </span>
                <span class="app-tile__name">{{ tile.name }}</span>
              </button>
            </div>
          </div>

          <div v-if="emptyHint === 'install'" class="springboard-empty">
            <strong>还没有安装应用</strong>
            <span>从 App Store 部署后，应用会出现在这里。</span>
            <button type="button" class="springboard-empty__link" @click="router.push('/store')">前往 App Store</button>
          </div>
          <div v-else-if="emptyHint === 'error'" class="springboard-empty">
            <strong>暂时无法读取应用列表</strong>
            <span>连接恢复后，已安装的应用会自动显示在这里。</span>
          </div>
          <div v-else-if="emptyHint === 'unsupported'" class="springboard-empty">
            <strong>当前面板不支持列出应用</strong>
            <span>可在“启动台”中查看已部署的实例。</span>
          </div>
          <div v-else-if="keyword && !hasVisibleTiles" class="springboard-empty">
            <strong>没有匹配“{{ query }}”的结果</strong>
            <span>试试应用名、App Store 或设置。</span>
          </div>
        </div>

        <div v-if="showPager" class="apps-pager" role="tablist" aria-label="应用分页">
          <div class="apps-pager__dots">
            <button
              v-for="(_, index) in settledPageCount"
              :key="index"
              class="apps-pager__dot"
              type="button"
              role="tab"
              :aria-selected="index === page"
              :aria-label="`第 ${index + 1} 页`"
              :class="{ 'is-active': index === page }"
              @click="handlePagerClick($event, index, true)"
            />
          </div>
        </div>
      </section>

      <nav class="desktop-dock" aria-label="程序坞">
        <button
          v-for="(tile, dockIndex) in dockTiles"
          :key="tile.key"
          class="dock-item"
          :class="{ 'is-dimmed': isDockDimmed(tile) }"
          :style="{ '--dock-i': dockIndex }"
          type="button"
          :aria-label="tile.name"
          @click="openTile(tile)"
        >
          <span class="dock-item__label" aria-hidden="true">{{ tile.name }}</span>
          <span class="dock-item__icon"><AppIcon :id="tile.appId" :size="52" :alt="tile.name" /></span>
        </button>
      </nav>
    </div>

    <NDrawer v-model:show="widgetsOpen" placement="right" :width="300" class="casa-mobile-drawer">
      <div class="mobile-widgets-body">
        <div class="mobile-drawer__head">
          <LayoutGrid :size="18" />
          <strong>小组件</strong>
        </div>
        <WidgetColumn />
      </div>
    </NDrawer>
  </div>
</template>