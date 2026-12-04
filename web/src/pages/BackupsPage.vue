<script setup lang="ts">
/**
 * 备份 — macOS 时间机器（Time Machine）风格的 OS 窗口。
 *
 *  - 概览与策略：备份位置与占用空间、更新前自动备份、保留份数、定时备份（每天 / 每周）；
 *  - 应用备份：每个应用的真实备份范围（应用配置 + 应用模板声明的数据目录）、立即备份，
 *    以及快照列表（恢复 / 下载 / 删除）；仍有备份的已卸载应用单独列出（只能下载或删除）。
 * 数据全部来自真实接口：getSettings / listBackups / createBackup / restoreBackup / deleteBackup。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRouter } from "vue-router";
import { NSwitch, useMessage } from "naive-ui";
import {
  Archive,
  CalendarClock,
  Check,
  ChevronLeft,
  Copy,
  Download,
  FolderLock,
  History,
  Info,
  Minus,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Settings as SettingsIcon,
  ShieldAlert,
  Trash2,
} from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import WindowControls from "@/components/WindowControls.vue";
import {
  apiErrorMessage,
  backupDownloadUrl,
  createBackup,
  deleteBackup,
  fileErrorText,
  getSettings,
  getTaskDetail,
  listBackups,
  restoreBackup,
  updateSettings,
  type BackupOverviewItem,
  type BackupSchedule,
  type BackupSource,
  type BackupSummary,
  type EffectiveSettings,
} from "@/api/client";
import { isTerminalStatus } from "@/composables/useTaskStream";
import { authState } from "@/stores/auth";
import { refreshInstances } from "@/stores/host";
import { formatBytes, formatDateTime } from "@/utils/format";

type SectionId = "overview" | "apps";

const router = useRouter();
const message = useMessage();

const sections: { id: SectionId; label: string; icon: typeof Archive; tone: string }[] = [
  { id: "overview", label: "概览与策略", icon: Archive, tone: "teal" },
  { id: "apps", label: "应用备份", icon: FolderLock, tone: "apps" },
];

const activeSection = ref<SectionId>("overview");
const scrolled = ref(false);
const canvas = ref<HTMLElement | null>(null);

/* ---------- 设置 ---------- */

const loading = ref(true);
const loadError = ref("");
const settings = ref<EffectiveSettings | null>(null);
const saving = ref(false);
const saveError = ref("");

const autoBackup = ref(true);
const retentionCount = ref(7);
const schedule = ref<BackupSchedule>("off");
const scheduleTime = ref("03:30");
const scheduleWeekday = ref(0);

const backupDir = computed(() => settings.value?.panel.backupDir || "");
const retentionPresets = [3, 5, 7, 10];
/** 保留份数只用一个控件表达一个值：常用份数用分段按钮，选「自定义」才展开步进器。 */
const retentionCustom = ref(false);
const retentionShowStepper = computed(() => retentionCustom.value || !retentionPresets.includes(retentionCount.value));

const scheduleOptions: { id: BackupSchedule; label: string }[] = [
  { id: "off", label: "关闭" },
  { id: "daily", label: "每天" },
  { id: "weekly", label: "每周" },
];
const weekdayLabels = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];
const weekdayOrder = [1, 2, 3, 4, 5, 6, 0];

const pristine = computed(() => {
  const b = settings.value?.backup;
  return {
    autoBackup: b?.autoBackup ?? true,
    retentionCount: b?.retentionCount ?? 7,
    schedule: b?.schedule ?? "off",
    scheduleTime: b?.scheduleTime ?? "03:30",
    scheduleWeekday: b?.scheduleWeekday ?? 0,
  };
});

function policySnapshot() {
  return JSON.stringify({
    autoBackup: autoBackup.value,
    retentionCount: Math.round(retentionCount.value),
    schedule: schedule.value,
    scheduleTime: schedule.value !== "off" ? scheduleTime.value : "",
    scheduleWeekday: schedule.value === "weekly" ? scheduleWeekday.value : 0,
  });
}

const pristineSnapshot = ref(policySnapshot());
const dirty = computed(() => settings.value !== null && policySnapshot() !== pristineSnapshot.value);

const timeValid = computed(() => /^([01]\d|2[0-3]):[0-5]\d$/.test(scheduleTime.value));

function scheduleText(value: { schedule: BackupSchedule; scheduleTime: string; scheduleWeekday: number }): string {
  if (value.schedule === "daily") return `每天 ${value.scheduleTime}`;
  if (value.schedule === "weekly") return `每${weekdayLabels[value.scheduleWeekday]} ${value.scheduleTime}`;
  return "未开启";
}

function syncForm(value: EffectiveSettings) {
  settings.value = value;
  autoBackup.value = value.backup.autoBackup;
  retentionCount.value = value.backup.retentionCount;
  schedule.value = value.backup.schedule;
  scheduleTime.value = value.backup.scheduleTime;
  scheduleWeekday.value = value.backup.scheduleWeekday;
  pristineSnapshot.value = policySnapshot();
}

/* ---------- 自动保存：改动即生效，与新版「系统设置」一致 ---------- */

type AutosaveState = "idle" | "saving" | "saved" | "error";
const autosaveState = ref<AutosaveState>("idle");
let autosaveTimer: ReturnType<typeof setTimeout> | undefined;
let savedFlashTimer: ReturnType<typeof setTimeout> | undefined;
let saveQueued = false;

function scheduleAutosave(delay = 600) {
  if (autosaveTimer) clearTimeout(autosaveTimer);
  autosaveTimer = setTimeout(() => {
    autosaveTimer = undefined;
    void savePolicy();
  }, delay);
}

function flushAutosave() {
  if (autosaveTimer) clearTimeout(autosaveTimer);
  autosaveTimer = undefined;
  if (dirty.value) void savePolicy();
}

watch(
  () => policySnapshot(),
  (value) => {
    if (!settings.value || value === pristineSnapshot.value) return;
    scheduleAutosave();
  },
);

async function loadSettingsData() {
  loading.value = true;
  loadError.value = "";
  try {
    const result = await getSettings();
    syncForm(result.settings);
  } catch (error) {
    loadError.value = fileErrorText(error);
  } finally {
    loading.value = false;
  }
}

async function savePolicy() {
  if (!settings.value || !dirty.value) return;
  if (saving.value) {
    saveQueued = true;
    return;
  }
  if (schedule.value !== "off" && !timeValid.value) {
    saveError.value = "定时备份时间必须是 HH:MM";
    autosaveState.value = "error";
    return;
  }
  saving.value = true;
  autosaveState.value = "saving";
  saveError.value = "";
  const sent = policySnapshot();
  try {
    const result = await updateSettings(
      {
        backup: {
          autoBackup: autoBackup.value,
          retentionCount: Math.round(retentionCount.value),
          schedule: schedule.value,
          scheduleTime: scheduleTime.value,
          scheduleWeekday: scheduleWeekday.value,
        },
      },
      authState.csrfToken,
    );
    if (policySnapshot() === sent) {
      syncForm(result.settings);
    } else {
      settings.value = result.settings;
      pristineSnapshot.value = sent;
      saveQueued = true;
    }
    autosaveState.value = "saved";
    if (savedFlashTimer) clearTimeout(savedFlashTimer);
    savedFlashTimer = setTimeout(() => {
      if (autosaveState.value === "saved") autosaveState.value = "idle";
    }, 2200);
  } catch (error) {
    saveError.value = fileErrorText(error);
    autosaveState.value = "error";
  } finally {
    saving.value = false;
    if (saveQueued) {
      saveQueued = false;
      if (dirty.value) scheduleAutosave(200);
    }
  }
}

function selectRetentionPreset(value: number) {
  retentionCustom.value = false;
  retentionCount.value = value;
}

function chooseCustomRetention() {
  retentionCustom.value = true;
}

function setRetention(value: number) {
  retentionCount.value = Math.min(100, Math.max(1, value));
}

/* ---------- 备份列表 ---------- */

const backupsLoading = ref(false);
const backupsError = ref("");
const backupItems = ref<BackupOverviewItem[]>([]);
const totalSize = ref(0);
/** 备份时暂停运行中的应用（推荐：数据库文件在磁盘上处于一致状态）。 */
const pauseApp = ref(true);

const activeItems = computed(() => backupItems.value.filter((item) => item.status !== "uninstalled"));
const orphanItems = computed(() => backupItems.value.filter((item) => item.status === "uninstalled"));
const backupCount = computed(() => backupItems.value.reduce((sum, item) => sum + item.backups.length, 0));
const latestBackup = computed(() => {
  let latest: BackupSummary | null = null;
  for (const item of backupItems.value) {
    const first = item.backups[0];
    if (first && (!latest || first.createdAt > latest.createdAt)) latest = first;
  }
  return latest;
});

async function loadBackups() {
  backupsLoading.value = true;
  backupsError.value = "";
  try {
    const result = await listBackups();
    backupItems.value = result.instances;
    totalSize.value = result.totalSize;
  } catch (error) {
    backupsError.value = apiErrorMessage(error);
  } finally {
    backupsLoading.value = false;
  }
}

async function refreshAll() {
  await Promise.all([loadSettingsData(), loadBackups()]);
}

function sourceLabel(source: BackupSource): string {
  if (source.name === "compose") return "应用配置";
  return source.name.replace(/^mount:/, "");
}

function dataSources(sources: BackupSource[]): BackupSource[] {
  return sources.filter((source) => source.name.startsWith("mount:"));
}

const reasonLabels: Record<string, string> = {
  update: "更新前",
  manual: "手动",
  scheduled: "定时",
  "pre-restore": "恢复前",
};

function reasonLabel(reason: string): string {
  return reasonLabels[reason] ?? (reason || "备份");
}

/* ---------- 应用列表 + 详情（split view） ----------
 * apple-design：split-views.md——层级超过两级（侧栏 → 应用 → 备份）时用「列表 + 详情」两栏，
 * 应用再多也只是左栏变长，每个应用的备份记录在右栏独立滚动；手机上退化为 iOS 式「列表 → 详情」推入。 */

const selectedId = ref("");
/** 手机（≤899px）上是否显示详情页；桌面两栏同时显示，这个值不影响布局。 */
const mobileDetail = ref(false);
const appQuery = ref("");
const detailPane = ref<HTMLElement | null>(null);

const listItems = computed(() => [...activeItems.value, ...orphanItems.value]);
const showAppSearch = computed(() => listItems.value.length > 6);

function filterItems(items: BackupOverviewItem[]): BackupOverviewItem[] {
  const query = appQuery.value.trim().toLowerCase();
  if (!query) return items;
  return items.filter((item) => `${item.name} ${item.appId}`.toLowerCase().includes(query));
}

const filteredActive = computed(() => filterItems(activeItems.value));
const filteredOrphans = computed(() => filterItems(orphanItems.value));
const selectedItem = computed(() => listItems.value.find((item) => item.instanceId === selectedId.value) ?? null);
const selectedIsOrphan = computed(() => selectedItem.value?.status === "uninstalled");

/** 列表刷新后保持当前选中；选中的应用不存在了（例如已删除最后一份备份）就落到第一个。 */
watch(
  listItems,
  (items) => {
    if (!items.some((item) => item.instanceId === selectedId.value)) selectedId.value = items[0]?.instanceId ?? "";
  },
  { immediate: true },
);

function selectApp(id: string) {
  if (selectedId.value !== id) detailPane.value?.scrollTo({ top: 0, behavior: "auto" });
  selectedId.value = id;
  mobileDetail.value = true;
}

/** 列表里用 ↑ / ↓ 切换应用（macOS 列表的标准键盘操作）。 */
function onListKeydown(event: KeyboardEvent) {
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
  event.preventDefault();
  const items = [...filteredActive.value, ...filteredOrphans.value];
  const index = items.findIndex((item) => item.instanceId === selectedId.value);
  const next = items[Math.min(items.length - 1, Math.max(0, index + (event.key === "ArrowDown" ? 1 : -1)))];
  if (!next) return;
  selectedId.value = next.instanceId;
  void nextTick(() => document.getElementById(`tm-row-${next.instanceId}`)?.focus());
}

function lastBackupText(item: BackupOverviewItem): string {
  const first = item.backups[0];
  if (!first) return "还没有备份";
  return `${item.backups.length} 份 · 最近 ${formatDateTime(first.createdAt)}`;
}

function isCustomApp(item: BackupOverviewItem): boolean {
  return item.source === "custom";
}

const statusLabels: Record<string, string> = {
  running: "运行中",
  stopped: "已停止",
  deploying: "部署中",
  pending: "等待部署",
  failed: "失败",
  uninstalled: "已卸载",
};

function badgeClass(status: string): string {
  if (status === "running") return "set-badge--ok";
  if (status === "failed") return "set-badge--danger";
  if (status === "deploying" || status === "pending") return "set-badge--warn";
  return "";
}

/* ---------- 操作：立即备份 / 恢复 / 删除 ---------- */

type BusyKind = "backup" | "restore" | "delete";
/** 进行中的操作：同一时间只允许一个（后端的任务也是逐个执行的）。 */
const busy = ref<{ instanceId: string; kind: BusyKind; backupId?: string } | null>(null);
const confirmRestore = ref<{ item: BackupOverviewItem; backup: BackupSummary } | null>(null);
const confirmDelete = ref<{ item: BackupOverviewItem; backup: BackupSummary } | null>(null);
let disposed = false;

function busyLabel(kind: BusyKind): string {
  return kind === "backup" ? "正在备份…" : kind === "restore" ? "正在恢复…" : "正在删除…";
}

async function waitTask(taskId: string): Promise<{ status: string; error: string }> {
  const started = Date.now();
  let failures = 0;
  while (!disposed && Date.now() - started < 60 * 60_000) {
    const detail = await getTaskDetail(taskId).catch(() => null);
    if (detail && isTerminalStatus(detail.status)) return { status: detail.status, error: detail.errorMessage || "" };
    failures = detail ? 0 : failures + 1;
    if (failures > 5) return { status: "unknown", error: "无法读取任务状态" };
    await new Promise((resolve) => setTimeout(resolve, 800));
  }
  return { status: "timeout", error: "任务仍在后台执行" };
}

async function runBackup(item: BackupOverviewItem) {
  if (busy.value) return;
  busy.value = { instanceId: item.instanceId, kind: "backup" };
  try {
    const response = await createBackup(item.instanceId, { stopApp: pauseApp.value, csrfToken: authState.csrfToken });
    const result = await waitTask(response.taskId);
    if (result.status === "succeeded") message.success(`已备份「${item.name}」`);
    else message.error(`备份「${item.name}」未完成：${result.error || result.status}`);
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    busy.value = null;
    await loadBackups();
  }
}

async function runRestore() {
  const target = confirmRestore.value;
  if (!target || busy.value) return;
  confirmRestore.value = null;
  busy.value = { instanceId: target.item.instanceId, kind: "restore", backupId: target.backup.id };
  try {
    const response = await restoreBackup(target.item.instanceId, target.backup.id, authState.csrfToken);
    const result = await waitTask(response.taskId);
    if (result.status === "succeeded") message.success(`「${target.item.name}」已恢复到 ${formatDateTime(target.backup.createdAt)} 的备份`);
    else message.error(`恢复未完成：${result.error || result.status}`);
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    busy.value = null;
    await Promise.all([loadBackups(), refreshInstances().catch(() => undefined)]);
  }
}

async function runDelete() {
  const target = confirmDelete.value;
  if (!target || busy.value) return;
  confirmDelete.value = null;
  busy.value = { instanceId: target.item.instanceId, kind: "delete", backupId: target.backup.id };
  try {
    await deleteBackup(target.item.instanceId, target.backup.id, authState.csrfToken);
    message.success("备份已删除");
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    busy.value = null;
    await loadBackups();
  }
}

function canRestore(item: BackupOverviewItem, snap: BackupSummary): boolean {
  return item.status !== "uninstalled" && dataSources(snap.sources).length > 0;
}

function restoreTitle(item: BackupOverviewItem, snap: BackupSummary): string {
  if (item.status === "uninstalled") return "应用已卸载，重新部署后才能恢复";
  if (!dataSources(snap.sources).length) return "这份备份只包含应用配置，没有数据目录可恢复";
  return "从这份备份恢复数据";
}

/* ---------- 交互 ---------- */

function selectSection(id: SectionId) {
  activeSection.value = id;
}

async function scrollToTop() {
  await Promise.resolve();
  canvas.value?.scrollTo({ top: 0, behavior: "auto" });
  scrolled.value = false;
}

function onScroll(event: Event) {
  const next = (event.target as HTMLElement).scrollTop > 4;
  if (next !== scrolled.value) scrolled.value = next;
}

const copiedKey = ref("");
let copyTimer: ReturnType<typeof setTimeout> | undefined;

async function copyValue(value: string) {
  if (!value) return;
  try {
    await navigator.clipboard.writeText(value);
    copiedKey.value = value;
    message.success("已复制到剪贴板");
    if (copyTimer) clearTimeout(copyTimer);
    copyTimer = setTimeout(() => (copiedKey.value = ""), 1600);
  } catch {
    message.error("无法访问剪贴板，请手动选择复制");
  }
}

function goSettings() {
  void router.push("/settings");
}

function goStore() {
  void router.push("/store");
}

function onKeydown(event: KeyboardEvent) {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
    event.preventDefault();
    flushAutosave();
    return;
  }
  if (event.key !== "Escape") return;
  if (confirmRestore.value || confirmDelete.value) {
    event.stopPropagation();
    confirmRestore.value = null;
    confirmDelete.value = null;
  }
}

watch(activeSection, () => {
  flushAutosave();
  mobileDetail.value = false;
  void scrollToTop();
});

onMounted(() => {
  void refreshAll();
  window.addEventListener("keydown", onKeydown, true);
});

onBeforeUnmount(() => {
  flushAutosave();
  disposed = true;
  if (copyTimer) clearTimeout(copyTimer);
  if (savedFlashTimer) clearTimeout(savedFlashTimer);
  window.removeEventListener("keydown", onKeydown, true);
});
</script>

<template>
  <div class="ac-page tm-page">
    <h1 class="sr-only">备份</h1>
    <div class="ac-panel tm-window window-split">
      <header class="ac-header tm-window__header">
        <WindowControls variant="back" />
        <div class="ac-title">备份</div>
      </header>

      <aside class="tm-sidebar window-sidebar" aria-label="备份导航">
        <div class="window-sidebar__top">
          <WindowControls />
        </div>

        <div class="window-sidebar__body">
          <div class="window-sidebar__section">
            <div class="window-sidebar__heading">备份</div>
            <div class="window-sidebar__list" role="tablist" aria-label="备份分组">
              <button
                v-for="item in sections"
                :key="item.id"
                class="set-nav__item"
                :class="{ 'is-active': activeSection === item.id }"
                type="button"
                role="tab"
                :aria-selected="activeSection === item.id"
                @click="selectSection(item.id)"
              >
                <span class="set-nav__icon" :class="`tm-nav-icon--${item.tone}`">
                  <component :is="item.icon" :size="12" :stroke-width="2.2" aria-hidden="true" />
                </span>
                <span class="set-nav__label">{{ item.label }}</span>
                <span v-if="item.id === 'apps'" class="set-nav__count">{{ backupCount }}</span>
              </button>
            </div>
          </div>

          <div class="window-sidebar__section window-sidebar__section--links">
            <div class="window-sidebar__heading">前往</div>
            <div class="window-sidebar__list">
              <button class="set-nav__item" type="button" aria-label="前往系统设置" title="前往系统设置" @click="goSettings">
                <span class="set-nav__icon tm-nav-icon--settings">
                  <SettingsIcon :size="12" :stroke-width="2.2" aria-hidden="true" />
                </span>
                <span class="set-nav__label">系统设置</span>
              </button>
            </div>
          </div>

          <div class="window-sidebar__foot">
            <span class="window-sidebar__status" :class="{ 'is-ok': pristine.schedule !== 'off' || pristine.autoBackup }">
              <i aria-hidden="true" />
              {{ pristine.schedule !== "off" ? `定时备份 · ${scheduleText(pristine)}` : pristine.autoBackup ? "更新前自动备份" : "自动备份已关闭" }}
            </span>
            <span v-if="latestBackup">最近备份 {{ formatDateTime(latestBackup.createdAt) }}</span>
          </div>
        </div>
      </aside>

      <main class="tm-main window-pane">
        <header class="window-toolbar tm-toolbar" :class="{ 'is-scrolled': scrolled }">
          <div class="window-toolbar__lead">
            <span class="window-toolbar__title">{{ sections.find((item) => item.id === activeSection)?.label }}</span>
          </div>
          <div class="window-toolbar__actions">
            <button v-if="activeSection === 'apps'" class="fm-icon-btn" type="button" aria-label="刷新备份列表" title="刷新" :disabled="backupsLoading" @click="loadBackups">
              <RefreshCw :size="16" :class="{ 'set-spin': backupsLoading }" />
            </button>
            <Transition v-else name="set-fade" mode="out-in">
              <span v-if="autosaveState === 'saving'" key="saving" class="set-autosave" role="status">
                <RefreshCw :size="12" class="set-spin" aria-hidden="true" />正在保存…
              </span>
              <span v-else-if="autosaveState === 'saved'" key="saved" class="set-autosave" role="status">
                <Check :size="12" :stroke-width="2.6" aria-hidden="true" />已保存
              </span>
              <button v-else-if="autosaveState === 'error'" key="error" class="set-autosave set-autosave--error" type="button" @click="flushAutosave">
                <ShieldAlert :size="12" aria-hidden="true" />保存失败，点击重试
              </button>
            </Transition>
          </div>
        </header>

        <div ref="canvas" class="set-canvas tm-canvas" :class="{ 'is-split': activeSection === 'apps' && !loadError }" @scroll.passive="onScroll">
          <div v-if="loadError" class="set-canvas__inner">
            <div class="set-alert">
              <ShieldAlert :size="16" aria-hidden="true" />
              <div>
                <strong>暂时无法读取备份设置</strong>
                <p>{{ loadError }}</p>
              </div>
              <button class="set-btn set-btn--ghost" type="button" @click="refreshAll"><RefreshCw :size="13" /> 重试</button>
            </div>
          </div>

          <div v-else-if="loading && !settings" class="fm-empty">
            <span class="fm-empty__art fm-empty__art--loading"><RefreshCw :size="22" class="set-spin" /></span>
            <strong>正在读取备份设置…</strong>
          </div>

          <div v-else class="set-canvas__inner">
            <Transition name="section-swap" mode="out-in">
              <!-- 概览与策略 -->
              <section v-if="activeSection === 'overview'" key="overview" class="set-section" aria-labelledby="tm-h-overview">
                <div class="tm-head">
                  <span class="tm-head__mark" aria-hidden="true"><History :size="34" :stroke-width="2.1" /></span>
                  <div class="tm-head__copy">
                    <h2 id="tm-h-overview" class="tm-head__title">时间机器</h2>
                    <p class="tm-head__status" :class="{ 'is-off': pristine.schedule === 'off' && !pristine.autoBackup }">
                      <i aria-hidden="true" />
                      <template v-if="pristine.schedule !== 'off'">定时备份 · {{ scheduleText(pristine) }} · 每个应用保留 {{ pristine.retentionCount }} 份</template>
                      <template v-else-if="pristine.autoBackup">更新应用前自动备份 · 每个应用保留 {{ pristine.retentionCount }} 份</template>
                      <template v-else>自动备份已关闭</template>
                    </p>
                    <p class="tm-head__sub">
                      {{ latestBackup ? `最近一次备份：${formatDateTime(latestBackup.createdAt)} · 共 ${backupCount} 份，占用 ${formatBytes(totalSize)}` : "还没有任何备份。可以在「应用备份」里立即备份一个应用。" }}
                    </p>
                  </div>
                </div>

                <div class="set-group">
                  <div class="set-card">
                    <div class="set-row-item has-copy">
                      <span class="set-row-item__label">备份位置</span>
                      <span class="set-row-item__value is-mono" :title="backupDir || '—'">{{ backupDir || "—" }}</span>
                      <button class="set-copy" type="button" aria-label="复制备份目录" :disabled="!backupDir" :title="copiedKey === backupDir ? '已复制' : '复制路径'" @click="copyValue(backupDir)">
                        <Check v-if="copiedKey === backupDir" :size="13" />
                        <Copy v-else :size="13" />
                      </button>
                    </div>
                    <div class="set-row-item">
                      <span class="set-row-item__label">已有备份</span>
                      <span class="set-row-item__value">{{ backupCount }} 份 · {{ formatBytes(totalSize) }}</span>
                    </div>
                  </div>
                </div>

                <div v-if="saveError" class="set-banner set-banner--error" role="alert">
                  <ShieldAlert :size="16" aria-hidden="true" />
                  <span class="set-banner__copy">
                    <strong>无法保存备份策略</strong>
                    <span>{{ saveError }}</span>
                  </span>
                </div>

                <div class="set-group">
                  <div class="set-group__title">定时备份</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        频率
                        <small>按时备份所有已安装的应用，面板本地时间。</small>
                      </span>
                      <div class="set-segmented" role="radiogroup" aria-label="定时备份频率">
                        <button
                          v-for="option in scheduleOptions"
                          :key="option.id"
                          class="set-seg"
                          :class="{ 'is-active': schedule === option.id }"
                          type="button"
                          role="radio"
                          :aria-checked="schedule === option.id"
                          @click="schedule = option.id"
                        >
                          {{ option.label }}
                        </button>
                      </div>
                    </div>
                    <div v-if="schedule === 'weekly'" class="set-row-item">
                      <span class="set-row-item__label">星期</span>
                      <div class="set-segmented" role="radiogroup" aria-label="每周备份的星期">
                        <button
                          v-for="day in weekdayOrder"
                          :key="day"
                          class="set-seg"
                          :class="{ 'is-active': scheduleWeekday === day }"
                          type="button"
                          role="radio"
                          :aria-checked="scheduleWeekday === day"
                          @click="scheduleWeekday = day"
                        >
                          {{ weekdayLabels[day].slice(1) }}
                        </button>
                      </div>
                    </div>
                    <div v-if="schedule !== 'off'" class="set-row-item">
                      <span class="set-row-item__label">时间</span>
                      <input v-model="scheduleTime" class="set-time" type="time" aria-label="定时备份时间" />
                    </div>
                  </div>
                  <p class="set-group__foot">
                    定时备份期间会短暂暂停运行中的应用，让数据库文件处于一致状态，备份完成后自动启动。建议安排在夜间。
                  </p>
                </div>

                <div class="set-group">
                  <div class="set-group__title">备份策略</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        更新前自动备份
                        <small>更新应用前先备份，更新失败时自动回滚到更新前。</small>
                      </span>
                      <NSwitch v-model:value="autoBackup" size="small" aria-label="更新前自动备份" />
                    </div>
                    <div class="set-row-item set-row-item--wrap">
                      <span class="set-row-item__label">
                        每个应用保留份数
                        <small>每次备份后自动删除最旧的备份；「恢复前」的安全备份也计入。</small>
                      </span>
                      <div class="set-row-item__control">
                        <div class="set-segmented" role="group" aria-label="每个应用保留份数">
                          <button
                            v-for="preset in retentionPresets"
                            :key="preset"
                            class="set-seg"
                            :class="{ 'is-active': !retentionShowStepper && retentionCount === preset }"
                            type="button"
                            :aria-pressed="!retentionShowStepper && retentionCount === preset"
                            @click="selectRetentionPreset(preset)"
                          >
                            {{ preset }} 份
                          </button>
                          <button
                            class="set-seg"
                            :class="{ 'is-active': retentionShowStepper }"
                            type="button"
                            :aria-pressed="retentionShowStepper"
                            @click="chooseCustomRetention"
                          >
                            自定义
                          </button>
                        </div>
                        <div v-if="retentionShowStepper" class="tm-stepper" role="group" aria-label="自定义保留份数">
                          <span class="tm-stepper__value" aria-live="polite">{{ retentionCount }} 份</span>
                          <span class="tm-stepper__buttons">
                            <button class="tm-stepper__btn" type="button" aria-label="减少份数" :disabled="retentionCount <= 1" @click="setRetention(retentionCount - 1)">
                              <Minus :size="13" :stroke-width="2.4" aria-hidden="true" />
                            </button>
                            <button class="tm-stepper__btn" type="button" aria-label="增加份数" :disabled="retentionCount >= 100" @click="setRetention(retentionCount + 1)">
                              <Plus :size="13" :stroke-width="2.4" aria-hidden="true" />
                            </button>
                          </span>
                        </div>
                      </div>
                    </div>
                  </div>
                  <p class="set-group__foot">与系统设置中的「备份与恢复」同步。</p>
                </div>
              </section>

              <!-- 应用备份：左栏应用列表 + 右栏所选应用的备份详情（split view） -->
              <section v-else key="apps" class="tm-split" :class="{ 'is-detail': mobileDetail }" aria-labelledby="tm-h-apps">
                <h2 id="tm-h-apps" class="sr-only">应用备份</h2>

                <div v-if="backupsError" class="set-banner set-banner--error tm-split__notice" role="alert">
                  <ShieldAlert :size="16" aria-hidden="true" />
                  <span class="set-banner__copy">
                    <strong>无法读取备份</strong>
                    <span>{{ backupsError }}</span>
                  </span>
                  <button class="set-btn set-btn--ghost" type="button" @click="loadBackups">重试</button>
                </div>

                <div v-if="backupsLoading && !backupItems.length" class="tm-split__full">
                  <div class="fm-empty fm-empty--compact">
                    <span class="fm-empty__art fm-empty__art--loading"><RefreshCw :size="20" class="set-spin" /></span>
                    <strong>正在读取备份…</strong>
                  </div>
                </div>

                <div v-else-if="!listItems.length" class="tm-split__full">
                  <div class="set-card set-empty tm-empty">
                    <div class="tm-empty__icon" aria-hidden="true"><AppIcon id="app-store" :size="40" alt="" /></div>
                    <strong>还没有部署任何应用</strong>
                    <span>部署应用后，可以在这里备份并恢复它的数据。</span>
                    <button class="set-btn set-btn--primary" type="button" @click="goStore">前往 App Store</button>
                  </div>
                </div>

                <template v-else>
                  <!-- 左栏：应用列表（应用再多也只在这一栏里滚动） -->
                  <nav class="tm-list" aria-label="应用列表">
                    <label v-if="showAppSearch" class="window-search tm-list__search">
                      <Search :size="13" class="window-search__icon" aria-hidden="true" />
                      <input v-model="appQuery" type="search" class="window-search__input" placeholder="搜索应用" aria-label="搜索应用" />
                    </label>

                    <template v-if="filteredActive.length">
                      <div class="tm-list__heading">已安装 · {{ filteredActive.length }}</div>
                      <button
                        v-for="item in filteredActive"
                        :id="`tm-row-${item.instanceId}`"
                        :key="item.instanceId"
                        class="tm-row"
                        :class="{ 'is-selected': item.instanceId === selectedId }"
                        type="button"
                        :aria-current="item.instanceId === selectedId ? 'true' : undefined"
                        @click="selectApp(item.instanceId)"
                        @keydown="onListKeydown"
                      >
                        <span class="tm-row__icon">
                          <AppIcon :id="item.appId" :instance="isCustomApp(item) ? item.instanceId : ''" :size="28" :alt="item.name" />
                        </span>
                        <span class="tm-row__copy">
                          <span class="tm-row__name">{{ item.name }}</span>
                          <span class="tm-row__meta">{{ lastBackupText(item) }}</span>
                        </span>
                        <RefreshCw v-if="busy?.instanceId === item.instanceId" :size="12" class="set-spin tm-row__busy" aria-label="正在处理" />
                        <i v-else class="tm-row__dot" :class="`is-${item.status}`" :title="statusLabels[item.status] ?? item.status" aria-hidden="true" />
                        <span class="sr-only">{{ statusLabels[item.status] ?? item.status }}</span>
                      </button>
                    </template>

                    <template v-if="filteredOrphans.length">
                      <div class="tm-list__heading">已卸载 · {{ filteredOrphans.length }}</div>
                      <button
                        v-for="item in filteredOrphans"
                        :id="`tm-row-${item.instanceId}`"
                        :key="item.instanceId"
                        class="tm-row is-orphan"
                        :class="{ 'is-selected': item.instanceId === selectedId }"
                        type="button"
                        :aria-current="item.instanceId === selectedId ? 'true' : undefined"
                        @click="selectApp(item.instanceId)"
                        @keydown="onListKeydown"
                      >
                        <span class="tm-row__icon">
                          <AppIcon :id="item.appId" :instance="isCustomApp(item) ? item.instanceId : ''" :size="28" :alt="item.name" />
                        </span>
                        <span class="tm-row__copy">
                          <span class="tm-row__name">{{ item.name }}</span>
                          <span class="tm-row__meta">{{ lastBackupText(item) }}</span>
                        </span>
                      </button>
                    </template>

                    <p v-if="!filteredActive.length && !filteredOrphans.length" class="tm-list__empty">没有匹配“{{ appQuery.trim() }}”的应用</p>

                    <div class="tm-list__foot">
                      {{ listItems.length }} 个应用 · {{ backupCount }} 份备份 · {{ formatBytes(totalSize) }}
                    </div>
                  </nav>

                  <!-- 右栏：所选应用的详情 -->
                  <div v-if="selectedItem" ref="detailPane" class="tm-detail">
                    <div class="tm-detail__inner">
                      <button class="tm-detail__back" type="button" @click="mobileDetail = false">
                        <ChevronLeft :size="18" :stroke-width="2.4" aria-hidden="true" />全部应用
                      </button>

                      <div class="tm-detail__head">
                        <span class="tm-detail__icon">
                          <AppIcon :id="selectedItem.appId" :instance="isCustomApp(selectedItem) ? selectedItem.instanceId : ''" :size="44" :alt="selectedItem.name" />
                        </span>
                        <div class="tm-detail__copy">
                          <span class="tm-app__name">
                            <span class="tm-detail__title">{{ selectedItem.name }}</span>
                            <span class="set-badge" :class="badgeClass(selectedItem.status)"><i aria-hidden="true" />{{ statusLabels[selectedItem.status] ?? selectedItem.status }}</span>
                          </span>
                          <span class="tm-app__meta">
                            {{ selectedItem.backups.length ? `${selectedItem.backups.length} 份备份 · 共 ${formatBytes(selectedItem.totalSize)}` : "还没有备份" }}
                          </span>
                        </div>
                        <button
                          v-if="!selectedIsOrphan"
                          class="set-btn set-btn--ghost tm-app__action"
                          type="button"
                          :disabled="Boolean(busy) || Boolean(selectedItem.scopeError)"
                          @click="runBackup(selectedItem)"
                        >
                          <RefreshCw v-if="busy?.instanceId === selectedItem.instanceId && busy.kind === 'backup'" :size="13" class="set-spin" />
                          <Archive v-else :size="13" />
                          {{ busy?.instanceId === selectedItem.instanceId && busy.kind === "backup" ? "正在备份…" : "立即备份" }}
                        </button>
                      </div>

                      <div v-if="selectedIsOrphan" class="set-banner set-banner--warn">
                        <Info :size="16" aria-hidden="true" />
                        <span class="set-banner__copy">
                          <strong>应用已卸载</strong>
                          <span>重新部署后无法直接恢复这些备份，可以下载后手动还原。</span>
                        </span>
                      </div>

                      <div v-else class="set-group">
                        <div class="set-group__title">备份范围</div>
                        <div class="set-card">
                          <div class="set-row-item tm-scope">
                            <span v-if="selectedItem.scopeError" class="tm-app__meta is-warn">{{ selectedItem.scopeError }}</span>
                            <div v-else class="tm-app__paths">
                              <span
                                v-for="source in selectedItem.scope"
                                :key="source.name"
                                class="tm-path-chip"
                                :title="source.name === 'compose' ? '端口、挂载、环境变量等应用配置' : source.hostPath"
                              >
                                <strong>{{ sourceLabel(source) }}</strong>
                                <span v-if="source.name !== 'compose'">{{ source.hostPath }}</span>
                              </span>
                              <span v-if="!dataSources(selectedItem.scope).length" class="tm-app__hint">应用模板未声明数据目录，只备份应用配置</span>
                            </div>
                          </div>
                          <div class="set-row-item tm-pause">
                            <span class="set-row-item__label">
                              备份时暂停应用
                              <small>推荐开启：数据库在磁盘上处于一致状态，备份完成后自动启动。</small>
                            </span>
                            <NSwitch v-model:value="pauseApp" size="small" aria-label="备份时暂停应用" />
                          </div>
                        </div>
                      </div>

                      <div class="set-group">
                        <div class="set-group__title set-group__title--split">
                          <span>备份记录</span>
                          <span v-if="selectedItem.backups.length" class="set-group__meta">{{ selectedItem.backups.length }} 份</span>
                        </div>
                        <div class="set-card tm-snaps">
                          <div v-if="!selectedItem.backups.length" class="tm-snap tm-snap--empty">还没有备份，点「立即备份」创建第一份。</div>
                          <div
                            v-for="snap in selectedItem.backups"
                            :key="snap.id"
                            class="tm-snap"
                            :class="{ 'is-busy': busy?.backupId === snap.id }"
                          >
                            <span class="tm-snap__when">
                              <strong>{{ formatDateTime(snap.createdAt) }}</strong>
                              <em class="tm-snap__reason" :class="`is-${snap.reason}`">{{ reasonLabel(snap.reason) }}</em>
                            </span>
                            <span class="tm-snap__meta">
                              v{{ snap.appVersion || "—" }} · {{ snap.fileCount }} 个文件 · {{ formatBytes(snap.archiveSize) }}
                            </span>
                            <span v-if="busy?.backupId === snap.id" class="tm-snap__busy"><RefreshCw :size="12" class="set-spin" />{{ busyLabel(busy.kind) }}</span>
                            <span v-else class="tm-snap__actions">
                              <button
                                v-if="!selectedIsOrphan"
                                class="fm-icon-btn"
                                type="button"
                                :title="restoreTitle(selectedItem, snap)"
                                :aria-label="`恢复 ${formatDateTime(snap.createdAt)} 的备份`"
                                :disabled="Boolean(busy) || !canRestore(selectedItem, snap)"
                                @click="confirmRestore = { item: selectedItem, backup: snap }"
                              >
                                <RotateCcw :size="14" />
                              </button>
                              <a class="fm-icon-btn" :href="backupDownloadUrl(selectedItem.instanceId, snap.id)" download title="下载 .tar.gz" :aria-label="`下载 ${formatDateTime(snap.createdAt)} 的备份`">
                                <Download :size="14" />
                              </a>
                              <button
                                class="fm-icon-btn tm-snap__delete"
                                type="button"
                                title="删除"
                                :aria-label="`删除 ${formatDateTime(snap.createdAt)} 的备份`"
                                :disabled="Boolean(busy)"
                                @click="confirmDelete = { item: selectedItem, backup: snap }"
                              >
                                <Trash2 :size="14" />
                              </button>
                            </span>
                          </div>
                        </div>
                        <p class="set-group__foot set-group__foot--icon">
                          <CalendarClock :size="12" aria-hidden="true" />
                          <span>恢复只覆盖数据目录，端口、挂载等应用配置保持不变；恢复前会自动备份当前数据，可用它撤销恢复。镜像与容器由 Docker 管理，不在备份范围内。</span>
                        </p>
                      </div>
                    </div>
                  </div>
                </template>
              </section>
            </Transition>
          </div>
        </div>
      </main>
    </div>

    <!-- 恢复确认 -->
    <Teleport to="body">
      <Transition name="fm-sheet">
        <div v-if="confirmRestore" class="fm-scrim fm-scrim--front" @click.self="confirmRestore = null">
          <div class="fm-sheet fm-sheet--confirm tm-confirm" role="alertdialog" aria-modal="true" aria-labelledby="tm-restore-title" aria-describedby="tm-restore-desc">
            <span class="fm-sheet__icon fm-sheet__icon--amber tm-confirm__icon" aria-hidden="true"><RotateCcw :size="24" /></span>
            <h2 id="tm-restore-title" class="fm-sheet__title">从备份恢复「{{ confirmRestore.item.name }}」？</h2>
            <p id="tm-restore-desc" class="fm-sheet__desc">
              将{{ confirmRestore.item.status === "running" ? "停止应用，" : "" }}用 {{ formatDateTime(confirmRestore.backup.createdAt) }} 的备份覆盖数据目录：
              <strong>{{ dataSources(confirmRestore.backup.sources).map(sourceLabel).join("、") }}</strong>。
              当前数据会先自动备份一份「恢复前」备份。
            </p>
            <p v-if="confirmRestore.backup.appVersion && confirmRestore.backup.appVersion !== confirmRestore.item.templateVersion" class="fm-sheet__error">
              这份备份来自版本 {{ confirmRestore.backup.appVersion }}，当前是 {{ confirmRestore.item.templateVersion }}，旧数据可能需要应用自行迁移。
            </p>
            <div class="fm-sheet__actions">
              <button class="set-btn set-btn--ghost" type="button" @click="confirmRestore = null">取消</button>
              <button class="set-btn set-btn--danger" type="button" @click="runRestore">恢复</button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- 删除确认 -->
    <Teleport to="body">
      <Transition name="fm-sheet">
        <div v-if="confirmDelete" class="fm-scrim fm-scrim--front" @click.self="confirmDelete = null">
          <div class="fm-sheet fm-sheet--confirm" role="alertdialog" aria-modal="true" aria-labelledby="tm-delete-title" aria-describedby="tm-delete-desc">
            <span class="fm-sheet__icon fm-sheet__icon--red" aria-hidden="true"><Trash2 :size="24" /></span>
            <h2 id="tm-delete-title" class="fm-sheet__title">删除这份备份？</h2>
            <p id="tm-delete-desc" class="fm-sheet__desc">
              「{{ confirmDelete.item.name }}」{{ formatDateTime(confirmDelete.backup.createdAt) }} 的备份（{{ formatBytes(confirmDelete.backup.archiveSize) }}）会被永久删除，无法撤销。
            </p>
            <div class="fm-sheet__actions">
              <button class="set-btn set-btn--ghost" type="button" @click="confirmDelete = null">取消</button>
              <button class="set-btn set-btn--danger" type="button" @click="runDelete">删除</button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>
