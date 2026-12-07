import { reactive } from "vue";
import type { TaskStatus } from "@/api/client";

export type WidgetId = "clock" | "system" | "storage" | "network" | "health" | "tasks";

export type WidgetAccent = "slate" | "green" | "teal" | "blue" | "amber" | "violet";

export interface WidgetDefinition {
  id: WidgetId;
  name: string;
  description: string;
  accent: WidgetAccent;
  defaultEnabled: boolean;
}

export interface WidgetPreferences {
  order: WidgetId[];
  enabled: WidgetId[];
}

export const WIDGET_PREFS_STORAGE_KEY = "1nas.desktop.widgets.v1";
export const STORAGE_DISK_PREF_KEY = "1nas.desktop.storage-disk.v1";

export const WIDGET_DEFINITIONS: readonly WidgetDefinition[] = [
  {
    id: "clock",
    name: "时钟与主机",
    description: "当前时间、日期、宿主机平台与运行时长",
    accent: "slate",
    defaultEnabled: true,
  },
  {
    id: "system",
    name: "系统状态",
    description: "CPU / 内存实时圆环、温度与 Docker 容器概览",
    accent: "green",
    defaultEnabled: true,
  },
  {
    id: "storage",
    name: "存储空间",
    description: "磁盘可用空间、占用比例与多盘一键切换",
    accent: "teal",
    defaultEnabled: true,
  },
  {
    id: "network",
    name: "实时网络",
    description: "网卡 IP、累计流量、上下行速率与实时波形",
    accent: "blue",
    defaultEnabled: true,
  },
  {
    id: "health",
    name: "主机健康",
    description: "连续运行时长、1/5/15 分钟系统负载与 CPU 温度",
    accent: "amber",
    defaultEnabled: false,
  },
  {
    id: "tasks",
    name: "最近任务",
    description: "部署、更新与备份实时进度，点击查看日志",
    accent: "violet",
    defaultEnabled: false,
  },
] as const;

const VALID_IDS = new Set<WidgetId>(WIDGET_DEFINITIONS.map((item) => item.id));
const DEFAULT_ORDER: WidgetId[] = WIDGET_DEFINITIONS.map((item) => item.id);
const DEFAULT_ENABLED: WidgetId[] = WIDGET_DEFINITIONS.filter((item) => item.defaultEnabled).map((item) => item.id);

export function createDefaultWidgetPrefs(): WidgetPreferences {
  return {
    order: [...DEFAULT_ORDER],
    enabled: [...DEFAULT_ENABLED],
  };
}

export function isWidgetId(value: unknown): value is WidgetId {
  return typeof value === "string" && VALID_IDS.has(value as WidgetId);
}

/**
 * 归一化持久化偏好：过滤未知 ID、去重、补齐新版本新增的小组件，并保证至少保留 1 张可见。
 */
export function normalizeWidgetPrefs(raw: unknown): WidgetPreferences {
  const defaults = createDefaultWidgetPrefs();
  if (!raw || typeof raw !== "object") return defaults;
  const candidate = raw as { order?: unknown; enabled?: unknown };

  const order: WidgetId[] = [];
  if (Array.isArray(candidate.order)) {
    for (const item of candidate.order) {
      if (isWidgetId(item) && !order.includes(item)) order.push(item);
    }
  }
  for (const id of DEFAULT_ORDER) {
    if (!order.includes(id)) order.push(id);
  }

  let enabled: WidgetId[] = [];
  if (Array.isArray(candidate.enabled)) {
    for (const item of candidate.enabled) {
      if (isWidgetId(item) && !enabled.includes(item)) enabled.push(item);
    }
  } else {
    enabled = [...DEFAULT_ENABLED];
  }
  if (enabled.length === 0) {
    enabled = [order[0] ?? DEFAULT_ENABLED[0]];
  }

  return { order, enabled };
}

export function getVisibleWidgets(prefs: WidgetPreferences): WidgetId[] {
  const enabledSet = new Set(prefs.enabled);
  return prefs.order.filter((id) => enabledSet.has(id));
}

export function toggleWidget(prefs: WidgetPreferences, id: WidgetId): WidgetPreferences {
  const has = prefs.enabled.includes(id);
  if (has) {
    // 至少保留一张小组件，避免桌面左侧列变空
    if (prefs.enabled.length <= 1) return prefs;
    return {
      order: [...prefs.order],
      enabled: prefs.enabled.filter((item) => item !== id),
    };
  }
  return {
    order: [...prefs.order],
    enabled: [...prefs.enabled, id],
  };
}

export function moveWidget(order: readonly WidgetId[], fromIndex: number, toIndex: number): WidgetId[] {
  if (
    fromIndex === toIndex ||
    fromIndex < 0 ||
    toIndex < 0 ||
    fromIndex >= order.length ||
    toIndex >= order.length
  ) {
    return [...order];
  }
  const next = [...order];
  const [moved] = next.splice(fromIndex, 1);
  next.splice(toIndex, 0, moved);
  return next;
}

function getSafeStorage(storage?: Pick<Storage, "getItem" | "setItem">): Pick<Storage, "getItem" | "setItem"> | null {
  if (storage) return storage;
  if (typeof window === "undefined") return null;
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

export function loadWidgetPrefs(storage?: Pick<Storage, "getItem" | "setItem">): WidgetPreferences {
  const store = getSafeStorage(storage);
  if (!store) return createDefaultWidgetPrefs();
  try {
    const raw = store.getItem(WIDGET_PREFS_STORAGE_KEY);
    if (!raw) return createDefaultWidgetPrefs();
    return normalizeWidgetPrefs(JSON.parse(raw));
  } catch {
    return createDefaultWidgetPrefs();
  }
}

export function saveWidgetPrefs(
  prefs: WidgetPreferences,
  storage?: Pick<Storage, "getItem" | "setItem">,
): void {
  const store = getSafeStorage(storage);
  if (!store) return;
  try {
    store.setItem(WIDGET_PREFS_STORAGE_KEY, JSON.stringify(normalizeWidgetPrefs(prefs)));
  } catch {
    // 无痕模式或存储配额不足时静默忽略
  }
}

function loadSelectedDiskPath(): string {
  const store = getSafeStorage();
  if (!store) return "";
  try {
    return store.getItem(STORAGE_DISK_PREF_KEY) ?? "";
  } catch {
    return "";
  }
}

const initialPrefs = loadWidgetPrefs();

/** 桌面侧栏与移动端抽屉共享同一份小组件显示与排序状态。 */
export const widgetPrefsState = reactive({
  order: [...initialPrefs.order] as WidgetId[],
  enabled: [...initialPrefs.enabled] as WidgetId[],
  selectedDiskPath: loadSelectedDiskPath(),
});

export function applyWidgetPrefs(next: WidgetPreferences): void {
  const normalized = normalizeWidgetPrefs(next);
  widgetPrefsState.order = normalized.order;
  widgetPrefsState.enabled = normalized.enabled;
  saveWidgetPrefs(normalized);
}

export function toggleWidgetPref(id: WidgetId): void {
  applyWidgetPrefs(toggleWidget({ order: widgetPrefsState.order, enabled: widgetPrefsState.enabled }, id));
}

export function moveWidgetPref(fromIndex: number, toIndex: number): void {
  applyWidgetPrefs({
    order: moveWidget(widgetPrefsState.order, fromIndex, toIndex),
    enabled: widgetPrefsState.enabled,
  });
}

export function resetWidgetPrefs(): void {
  applyWidgetPrefs(createDefaultWidgetPrefs());
}

export function setSelectedDiskPath(path: string): void {
  widgetPrefsState.selectedDiskPath = path;
  const store = getSafeStorage();
  if (!store) return;
  try {
    store.setItem(STORAGE_DISK_PREF_KEY, path);
  } catch {
    // ignore
  }
}

// ---------- 主机健康与任务展示格式化 ----------

export function formatUptimeShort(seconds: number | undefined): string {
  if (!seconds || !Number.isFinite(seconds) || seconds <= 0) return "";
  const totalMinutes = Math.floor(seconds / 60);
  const days = Math.floor(totalMinutes / (60 * 24));
  const hours = Math.floor((totalMinutes % (60 * 24)) / 60);
  const minutes = totalMinutes % 60;
  if (days >= 1) return hours > 0 ? `${days}天${hours}时` : `${days}天`;
  if (hours >= 1) return minutes > 0 ? `${hours}时${minutes}分` : `${hours}小时`;
  if (minutes >= 1) return `${minutes}分钟`;
  return "<1分钟";
}

export function formatUptimeParts(seconds: number | undefined): { value: string; unit: string; sub: string } | null {
  if (!seconds || !Number.isFinite(seconds) || seconds <= 0) return null;
  const totalMinutes = Math.floor(seconds / 60);
  const days = Math.floor(totalMinutes / (60 * 24));
  const hours = Math.floor((totalMinutes % (60 * 24)) / 60);
  const minutes = totalMinutes % 60;
  if (days >= 1) {
    return { value: String(days), unit: "天", sub: hours > 0 ? `${hours} 小时` : minutes > 0 ? `${minutes} 分钟` : "持续运行" };
  }
  if (hours >= 1) {
    return { value: String(hours), unit: "小时", sub: minutes > 0 ? `${minutes} 分钟` : "持续运行" };
  }
  return { value: String(Math.max(1, minutes)), unit: "分钟", sub: "刚刚启动" };
}

export function loadSeverity(load1: number, cores: number): "ok" | "warn" | "danger" {
  const denom = cores > 0 ? cores : 1;
  const ratio = load1 / denom;
  if (ratio >= 1.2) return "danger";
  if (ratio >= 0.75) return "warn";
  return "ok";
}

/** 将 Linux load average 按 CPU 核数换算为直观的繁忙度百分比（100% 表示恰好满核，超过表示开始排队）。 */
export function loadPercent(loadValue: number, cores: number): number {
  if (!Number.isFinite(loadValue) || loadValue <= 0) return 0;
  const denom = cores > 0 ? cores : 1;
  return Math.round((loadValue / denom) * 100);
}

export function loadSummaryLabel(load1: number, cores: number): string {
  const pct = loadPercent(load1, cores);
  if (pct >= 120) return "负载过载";
  if (pct >= 75) return "系统较忙";
  if (pct >= 35) return "运行流畅";
  return "很空闲";
}

export function thermalSeverity(tempC: number): "ok" | "warn" | "danger" {
  if (tempC >= 80) return "danger";
  if (tempC >= 65) return "warn";
  return "ok";
}

export function taskTypeLabel(type: string): string {
  switch (type) {
    case "deploy":
      return "部署应用";
    case "instance_action":
      return "实例操作";
    case "instance_config_update":
      return "修改配置";
    case "instance_update":
      return "更新应用";
    case "instance_backup":
      return "备份数据";
    case "instance_restore":
      return "恢复备份";
    default:
      return type || "系统任务";
  }
}

export function taskStatusLabel(status: TaskStatus | string): string {
  switch (status) {
    case "queued":
      return "排队中";
    case "running":
      return "执行中";
    case "succeeded":
      return "已完成";
    case "failed":
      return "失败";
    case "canceled":
      return "已取消";
    case "interrupted":
      return "已中断";
    default:
      return status || "未知";
  }
}

export function isActiveTaskStatus(status: TaskStatus | string): boolean {
  return status === "running" || status === "queued";
}

export function formatRelativeTime(iso: string | undefined, nowMs = Date.now()): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 45) return "刚刚";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}分钟前`;
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return `${diffHour}小时前`;
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay < 30) return `${diffDay}天前`;
  return new Date(ts).toLocaleDateString("zh-CN", { month: "2-digit", day: "2-digit" });
}
