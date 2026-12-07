import { describe, expect, it } from "vitest";
import {
  WIDGET_PREFS_STORAGE_KEY,
  createDefaultWidgetPrefs,
  formatRelativeTime,
  formatUptimeParts,
  formatUptimeShort,
  getVisibleWidgets,
  loadPercent,
  loadSeverity,
  loadSummaryLabel,
  loadWidgetPrefs,
  moveWidget,
  normalizeWidgetPrefs,
  saveWidgetPrefs,
  taskStatusLabel,
  taskTypeLabel,
  thermalSeverity,
  toggleWidget,
} from "./widgets";

describe("widget preferences", () => {
  it("defaults to 4 compact primary widgets while keeping health and tasks available", () => {
    const prefs = createDefaultWidgetPrefs();
    expect(prefs.order).toEqual(["clock", "system", "storage", "network", "health", "tasks"]);
    expect(getVisibleWidgets(prefs)).toEqual(["clock", "system", "storage", "network"]);
  });

  it("normalizes corrupted or outdated stored preferences safely", () => {
    const normalized = normalizeWidgetPrefs({
      order: ["network", "unknown-id", "clock", "network"],
      enabled: ["tasks", "unknown-id", "clock"],
    });
    expect(normalized.order).toEqual(["network", "clock", "system", "storage", "health", "tasks"]);
    expect(normalized.enabled).toEqual(["tasks", "clock"]);
    expect(getVisibleWidgets(normalized)).toEqual(["clock", "tasks"]);

    const emptyEnabled = normalizeWidgetPrefs({ order: ["storage", "clock"], enabled: [] });
    expect(emptyEnabled.enabled).toEqual(["storage"]);
  });

  it("toggles widgets and refuses to hide the last remaining widget", () => {
    let prefs = createDefaultWidgetPrefs();
    prefs = toggleWidget(prefs, "health");
    expect(prefs.enabled).toContain("health");

    prefs = { order: prefs.order, enabled: ["clock"] };
    const next = toggleWidget(prefs, "clock");
    expect(next.enabled).toEqual(["clock"]);
  });

  it("reorders widgets immutably", () => {
    const base = createDefaultWidgetPrefs().order;
    expect(moveWidget(base, 4, 1)).toEqual(["clock", "health", "system", "storage", "network", "tasks"]);
    expect(moveWidget(base, -1, 2)).toEqual(base);
    expect(base).toEqual(["clock", "system", "storage", "network", "health", "tasks"]);
  });

  it("round-trips preferences through storage", () => {
    const map = new Map<string, string>();
    const storage = {
      getItem: (k: string) => map.get(k) ?? null,
      setItem: (k: string, v: string) => {
        map.set(k, v);
      },
    };
    const custom = toggleWidget(createDefaultWidgetPrefs(), "tasks");
    saveWidgetPrefs(custom, storage);
    expect(map.has(WIDGET_PREFS_STORAGE_KEY)).toBe(true);
    expect(loadWidgetPrefs(storage)).toEqual(custom);
  });
});

describe("host health & task formatters", () => {
  it("formats uptime across minute, hour, and day ranges", () => {
    expect(formatUptimeShort(0)).toBe("");
    expect(formatUptimeShort(30)).toBe("<1分钟");
    expect(formatUptimeShort(25 * 60)).toBe("25分钟");
    expect(formatUptimeShort(3 * 3600 + 18 * 60)).toBe("3时18分");
    expect(formatUptimeShort(14 * 86400 + 6 * 3600)).toBe("14天6时");
    expect(formatUptimeParts(14 * 86400 + 6 * 3600)).toEqual({ value: "14", unit: "天", sub: "6 小时" });
    expect(formatUptimeParts(3 * 3600 + 18 * 60)).toEqual({ value: "3", unit: "小时", sub: "18 分钟" });
  });

  it("classifies load and temperature severities accurately", () => {
    expect(loadSeverity(0.4, 2)).toBe("ok");
    expect(loadSeverity(1.6, 2)).toBe("warn");
    expect(loadSeverity(2.8, 2)).toBe("danger");

    expect(loadPercent(0.18, 2)).toBe(9);
    expect(loadPercent(2.0, 2)).toBe(100);
    expect(loadSummaryLabel(0.18, 2)).toBe("很空闲");
    expect(loadSummaryLabel(1.0, 2)).toBe("运行流畅");
    expect(loadSummaryLabel(1.6, 2)).toBe("系统较忙");
    expect(loadSummaryLabel(2.6, 2)).toBe("负载过载");

    expect(thermalSeverity(45)).toBe("ok");
    expect(thermalSeverity(70)).toBe("warn");
    expect(thermalSeverity(85)).toBe("danger");
  });

  it("formats task labels and relative timestamps", () => {
    expect(taskTypeLabel("deploy")).toBe("部署应用");
    expect(taskTypeLabel("instance_backup")).toBe("备份数据");
    expect(taskStatusLabel("running")).toBe("执行中");
    expect(taskStatusLabel("succeeded")).toBe("已完成");

    const now = Date.parse("2026-12-06T12:00:00Z");
    expect(formatRelativeTime("2026-12-06T11:59:35Z", now)).toBe("刚刚");
    expect(formatRelativeTime("2026-12-06T11:52:00Z", now)).toBe("8分钟前");
    expect(formatRelativeTime("2026-12-06T09:00:00Z", now)).toBe("3小时前");
    expect(formatRelativeTime("2026-12-04T12:00:00Z", now)).toBe("2天前");
  });
});
