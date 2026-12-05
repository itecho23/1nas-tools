<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NInput, NInputNumber, NModal, NSwitch, useMessage, type InputNumberProps, type InputProps } from "naive-ui";
import {
  Archive,
  Check,
  ChevronRight,
  Copy,
  Download,
  HardDrive,
  Info,
  Minus,
  Palette,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Shield,
  ShieldAlert,
  Upload,
  X,
  ArrowDownToLine,
  ExternalLink,
} from "lucide-vue-next";
import {
  ApiError,
  ackModeChange,
  apiErrorMessage,
  checkPanelUpdate,
  fileErrorText,
  getCatalogSource,
  getPanelUpdate,
  getSettings,
  getUpdateHistory,
  refreshCatalog,
  updateSettings,
  uploadUpdatePackage,
  type CatalogSourceStatus,
  type PanelUpdateStatus,
  type EffectiveSettings,
  type HostInstallInfo,
  type SettingsRoot,
  type UpdateRecord,
  type UpdateState,
} from "@/api/client";
import WindowControls from "@/components/WindowControls.vue";
import { useSelfUpdate } from "@/composables/useSelfUpdate";
import { authState } from "@/stores/auth";
import { hostState, refreshHostData } from "@/stores/host";
import { VISIBLE_THEME_MODES, type ThemeMode } from "@/theme-mode";
import {
  UPDATE_ACTIONS,
  UPDATE_STEPS,
  autoUpdateReasonText,
  installModeText,
  isTerminalPhase,
  phaseStepIndex,
  phaseText,
  resultText,
  triggerText,
  updateResultText,
} from "@/lib/updateText";
import { formatBytes, formatDateTime } from "@/utils/format";

type SectionId = "about" | "updates" | "appearance" | "access" | "storage" | "backup";
type SectionIcon = typeof Info;

const route = useRoute();
const router = useRouter();
const message = useMessage();

const loading = ref(true);
const loadError = ref("");
const saving = ref(false);
const saveError = ref("");
const savedAt = ref("");
const restartRequired = ref(false);
const loaded = ref<EffectiveSettings | null>(null);
const activeSection = ref<SectionId>("about");
const rootsError = ref("");
const scrolled = ref(false);
const searchQuery = ref("");
const searchInput = ref<HTMLInputElement | null>(null);
const scrollArea = ref<HTMLElement | null>(null);

const form = reactive({
  requireAuth: true,
  autoLockMinutes: 15,
  autoBackup: true,
  retentionCount: 3,
  roots: [] as SettingsRoot[],
  updatesEnabled: true,
  checkIntervalHours: 6,
  mirrors: [] as string[],
  downloadMirrors: [] as string[],
  autoUpdateEnabled: false,
  autoUpdateStart: "03:00",
  autoUpdateEnd: "05:00",
});

/* ---------- 导航元数据：macOS 系统设置式的 Squircle 图标分组 ---------- */

interface SectionMeta {
  id: SectionId;
  label: string;
  summary: string;
  icon: SectionIcon;
  keywords: string;
}

const sections: SectionMeta[] = [
  { id: "about", label: "关于本机", summary: "设备身份、运行状态与目录位置", icon: Info, keywords: "版本 系统 主机 设备 docker 地址 端口 目录 安装 更新" },
  { id: "updates", label: "软件更新", summary: "面板新版本、应用目录与更新源", icon: ArrowDownToLine, keywords: "更新 升级 版本 目录 商城 镜像 签名 github 下载 检查" },
  { id: "appearance", label: "外观与主题", summary: "深色外观与主题偏好", icon: Palette, keywords: "深色 浅色 黑色 白色 系统 亮度 显示 主题 外观" },
  { id: "access", label: "访问与安全", summary: "登录认证、自动锁定与会话防护", icon: Shield, keywords: "登录 密码 认证 锁定 会话 安全 csrf 管理员" },
  { id: "storage", label: "存储与文件目录", summary: "数据目录、备份目录与文件页可访问范围", icon: HardDrive, keywords: "磁盘 文件夹 路径 数据 备份 只读 读写 目录 存储 文件" },
  { id: "backup", label: "备份与恢复", summary: "更新前自动归档与历史版本保留", icon: Archive, keywords: "备份 恢复 归档 保留 份数 更新 版本 时光机" },
];

function labelFor(id: SectionId): string {
  return sections.find((item) => item.id === id)?.label ?? "";
}

/** 搜索命中的分组集合；空查询时返回全部。 */
const matchedSectionIds = computed<Set<SectionId>>(() => {
  const query = searchQuery.value.trim().toLowerCase();
  if (!query) return new Set(sections.map((item) => item.id));
  return new Set(
    sections
      .filter((item) => `${item.label} ${item.summary} ${item.keywords}`.toLowerCase().includes(query))
      .map((item) => item.id),
  );
});

const visibleSections = computed(() => sections.filter((item) => matchedSectionIds.value.has(item.id)));
const searching = computed(() => searchQuery.value.trim().length > 0);
const noMatches = computed(() => searching.value && visibleSections.value.length === 0);

function highlight(label: string): { text: string; hit: boolean }[] {
  const query = searchQuery.value.trim();
  if (!query) return [{ text: label, hit: false }];
  const index = label.toLowerCase().indexOf(query.toLowerCase());
  if (index < 0) return [{ text: label, hit: false }];
  return [
    { text: label.slice(0, index), hit: false },
    { text: label.slice(index, index + query.length), hit: true },
    { text: label.slice(index + query.length), hit: false },
  ].filter((part) => part.text.length > 0);
}

function selectSection(id: SectionId) {
  activeSection.value = id;
}

function isSectionId(value: unknown): value is SectionId {
  return typeof value === "string" && sections.some((item) => item.id === value);
}

/** 其他窗口可以直接打开某个分组（例如文件页的「管理文件目录」跳到 ?section=storage）。 */
watch(
  () => route.query.section,
  (value) => {
    if (isSectionId(value)) activeSection.value = value;
  },
  { immediate: true },
);

/* ---------- macOS 文本框与步进数值框（行内控件统一 28px 高、6px 圆角） ---------- */

const fieldTheme: InputProps["themeOverrides"] = {
  heightSmall: "28px",
  borderRadius: "6px",
  paddingSmall: "0 8px",
  fontSizeSmall: "13px",
};

const stepperTheme: InputNumberProps["themeOverrides"] = {
  peers: { Input: { ...fieldTheme, paddingSmall: "0 0 0 8px" } },
};

/* ---------- 数据装载 ---------- */

const modeOptions: { label: string; value: SettingsRoot["mode"] }[] = [
  { label: "可读写", value: "rw" },
  { label: "只读", value: "ro" },
];

/**
 * 关于本机的概览行：版本已经写在头部，这里只给头部没有的事实（部署方式、监听地址）。
 * apple-design：layout.md › Visual hierarchy「Group related items」——地址与端口合成一行。
 */
const overviewFacts = computed(() => {
  const panel = loaded.value?.panel;
  const mode = installInfo.value?.mode || hostPaths.value?.installMode || "";
  const address = panel?.bindAddress ? `${panel.bindAddress}${panel.port ? `:${panel.port}` : ""}` : panel?.port ? `端口 ${panel.port}` : "—";
  return [
    { label: "部署方式", value: mode ? installModeText(mode) : "未识别" },
    { label: "监听地址", value: address },
  ];
});

const panelVersion = computed(() => loaded.value?.panel.version || authState.version || "");
const readOnlyCount = computed(() => form.roots.filter((root) => root.mode === "ro").length);
const readWriteCount = computed(() => form.roots.filter((root) => root.mode === "rw").length);
const username = computed(() => authState.user?.username || "管理员");
const userInitial = computed(() => (username.value.trim().slice(0, 1) || "A").toUpperCase());

/** 设备身份芯片：OS / 架构 / 容器状态，来自已有的 hostState 快照。 */
const hostChips = computed(() => {
  const host = hostState.host;
  const chips: { label: string; value: string }[] = [];
  const platform = host?.platform;
  if (platform) {
    chips.push({ label: "系统", value: [platform.osName || platform.name, platform.osVersion].filter(Boolean).join(" ") });
    if (platform.arch) chips.push({ label: "架构", value: platform.arch });
  }
  if (host?.docker) {
    chips.push({ label: "Docker", value: host.docker.available ? host.docker.version || "已就绪" : "未就绪" });
  }
  return chips;
});

const hostHealthy = computed(() => hostState.host?.docker?.available !== false && !hostState.error);

/* ---------- 未保存变更（dirty state） ---------- */

function snapshot() {
  return JSON.stringify({
    requireAuth: form.requireAuth,
    autoLockMinutes: form.autoLockMinutes,
    autoBackup: form.autoBackup,
    retentionCount: form.retentionCount,
    updatesEnabled: form.updatesEnabled,
    checkIntervalHours: form.checkIntervalHours,
    mirrors: form.mirrors.map((item) => item.trim()).filter(Boolean),
    downloadMirrors: form.downloadMirrors.map((item) => item.trim()).filter(Boolean),
    autoUpdateEnabled: form.autoUpdateEnabled,
    autoUpdateStart: form.autoUpdateStart,
    autoUpdateEnd: form.autoUpdateEnd,
    roots: form.roots.map((root) => ({
      id: root.id ?? "",
      label: root.label.trim(),
      path: root.path.trim(),
      mode: root.mode,
    })),
  });
}

const pristineSnapshot = ref(snapshot());
const dirty = computed(() => loaded.value !== null && snapshot() !== pristineSnapshot.value);

/* ---------- 自动保存：改动即生效（settings.md：macOS 设置窗口没有「保存」按钮） ---------- */

type AutosaveState = "idle" | "saving" | "saved" | "error";
const autosaveState = ref<AutosaveState>("idle");
/** 新添加的目录还没填路径时不保存，也不报红，只提示「填写路径后自动保存」。 */
const rootsDraft = computed(() => form.roots.some((root) => !root.path.trim()));

let autosaveTimer: ReturnType<typeof setTimeout> | undefined;
let savedFlashTimer: ReturnType<typeof setTimeout> | undefined;
let saveQueued = false;

function scheduleAutosave(delay = 600) {
  if (autosaveTimer) clearTimeout(autosaveTimer);
  autosaveTimer = setTimeout(() => {
    autosaveTimer = undefined;
    void saveSettings();
  }, delay);
}

function flushAutosave() {
  if (autosaveTimer) clearTimeout(autosaveTimer);
  autosaveTimer = undefined;
  if (dirty.value) void saveSettings();
}

watch(
  () => snapshot(),
  (value) => {
    if (!loaded.value || value === pristineSnapshot.value) return;
    if (rootsDraft.value) return;
    scheduleAutosave();
  },
);

function syncForm(settings: EffectiveSettings) {
  loaded.value = settings;
  form.requireAuth = settings.security.requireAuth;
  form.autoLockMinutes = settings.security.autoLockMinutes;
  form.autoBackup = settings.backup.autoBackup;
  form.retentionCount = settings.backup.retentionCount;
  form.roots = settings.files.roots.map((root) => ({ ...root }));
  form.updatesEnabled = settings.updates.enabled;
  form.checkIntervalHours = settings.updates.checkIntervalHours;
  form.mirrors = [...settings.updates.mirrors];
  form.downloadMirrors = [...settings.updates.downloadMirrors];
  form.autoUpdateEnabled = settings.updates.autoUpdate.enabled;
  form.autoUpdateStart = settings.updates.autoUpdate.windowStart || "03:00";
  form.autoUpdateEnd = settings.updates.autoUpdate.windowEnd || "05:00";
  pristineSnapshot.value = snapshot();
}

async function loadSettings() {
  loading.value = true;
  loadError.value = "";
  try {
    const result = await getSettings();
    syncForm(result.settings);
    restartRequired.value = result.restartRequired;
  } catch (error) {
    loadError.value = fileErrorText(error);
  } finally {
    loading.value = false;
  }
}

/* ---------- 滚动吸顶 ---------- */

/** 右侧画布是独立滚动容器；滚动时给吸顶工具栏补一条发丝线与柔和投影。 */
function onScroll(event: Event) {
  const next = (event.target as HTMLElement).scrollTop > 4;
  if (next !== scrolled.value) scrolled.value = next;
}

watch(activeSection, async () => {
  rootsError.value = "";
  await nextTick();
  scrollArea.value?.scrollTo({ top: 0, behavior: "auto" });
  if (scrollArea.value) scrolled.value = scrollArea.value.scrollTop > 4;
});

/* ---------- 文件目录 ---------- */

function addRoot() {
  rootsError.value = "";
  form.roots.push({ label: `新文件根 ${form.roots.length + 1}`, path: "", mode: "rw" });
  void nextTick(() => {
    scrollArea.value?.scrollTo({ top: scrollArea.value.scrollHeight, behavior: "smooth" });
  });
}

function removeRoot(index: number) {
  rootsError.value = "";
  form.roots.splice(index, 1);
}

function validateRoots(): boolean {
  rootsError.value = "";
  for (const [index, root] of form.roots.entries()) {
    if (!root.label.trim()) {
      rootsError.value = `第 ${index + 1} 个文件目录缺少名称`;
      return false;
    }
    if (!root.path.trim()) {
      rootsError.value = `文件目录“${root.label}”缺少绝对路径`;
      return false;
    }
    if (!root.path.trim().startsWith("/")) {
      rootsError.value = `文件目录“${root.label}”必须是绝对路径（以 / 开头）`;
      return false;
    }
  }
  return true;
}

/* ---------- 复制 ---------- */

const copiedKey = ref("");
let copyTimer: ReturnType<typeof setTimeout> | undefined;

async function copyValue(value: string, key: string) {
  if (!value || value === "—") return;
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(value);
    } else {
      const area = document.createElement("textarea");
      area.value = value;
      area.style.position = "fixed";
      area.style.opacity = "0";
      document.body.appendChild(area);
      area.select();
      document.execCommand("copy");
      document.body.removeChild(area);
    }
    copiedKey.value = key;
    message.success("已复制到剪贴板");
    if (copyTimer) clearTimeout(copyTimer);
    copyTimer = setTimeout(() => (copiedKey.value = ""), 1600);
  } catch {
    message.error("无法访问剪贴板，请手动选择复制");
  }
}

/* ---------- 保存 ---------- */

const autoUpdateTimeError = ref("");

watch(
  () => [form.autoUpdateStart, form.autoUpdateEnd],
  () => {
    autoUpdateTimeError.value = "";
  },
);

function validateAutoUpdate(): boolean {
  autoUpdateTimeError.value = "";
  if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(form.autoUpdateStart) || !/^([01]\d|2[0-3]):[0-5]\d$/.test(form.autoUpdateEnd)) {
    autoUpdateTimeError.value = "维护时段必须是 HH:MM 格式";
    return false;
  }
  if (form.autoUpdateStart === form.autoUpdateEnd) {
    autoUpdateTimeError.value = "维护时段的开始与结束时间不能相同";
    return false;
  }
  return true;
}

async function saveSettings() {
  if (!loaded.value || !dirty.value || rootsDraft.value) return;
  if (saving.value) {
    // 正在保存时又有改动：本轮结束后再存一次，避免并发请求互相覆盖。
    saveQueued = true;
    return;
  }
  if (!validateRoots()) return;
  if (!validateAutoUpdate()) return;
  saving.value = true;
  autosaveState.value = "saving";
  saveError.value = "";
  const sent = snapshot();
  try {
    const result = await updateSettings(
      {
        security: { autoLockMinutes: Math.round(form.autoLockMinutes), requireAuth: form.requireAuth },
        backup: { retentionCount: Math.round(form.retentionCount), autoBackup: form.autoBackup },
        updates: {
          enabled: form.updatesEnabled,
          checkIntervalHours: form.checkIntervalHours,
          mirrors: form.mirrors.map((item) => item.trim()).filter(Boolean),
          downloadMirrors: form.downloadMirrors.map((item) => item.trim()).filter(Boolean),
          autoUpdate: {
            enabled: form.autoUpdateEnabled,
            windowStart: form.autoUpdateStart,
            windowEnd: form.autoUpdateEnd,
          },
        },
        files: {
          roots: form.roots.map((root) => ({
            ...(root.id ? { id: root.id } : {}),
            label: root.label.trim(),
            path: root.path.trim(),
            mode: root.mode,
          })),
        },
      },
      authState.csrfToken,
    );
    if (snapshot() === sent) {
      syncForm(result.settings);
    } else {
      // 请求期间用户又改了：保留正在编辑的值，只补上服务端分配的目录 id，然后再存一次。
      loaded.value = result.settings;
      for (const root of form.roots) {
        if (root.id) continue;
        const match = result.settings.files.roots.find((item) => item.path === root.path.trim());
        if (match?.id) root.id = match.id;
      }
      pristineSnapshot.value = sent;
      saveQueued = true;
    }
    restartRequired.value = result.restartRequired;
    savedAt.value = new Date().toISOString();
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

/* ---------- 软件更新 ---------- */

const catalogStatus = ref<CatalogSourceStatus | null>(null);
const panelStatus = ref<PanelUpdateStatus | null>(null);
const catalogChecking = ref(false);
const panelChecking = ref(false);
const catalogCheckError = ref("");
const panelCheckError = ref("");
const intervalPresets = [3, 6, 12, 24];
const mirrorPlaceholder = "https://mirror.example.com/1nas-tools/";
const downloadMirrorPlaceholder = "https://ghfast.top/";

async function loadUpdateStatus() {
  const [catalog, panel] = await Promise.allSettled([getCatalogSource(), getPanelUpdate()]);
  if (catalog.status === "fulfilled") catalogStatus.value = catalog.value;
  if (panel.status === "fulfilled") panelStatus.value = panel.value;
  trackRunningUpdate();
}

async function runCatalogCheck() {
  catalogChecking.value = true;
  catalogCheckError.value = "";
  try {
    const result = await refreshCatalog(authState.csrfToken);
    catalogStatus.value = result.status;
    catalogCheckError.value = result.error ?? "";
    if (result.error) message.error("检查应用目录失败");
    else if (result.status.lastResult === "updated") message.success(`应用目录已更新到 ${result.status.version}`);
    else message.info("应用目录已是最新");
  } catch (error) {
    catalogCheckError.value = apiErrorMessage(error);
  } finally {
    catalogChecking.value = false;
  }
}

async function runPanelCheck() {
  panelChecking.value = true;
  panelCheckError.value = "";
  try {
    const result = await checkPanelUpdate(authState.csrfToken);
    panelStatus.value = result.status;
    panelCheckError.value = result.error ?? "";
    if (!result.error) message.info(result.status.available ? `发现新版本 ${result.status.latest?.version}` : "已是最新版本");
  } catch (error) {
    panelCheckError.value = apiErrorMessage(error);
  } finally {
    panelChecking.value = false;
  }
}

/* ---------- 立即更新：状态机与更新记录 ---------- */

const selfUpdate = useSelfUpdate({
  initialVersion: authState.version,
  csrfToken: () => authState.csrfToken,
  onUnauthorized: () => {
    void router.replace({ path: "/login", query: { redirect: "/settings?section=updates" } });
  },
});

const updateHistory = ref<UpdateRecord[]>([]);
const historyError = ref("");
const confirmApplyOpen = ref(false);

/** 进行中的更新：本次会话的状态优先，其次是从后端恢复的状态。 */
const activeUpdate = computed<UpdateState | null>(() => selfUpdate.current.value ?? panelStatus.value?.current ?? null);
const updateInProgress = computed(
  () => selfUpdate.busy.value || Boolean(activeUpdate.value && !isTerminalPhase(activeUpdate.value.phase)),
);
const updateFinished = computed(() => selfUpdate.phase.value === "done" || selfUpdate.phase.value === "timeout");
const heroState = computed<"active" | "result" | "available" | "latest">(() => {
  if (updateInProgress.value) return "active";
  if (updateFinished.value) return "result";
  if (panelStatus.value?.available) return "available";
  return "latest";
});

const latestVersion = computed(() => panelStatus.value?.latest?.version ?? "");
const upgradeCommandText = computed(
  () => panelStatus.value?.upgradeCommand || panelStatus.value?.latest?.upgradeCommand || "",
);
const currentVersionText = computed(
  () => panelStatus.value?.currentVersion || panelVersion.value || authState.version || "—",
);
const canApplyUpdate = computed(() => panelStatus.value?.canApply !== false);
const applyBlockedReason = computed(() => panelStatus.value?.applyBlockedReason ?? "");
const stepsIndex = computed(() => phaseStepIndex(activeUpdate.value?.phase));
/** Docker 拉取镜像，native 安装二进制：第三个步骤按部署方式显示。 */
const progressSteps = computed(() => {
  const mode = activeUpdate.value?.mode || panelStatus.value?.installMode || hostState.host?.paths?.installMode;
  return UPDATE_STEPS.map((step, index) =>
    index === 2 && mode === "docker" ? { id: step.id, label: "拉取" } : { id: step.id, label: step.label },
  );
});
const resultRecord = computed(() => selfUpdate.record.value);
const resultState = computed<UpdateState | null>(() => (selfUpdate.current.value as UpdateState | null) ?? null);
const resultFailed = computed(() => resultRecord.value?.result === "failed" || resultState.value?.phase === "failed");

/** 更新结果里的手动排查命令：native 用 journalctl，docker 用 docker logs。 */
const manualCommand = computed(() => {
  const command = upgradeCommandText.value;
  if (selfUpdate.phase.value === "timeout") {
    return (panelStatus.value?.installMode || hostState.host?.paths?.installMode) === "native"
      ? "journalctl -u 1nas-tools -n 50"
      : "docker logs 1nas-tools";
  }
  return command;
});

/** Compose 部署时提示 .env 的 PANEL_IMAGE（辅助信息，不阻断更新）。 */
const composeImageHint = computed(() => {
  const install = hostState.host?.install;
  if (install?.mode !== "docker" || !install.self?.composeProject) return "";
  const image = panelStatus.value?.latest?.image || latestVersion.value || ":latest";
  return `当前面板由 Compose 管理。更新不会修改 .env：下次手动执行 docker compose up -d 前，请把 .env 的 PANEL_IMAGE 改为 ${image}（或 :latest）。`;
});

function openApplyConfirm() {
  if (!panelStatus.value?.available || !latestVersion.value || !canApplyUpdate.value || updateInProgress.value) return;
  confirmApplyOpen.value = true;
}

async function confirmApplyUpdate() {
  const version = latestVersion.value;
  confirmApplyOpen.value = false;
  if (!version) return;
  await selfUpdate.start(version);
  if (selfUpdate.error.value) message.error(selfUpdate.error.value);
}

async function loadUpdateHistory() {
  try {
    const page = await getUpdateHistory(10);
    updateHistory.value = page.records.slice(0, 10);
    historyError.value = "";
  } catch (error) {
    historyError.value = apiErrorMessage(error);
  }
}

/** 页面加载时若已有更新在进行，继续轮询它的进度。 */
function trackRunningUpdate() {
  const state = panelStatus.value?.current;
  if (!state || isTerminalPhase(state.phase)) return;
  selfUpdate.attach(state);
}

watch(
  () => selfUpdate.phase.value,
  (phase) => {
    if (phase !== "done") return;
    void loadUpdateStatus();
    void loadUpdateHistory();
    message.success("更新流程已结束");
  },
);

/* ---------- 自动更新 ---------- */

const timeZoneName = computed(() => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "本地时区";
  } catch {
    return "本地时区";
  }
});

/** Docker 下无法识别面板自身容器时禁用「自动更新」（Requirement 13.6）。 */
const autoUpdateBlockedReason = computed(() => {
  const install = hostState.host?.install;
  if (install?.mode === "docker" && install.self && !install.self.ok) {
    return install.self.reason || "无法识别面板容器，暂不能自动更新，请使用手动更新命令。";
  }
  return "";
});

const autoUpdateStatus = computed(() => panelStatus.value?.autoUpdate ?? null);

const autoUpdatePaused = computed(() => {
  const status = autoUpdateStatus.value;
  return Boolean(
    status?.action === "skip" &&
      (status.reason === "paused_after_failure" ||
        status.reason === "unavailable" ||
        status.reason === "in_progress"),
  );
});

const autoUpdateSummary = computed(() => {
  if (!form.autoUpdateEnabled) return "自动更新已关闭";
  const status = autoUpdateStatus.value;
  if (status?.action === "apply" && status.target) {
    const when = status.nextWindowAt ? formatDateTime(new Date(status.nextWindowAt)) : form.autoUpdateStart;
    return `将在 ${when} 自动更新到 ${status.target}`;
  }
  if (status?.reason) return autoUpdateReasonText(status.reason, status.failedError);
  return `维护时段 ${form.autoUpdateStart} – ${form.autoUpdateEnd}`;
});

/* ---------- 安装信息（关于本机） ---------- */

const installInfo = computed<HostInstallInfo | null>(() => hostState.host?.install ?? null);
const hostPaths = computed(() => hostState.host?.paths ?? null);

const MODE_SOURCE_TEXT: Record<string, string> = {
  env: "环境变量",
  dockerenv: "容器标记文件",
  cgroup: "cgroup",
  mountinfo: "挂载信息",
  default: "默认判定",
};

const modeSourceText = computed(() => {
  const source = installInfo.value?.modeSource;
  if (!source) return "";
  return MODE_SOURCE_TEXT[source] ?? source;
});
const modeChangeDismissed = ref(false);
const modeChangeAcking = ref(false);

const modeChange = computed(() => (modeChangeDismissed.value ? null : installInfo.value?.modeChange ?? null));

/** 安装路径：全部来自 GET /api/v1/host 的 paths，前端不做路径换算。 */
const installPathFacts = computed(() => {
  const paths = hostPaths.value;
  const mode = installInfo.value?.mode || paths?.installMode || "";
  if (!paths) return [];
  const facts: { label: string; value: string; mono: boolean }[] = [
    { label: "数据目录", value: paths.dataDir || "—", mono: true },
  ];
  if (mode === "native") {
    facts.push({ label: "程序目录", value: paths.installDir || "—", mono: true });
    facts.push({ label: "配置目录", value: paths.configDir || "—", mono: true });
  }
  facts.push({ label: "应用 Compose 目录", value: paths.composeDir || "—", mono: true });
  facts.push({ label: "备份目录", value: paths.backupDir || "—", mono: true });
  return facts;
});

const legacyLayout = computed(() => installInfo.value?.layout === "legacy");
const unknownLayout = computed(() => installInfo.value?.layout === "unknown");
const dataDirectoryDisplay = computed(() => hostPaths.value?.dataDir || loaded.value?.panel.dataDir || "—");
const backupDirectoryDisplay = computed(() => hostPaths.value?.backupDir || loaded.value?.panel.backupDir || "—");

const legacySteps = computed(() => {
  const hostPath = hostPaths.value?.dataDir || "宿主机上的数据目录";
  return [
    `记下数据目录的 Host_Path：${hostPath}`,
    "下载新的 docker-compose.yml 与 .env.example，在 .env 中设置 DATA_DIR 为上面的路径。",
    "执行 docker compose down && docker compose up -d。",
    "旧格式下已部署的应用使用 /data/appdata 等路径：在各应用的「配置」中检查挂载，或执行 install.sh migrate 改写旧路径。",
  ];
});

async function dismissModeChange() {
  modeChangeAcking.value = true;
  try {
    await ackModeChange(authState.csrfToken);
    modeChangeDismissed.value = true;
    message.success("已确认部署方式变更");
    void refreshHostData();
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    modeChangeAcking.value = false;
  }
}

const catalogSourceLabel = computed(() => {
  const status = catalogStatus.value;
  if (!status) return "—";
  return status.source === "remote" ? `远程目录 · 已验证签名（${status.keyId}）` : "随面板发布的内置目录";
});

function resultLabel(result?: string): string {
  if (result === "updated") return "已更新";
  if (result === "current") return "已是最新";
  if (result === "failed") return "失败";
  return "尚未检查";
}

function shortSource(url: string): string {
  try {
    const parsed = new URL(url);
    return parsed.host + parsed.pathname.replace(/\/$/, "");
  } catch {
    return url;
  }
}

function setCheckInterval(hours: number) {
  form.checkIntervalHours = hours;
}

function addMirror() {
  form.mirrors.push("");
}

function removeMirror(index: number) {
  form.mirrors.splice(index, 1);
}

function addDownloadMirror() {
  if (form.downloadMirrors.length >= 5) return;
  form.downloadMirrors.push("");
}

function removeDownloadMirror(index: number) {
  form.downloadMirrors.splice(index, 1);
}

/* ---------- 备用更新方式：手动上传离线安装包（native 部署） ---------- */

const isNativeInstall = computed(
  () => (panelStatus.value?.installMode || hostState.host?.paths?.installMode) === "native",
);

const hostArch = computed(() => {
  const raw = (panelStatus.value?.arch || hostState.host?.platform?.arch || "").trim().toLowerCase();
  if (raw === "x86_64" || raw === "x64") return "amd64";
  if (raw === "aarch64") return "arm64";
  return raw;
});

const expectedAsset = computed(() => {
  const assets = panelStatus.value?.latest?.assets;
  if (!assets || !hostArch.value) return null;
  return assets[`linux_${hostArch.value}`] ?? null;
});

const quickDownloadLinks = computed(() => {
  const url = expectedAsset.value?.url?.trim();
  if (!url) return [];
  const links: { label: string; href: string }[] = [];
  const seen = new Set<string>();
  const pushLink = (label: string, href: string) => {
    if (!href || seen.has(href)) return;
    seen.add(href);
    links.push({ label, href });
  };
  let isGitHub = false;
  try {
    isGitHub = new URL(url).hostname.toLowerCase() === "github.com";
  } catch {
    isGitHub = false;
  }
  if (isGitHub) {
    for (const rawMirror of form.downloadMirrors) {
      const mirror = rawMirror.trim();
      if (!mirror || !/^https:\/\//i.test(mirror)) continue;
      const base = mirror.endsWith("/") ? mirror : `${mirror}/`;
      pushLink(`自定义镜像 (${shortSource(base)})`, `${base}${url}`);
    }
    pushLink("加速镜像 1 (ghfast.top)", `https://ghfast.top/${url}`);
    pushLink("加速镜像 2 (hk.gh-proxy.com)", `https://hk.gh-proxy.com/${url}`);
    pushLink("加速镜像 3 (gh-proxy.org)", `https://gh-proxy.org/${url}`);
    pushLink("GitHub 直连", url);
  } else {
    pushLink("下载安装包", url);
  }
  return links;
});

const offlineUploadOpen = ref(false);
const offlineSigOpen = ref(false);
const uploadArchive = ref<File | null>(null);
const uploadSums = ref<File | null>(null);
const uploadSig = ref<File | null>(null);
const uploadArchiveInput = ref<HTMLInputElement | null>(null);
const uploadSumsInput = ref<HTMLInputElement | null>(null);
const uploadSigInput = ref<HTMLInputElement | null>(null);
const uploadingPackage = ref(false);
const uploadProgress = ref(0);
const uploadError = ref("");

// 在线下载失败或超时时自动展开手动上传入口，方便改用浏览器下载安装包后上传更新。
watch(
  () => heroState.value === "result" && (resultFailed.value || selfUpdate.phase.value === "timeout"),
  (failed) => {
    if (failed && isNativeInstall.value) offlineUploadOpen.value = true;
  },
);

function onPickUploadArchive(event: Event) {
  const input = event.target as HTMLInputElement;
  uploadArchive.value = input.files?.[0] ?? null;
  uploadError.value = "";
}

function onPickUploadSums(event: Event) {
  const input = event.target as HTMLInputElement;
  uploadSums.value = input.files?.[0] ?? null;
  uploadError.value = "";
}

function onPickUploadSig(event: Event) {
  const input = event.target as HTMLInputElement;
  uploadSig.value = input.files?.[0] ?? null;
  uploadError.value = "";
}

function clearUploadFiles() {
  uploadArchive.value = null;
  uploadSums.value = null;
  uploadSig.value = null;
  if (uploadArchiveInput.value) uploadArchiveInput.value.value = "";
  if (uploadSumsInput.value) uploadSumsInput.value.value = "";
  if (uploadSigInput.value) uploadSigInput.value.value = "";
}

async function submitOfflineUpload() {
  if (!uploadArchive.value || uploadingPackage.value || updateInProgress.value) return;
  if ((uploadSums.value && !uploadSig.value) || (!uploadSums.value && uploadSig.value)) {
    uploadError.value = "完全离线校验需同时上传 SHA256SUMS 与 SHA256SUMS.sig";
    return;
  }
  uploadingPackage.value = true;
  uploadProgress.value = 0;
  uploadError.value = "";
  try {
    const response = await uploadUpdatePackage(
      {
        archive: uploadArchive.value,
        sums: uploadSums.value,
        signature: uploadSig.value,
        csrfToken: authState.csrfToken,
      },
      (percent) => {
        uploadProgress.value = percent;
      },
    );
    clearUploadFiles();
    selfUpdate.adopt(response);
    message.success("安装包已校验通过，正在启动更新");
  } catch (cause) {
    if (cause instanceof ApiError && cause.status === 401) {
      void router.replace({ path: "/login", query: { redirect: "/settings?section=updates" } });
      return;
    }
    if (cause instanceof ApiError && cause.code === "E_UPDATE_IN_PROGRESS") {
      const state = cause.details?.state as UpdateState | undefined;
      if (state) {
        selfUpdate.attach(state);
        return;
      }
    }
    uploadError.value = apiErrorMessage(cause);
  } finally {
    uploadingPackage.value = false;
    uploadProgress.value = 0;
  }
}

/* ---------- 外观快捷入口 ---------- */

const themeOptions: { id: ThemeMode; label: string; caption: string; preview: "dark" | "light" | "auto" }[] = [
  { id: "black", label: "深色", caption: "在弱光环境下更舒适", preview: "dark" },
  { id: "white", label: "浅色", caption: "明亮、柔和的高对比外观", preview: "light" },
  { id: "system", label: "自动", caption: "随系统的明暗设置切换", preview: "auto" },
];

/** 白色与跟随系统暂且隐藏，仅开放深色。 */
const visibleThemeOptions = computed(() => themeOptions.filter((option) => VISIBLE_THEME_MODES.includes(option.id)));

/** 行内说明取当前（唯一开放的）外观的描述。 */
const appearanceCaption = computed(() => visibleThemeOptions.value[0]?.caption ?? "");

const lockPresets = [15, 30, 60];

/**
 * 空闲锁定只用一个控件表达一个值：常用时长用分段控件，「自定义」才展开步进器。
 * apple-design：entering-data.md「choices over typing」；之前分段控件与步进器同时显示同一个值。
 */
const lockCustom = ref(false);
const lockShowStepper = computed(() => lockCustom.value || !lockPresets.includes(form.autoLockMinutes));

function setLockMinutes(value: number) {
  lockCustom.value = false;
  form.autoLockMinutes = value;
}

function chooseCustomLock() {
  lockCustom.value = true;
}


const csrfReady = computed(() => Boolean(authState.csrfToken));

/* ---------- 更新源（高级选项，默认折叠） ---------- */

/** apple-design：layout.md › Visual hierarchy「Use progressive disclosure」——镜像是少数人才改的高级选项；
 *  已配置镜像或根本没有可用更新源（自行构建）时默认展开，避免把需要处理的问题藏起来。 */
const sourcesOpen = ref(false);
watch(
  () =>
    loaded.value
      ? loaded.value.updates.mirrors.length > 0 ||
        loaded.value.updates.downloadMirrors.length > 0 ||
        loaded.value.updates.defaultSources.length === 0
      : false,
  (needsAttention) => {
    if (needsAttention) sourcesOpen.value = true;
  },
  { immediate: true },
);

const sourcesSummary = computed(() => {
  const official = loaded.value?.updates.defaultSources.length ?? 0;
  const mirrors = form.mirrors.filter((item) => item.trim()).length;
  const downloadMirrors = form.downloadMirrors.filter((item) => item.trim()).length;
  const parts: string[] = [];
  if (official) parts.push("官方源");
  if (mirrors) parts.push(`${mirrors} 个发布镜像`);
  if (downloadMirrors) parts.push(`${downloadMirrors} 个下载加速`);
  return parts.length ? parts.join(" + ") : "未配置";
});

/** 更新记录读取失败时给人话，原始错误留在 title 里便于排查。 */
const historyErrorText = computed(() => (historyError.value ? "暂时无法读取更新记录" : ""));

/* ---------- 杂项 ---------- */

function focusSearch() {
  searchInput.value?.focus();
}

function onKeydown(event: KeyboardEvent) {
  if (!(event.metaKey || event.ctrlKey)) return;
  const key = event.key.toLowerCase();
  if (key === "f") {
    event.preventDefault();
    focusSearch();
  } else if (key === "s") {
    // ⌘S：立即保存尚在等待中的改动（自动保存的快捷通道）；没有改动时不做任何事。
    event.preventDefault();
    flushAutosave();
  }
}

function goFiles() {
  router.push("/files");
}

function goBackups() {
  router.push("/backups");
}

onMounted(() => {
  void loadSettings();
  void loadUpdateStatus();
  void loadUpdateHistory();
  window.addEventListener("keydown", onKeydown);
});

onBeforeUnmount(() => {
  // 离开页面前把还在防抖等待中的改动立即保存。
  flushAutosave();
  if (savedFlashTimer) clearTimeout(savedFlashTimer);
  selfUpdate.stop();
  window.removeEventListener("keydown", onKeydown);
  if (copyTimer) clearTimeout(copyTimer);
});
</script>

<template>
  <div class="ac-page set-page">
    <h1 class="sr-only">系统设置</h1>
    <div class="ac-panel set-panel set-panel--split window-split">
      <!-- 手机上的 iOS 导航栏（≥900px 隐藏，交通灯与工具栏标题取代整行标题栏） -->
      <header class="ac-header">
        <WindowControls variant="back" />
        <div class="ac-title">系统设置</div>
      </header>

      <!-- 左侧：通透侧边栏，顶部交通灯，内容独立滚动 -->
      <aside class="set-sidebar window-sidebar" aria-label="系统设置导航">
        <div class="window-sidebar__top">
          <WindowControls />
        </div>

        <div class="window-sidebar__body">
          <label class="window-search set-search">
            <Search :size="13" class="window-search__icon" aria-hidden="true" />
            <input
              ref="searchInput"
              v-model="searchQuery"
              type="text"
              class="window-search__input"
              placeholder="搜索设置"
              aria-label="搜索设置"
            >
            <button
              v-if="searchQuery"
              class="window-search__clear"
              type="button"
              aria-label="清空搜索"
              @click.prevent="searchQuery = ''"
            >
              <X :size="10" :stroke-width="3" />
            </button>
            <kbd v-else class="window-search__kbd" aria-hidden="true">⌘F</kbd>
          </label>

          <button
            class="set-account"
            type="button"
            :aria-label="`${username}，查看访问与安全`"
            :title="`${username} · 1NAS-TOOLS${panelVersion ? ` · v${panelVersion}` : ''}`"
            @click="selectSection('access')"
          >
            <span class="set-account__avatar" aria-hidden="true">{{ userInitial }}</span>
            <span class="set-account__copy">
              <strong>{{ username }}</strong>
              <span>1NAS-TOOLS{{ panelVersion ? ` · v${panelVersion}` : "" }}</span>
            </span>
            <ChevronRight :size="13" class="set-account__chevron" aria-hidden="true" />
          </button>

          <div class="set-nav window-sidebar__list" role="tablist" aria-label="设置分组">
            <button
              v-for="item in visibleSections"
              :key="item.id"
              class="set-nav__item"
              :class="{ 'is-active': activeSection === item.id }"
              type="button"
              role="tab"
              :aria-selected="activeSection === item.id"
              @click="selectSection(item.id)"
            >
              <span class="set-nav__icon" :class="`set-nav__icon--${item.id}`">
                <component :is="item.icon" :size="13" :stroke-width="2.2" aria-hidden="true" />
              </span>
              <span class="set-nav__label">
                <template v-for="(part, index) in highlight(item.label)" :key="index">
                  <mark v-if="part.hit" class="set-nav__match">{{ part.text }}</mark>
                  <template v-else>{{ part.text }}</template>
                </template>
              </span>
              <em v-if="item.id === 'about' && restartRequired" class="set-nav__badge">待重启</em>
              <em v-else-if="item.id === 'updates' && panelStatus?.available" class="set-nav__badge set-nav__badge--accent">可更新</em>
              <span v-else-if="item.id === 'storage'" class="set-nav__count">{{ form.roots.length }}</span>
            </button>
            <p v-if="noMatches" class="set-nav__empty">没有找到匹配的设置</p>
          </div>

          <div class="window-sidebar__foot">
            <span class="window-sidebar__status" :class="{ 'is-ok': hostHealthy }">
              <i aria-hidden="true" />
              {{ hostState.error ? "主机信息暂不可用" : "本机运行正常" }}
            </span>
          </div>
        </div>
      </aside>

      <!-- 右侧：内容区（52px 统一工具栏 + 独立滚动的设置画布） -->
      <main class="set-content window-pane">
        <header class="window-toolbar set-toolbar" :class="{ 'is-scrolled': scrolled }">
          <div class="window-toolbar__lead">
            <span class="window-toolbar__title">{{ labelFor(activeSection) }}</span>
          </div>
          <!-- 自动保存状态：改动即保存，只在保存中 / 刚保存 / 失败时给一行安静的灰字 -->
          <Transition name="set-fade" mode="out-in">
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
        </header>

        <div ref="scrollArea" class="set-canvas" @scroll.passive="onScroll">
          <div v-if="noMatches" class="set-canvas__inner set-canvas__inner--empty">
            <div class="set-search-empty">
              <Search :size="22" aria-hidden="true" />
              <strong>没有匹配“{{ searchQuery.trim() }}”的设置</strong>
              <span>试试“主题”“备份”“登录”或“目录”等关键词。</span>
              <button class="set-btn set-btn--ghost" type="button" @click="searchQuery = ''">清空搜索</button>
            </div>
          </div>

          <div v-else-if="loadError" class="set-canvas__inner">
            <div class="set-alert">
              <ShieldAlert :size="16" />
              <div>
                <strong>暂时无法读取设置</strong>
                <p>{{ loadError }}</p>
              </div>
              <button class="set-btn set-btn--ghost" type="button" @click="loadSettings">
                <RefreshCw :size="13" /> 重试
              </button>
            </div>
          </div>

          <div v-else-if="loading && !loaded" class="set-canvas__inner set-canvas__inner--empty">
            <div class="set-loading">
              <RefreshCw :size="20" class="set-spin" />
              <strong>正在载入设置…</strong>
              <span>读取本机保存的偏好</span>
            </div>
          </div>

          <div v-else-if="loaded" class="set-canvas__inner">
            <div v-if="saveError" class="set-banner set-banner--error" role="alert">
              <ShieldAlert :size="16" aria-hidden="true" />
              <span class="set-banner__copy">
                <strong>无法保存设置</strong>
                <span>{{ saveError }}</span>
              </span>
            </div>
            <div v-if="restartRequired" class="set-banner set-banner--warn">
              <RotateCcw :size="16" aria-hidden="true" />
              <span class="set-banner__copy">
                <strong>需要重启管理器</strong>
                <span>部分设置将在重启 1NAS-TOOLS 管理器后生效。</span>
              </span>
            </div>

            <Transition name="section-swap" mode="out-in">
              <!-- 关于本机：系统设置「通用 › 关于本机」式的居中头部 + 分组列表 -->
              <section v-if="activeSection === 'about'" key="about" class="set-section" aria-labelledby="set-h-about">
                <h2 id="set-h-about" class="sr-only">关于本机</h2>

                <div class="set-about">
                  <img class="set-about__mark" src="/favicon.svg" alt="" aria-hidden="true" />
                  <strong class="set-about__name">1NAS-TOOLS</strong>
                  <span class="set-about__version">{{ panelVersion ? `版本 ${panelVersion} · ` : "" }}家庭应用管理器</span>
                  <div class="set-about__chips">
                    <span
                      v-for="chip in hostChips"
                      :key="chip.label"
                      class="set-chip"
                      :title="`${chip.label}：${chip.value}`"
                    >
                      <em>{{ chip.label }}</em>{{ chip.value }}
                    </span>
                    <span v-if="!hostChips.length" class="set-chip">
                      <em>状态</em>{{ hostState.loading ? "正在检测主机" : hostState.error ? "未知主机" : "已就绪" }}
                    </span>
                    <span class="set-chip" :class="hostHealthy ? 'is-ok' : ''">
                      <i aria-hidden="true" />{{ hostHealthy ? "运行正常" : "需要关注" }}
                    </span>
                  </div>
                </div>

                <div class="set-group">
                  <div class="set-group__title set-group__title--split">
                    <span>本机</span>
                    <span v-if="modeSourceText" class="set-group__meta">部署方式判定依据：{{ modeSourceText }}</span>
                  </div>

                  <!-- 部署方式变更提示（Requirement 16.16） -->
                  <div v-if="modeChange" class="set-install-notice" role="status">
                    <div class="set-install-notice__head">
                      <ShieldAlert :size="15" aria-hidden="true" />
                      <strong>部署方式已从 {{ installModeText(modeChange.previous) }} 变更为 {{ installModeText(modeChange.current) }}</strong>
                    </div>
                    <p>部分实例记录的路径在当前宿主机上不存在，请检查或重新部署这些应用。</p>
                    <ul v-if="modeChange.missingInstances?.length" class="set-install-notice__list">
                      <li v-for="instance in modeChange.missingInstances" :key="instance.id">
                        <b>{{ instance.name || instance.id }}</b>
                        <span v-for="path in instance.paths" :key="path" class="is-mono">{{ path }}</span>
                      </li>
                    </ul>
                    <div class="set-install-notice__actions">
                      <button class="set-btn set-btn--primary" type="button" :disabled="modeChangeAcking" @click="dismissModeChange">
                        <RefreshCw v-if="modeChangeAcking" :size="13" class="set-spin" />
                        <Check v-else :size="13" />
                        知道了
                      </button>
                    </div>
                  </div>

                  <!-- 旧格式布局提示（Requirement 3.8）：给出四个手动步骤 -->
                  <div v-if="legacyLayout" class="set-install-notice set-install-notice--warn">
                    <div class="set-install-notice__head">
                      <ShieldAlert :size="15" aria-hidden="true" />
                      <strong>当前 Compose 配置为旧格式（容器内路径 /data）</strong>
                    </div>
                    <p>{{ installInfo?.legacyNotice || "容器内路径与宿主机路径不一致，界面已换算为 Host_Path。改为 Same_Path_Mount 后不再需要换算。" }}</p>
                    <ol class="set-install-notice__steps">
                      <li v-for="(step, index) in legacySteps" :key="index">{{ step }}</li>
                    </ol>
                  </div>

                  <!-- 无法自省：说明原因（Requirement 3.8） -->
                  <div v-else-if="unknownLayout" class="set-install-notice set-install-notice--warn">
                    <div class="set-install-notice__head">
                      <Info :size="15" aria-hidden="true" />
                      <strong>无法确认宿主机路径</strong>
                    </div>
                    <p>{{ installInfo?.self?.reason || "无法读取面板容器信息，下面展示的路径可能不是 Host_Path。" }}</p>
                  </div>

                  <div class="set-card">
                    <div v-for="fact in overviewFacts" :key="fact.label" class="set-row-item">
                      <span class="set-row-item__label">{{ fact.label }}</span>
                      <span class="set-row-item__value" :title="fact.value">{{ fact.value }}</span>
                    </div>
                  </div>
                </div>

                <!-- apple-design：重复信息合并——版本已在头部，「更多」里的跳转与侧栏重复，统一移除 -->
                <div class="set-group">
                  <div class="set-group__title">目录位置</div>
                  <div v-if="installPathFacts.length" class="set-card">
                    <div
                      v-for="fact in installPathFacts"
                      :key="fact.label"
                      class="set-row-item"
                      :class="{ 'has-copy': fact.mono && fact.value !== '—' }"
                    >
                      <span class="set-row-item__label">{{ fact.label }}</span>
                      <span class="set-row-item__value" :class="{ 'is-mono': fact.mono }" :title="fact.value">{{ fact.value }}</span>
                      <button
                        v-if="fact.mono && fact.value !== '—'"
                        class="set-copy"
                        type="button"
                        :aria-label="`复制${fact.label}`"
                        :title="copiedKey === `install-${fact.label}` ? '已复制' : '复制路径'"
                        @click="copyValue(fact.value, `install-${fact.label}`)"
                      >
                        <Check v-if="copiedKey === `install-${fact.label}`" :size="13" />
                        <Copy v-else :size="13" />
                      </button>
                    </div>
                  </div>
                  <div v-else class="set-card">
                    <div v-if="hostState.loading || (!hostState.host && !hostState.error)" class="set-row-item set-row-item--muted" role="status">
                      <RefreshCw :size="13" class="set-spin" aria-hidden="true" />
                      <span>正在读取目录位置…</span>
                    </div>
                    <div v-else class="set-row-item set-row-item--muted">
                      <Info :size="13" aria-hidden="true" />
                      <span class="set-row-item__label">主机没有提供目录信息，可在「存储与文件目录」中查看数据与备份目录。</span>
                    </div>
                  </div>
                  <p class="set-group__foot">均为宿主机上的真实路径，可直接用于备份与迁移。所有数据保存在本机，不会发送到外部服务。</p>
                </div>
              </section>

              <!-- 软件更新：系统设置「通用 › 软件更新」式的状态卡 + 分组列表 -->
              <section v-else-if="activeSection === 'updates'" key="updates" class="set-section" aria-labelledby="set-h-updates">
                <h2 id="set-h-updates" class="sr-only">软件更新</h2>

                <div class="set-update-hero" :class="`is-${heroState}`">
                  <img class="set-update-hero__mark" src="/favicon.svg" alt="" aria-hidden="true" />
                  <div class="set-update-hero__copy">
                    <!-- 更新中：显示当前阶段与进度步骤 -->
                    <template v-if="heroState === 'active'">
                      <strong>{{ phaseText(activeUpdate?.phase) }}</strong>
                      <span>
                        1NAS-TOOLS {{ activeUpdate?.from || currentVersionText }} → {{ activeUpdate?.to || selfUpdate.target.value || "目标版本" }}
                        <template v-if="selfUpdate.reconnecting.value"> · 面板正在重启，恢复后自动继续</template>
                      </span>
                    </template>
                    <!-- 更新结束：成功 / 已回滚 / 失败 / 超时 -->
                    <template v-else-if="heroState === 'result'">
                      <strong v-if="selfUpdate.phase.value === 'timeout'">面板未在 5 分钟内恢复</strong>
                      <strong v-else>{{ updateResultText(resultRecord?.result ?? resultState?.phase, resultRecord?.to ?? resultState?.to) }}</strong>
                      <span v-if="selfUpdate.phase.value === 'timeout'">请使用下方命令查看日志，确认面板状态后重试。</span>
                      <span v-else-if="resultRecord?.error || resultState?.error" class="is-warn">{{ resultRecord?.error || resultState?.error }}</span>
                      <span v-else>当前版本 {{ currentVersionText }}。</span>
                    </template>
                    <!-- 有新版本 -->
                    <template v-else-if="heroState === 'available'">
                      <strong>1NAS-TOOLS {{ latestVersion }} 可用</strong>
                      <span>当前版本 {{ currentVersionText }}，可直接更新或按下方命令在主机上升级。</span>
                      <span v-if="panelStatus?.majorChange" class="is-warn">主版本更新，请先阅读发布说明。</span>
                    </template>
                    <!-- 已是最新 / 尚未检查 -->
                    <template v-else>
                      <strong>已是最新版本 {{ currentVersionText }}</strong>
                      <span v-if="panelCheckError || panelStatus?.lastError" class="is-warn">{{ panelCheckError || panelStatus?.lastError }}</span>
                      <span v-else-if="panelStatus?.lastCheckAt">检查于 {{ formatDateTime(new Date(panelStatus.lastCheckAt)) }}{{ panelStatus?.development ? " · 开发版本" : "" }}</span>
                      <span v-else>尚未检查新版本{{ panelStatus?.development ? "（开发版本）" : "" }}</span>
                    </template>
                  </div>
                  <div class="set-update-hero__actions">
                    <a
                      v-if="heroState === 'available' && panelStatus?.latest?.notesUrl"
                      class="set-btn set-btn--ghost"
                      :href="panelStatus.latest.notesUrl"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      <ExternalLink :size="13" />更新说明
                    </a>
                    <button
                      v-if="heroState !== 'active'"
                      class="set-btn"
                      type="button"
                      :disabled="panelChecking"
                      @click="runPanelCheck"
                    >
                      <RefreshCw :size="13" :class="{ 'set-spin': panelChecking }" />
                      {{ panelChecking ? "检查中…" : UPDATE_ACTIONS.check }}
                    </button>
                    <button
                      v-if="heroState === 'available'"
                      class="set-btn set-btn--primary"
                      type="button"
                      :disabled="!canApplyUpdate"
                      @click="openApplyConfirm"
                    >
                      <ArrowDownToLine :size="13" />
                      {{ UPDATE_ACTIONS.apply }}
                    </button>
                  </div>
                </div>

                <!-- 更新中：步骤条 + 当前 phase -->
                <div v-if="heroState === 'active'" class="set-group">
                  <div class="set-group__title">更新进度</div>
                  <div class="set-card set-update-progress">
                    <ol class="set-steps" aria-label="更新步骤">
                      <li
                        v-for="(step, index) in progressSteps"
                        :key="step.id"
                        class="set-steps__item"
                        :class="{
                          'is-done': index < stepsIndex,
                          'is-current': index === stepsIndex && stepsIndex < UPDATE_STEPS.length,
                        }"
                      >
                        <span class="set-steps__dot" aria-hidden="true">
                          <Check v-if="index < stepsIndex" :size="10" :stroke-width="3" />
                        </span>
                        <span>{{ step.label }}</span>
                      </li>
                    </ol>
                    <div class="set-update-progress__phase">
                      <RefreshCw :size="13" class="set-spin" aria-hidden="true" />
                      <span>{{ phaseText(activeUpdate?.phase) }}</span>
                      <span v-if="activeUpdate?.method" class="set-group__meta">{{ activeUpdate.method }}</span>
                    </div>
                  </div>
                  <p class="set-group__foot">更新期间已安装的应用继续运行；面板重启时页面会自动恢复。</p>
                </div>

                <!-- 更新结束：结果、原因、日志与手动命令 -->
                <div v-if="heroState === 'result'" class="set-group">
                  <div class="set-group__title">更新结果</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">结果</span>
                      <span
                        class="set-badge"
                        :class="{
                          'set-badge--ok': !resultFailed && selfUpdate.phase.value !== 'timeout',
                          'set-badge--warn': resultRecord?.result === 'rolled_back',
                          'set-badge--danger': resultFailed || selfUpdate.phase.value === 'timeout',
                        }"
                      >
                        <i aria-hidden="true" />{{ selfUpdate.phase.value === "timeout" ? "未恢复" : resultText(resultRecord?.result ?? resultState?.phase) }}
                      </span>
                    </div>
                    <div v-if="resultRecord || resultState" class="set-row-item">
                      <span class="set-row-item__label">版本</span>
                      <span class="set-row-item__value is-mono">{{ resultRecord?.from ?? resultState?.from }} → {{ resultRecord?.to ?? resultState?.to }}</span>
                    </div>
                    <div v-if="resultRecord?.error || resultState?.error" class="set-row-item">
                      <span class="set-row-item__label">原因</span>
                      <span class="set-row-item__value is-warn">{{ resultRecord?.error || resultState?.error }}</span>
                    </div>
                    <div v-if="manualCommand && (resultFailed || selfUpdate.phase.value === 'timeout')" class="set-row-item has-copy">
                      <span class="set-row-item__label">手动排查</span>
                      <span class="set-row-item__value is-mono" :title="manualCommand">{{ manualCommand }}</span>
                      <button class="set-copy" type="button" aria-label="复制手动排查命令" @click="copyValue(manualCommand, 'manualCommand')">
                        <Check v-if="copiedKey === 'manualCommand'" :size="13" />
                        <Copy v-else :size="13" />
                      </button>
                    </div>
                    <details v-if="resultState?.log" class="set-update-log">
                      <summary>查看日志</summary>
                      <pre>{{ resultState.log }}</pre>
                    </details>
                  </div>
                  <p v-if="resultRecord?.result === 'rolled_back'" class="set-group__foot is-warn">回滚会丢弃新版本运行期间写入的数据（最多约 1 分钟）。</p>
                </div>

                <!-- 有新版本：手动更新命令 + 不可用原因 -->
                <div v-if="heroState === 'available' && upgradeCommandText" class="set-group">
                  <div class="set-group__title">升级命令</div>
                  <div class="set-card">
                    <div class="set-row-item has-copy">
                      <span class="set-row-item__label">{{ panelStatus?.installMode === "native" ? "在主机上执行" : "在 compose.yaml 所在目录执行" }}</span>
                      <span class="set-row-item__value is-mono" :title="upgradeCommandText">{{ upgradeCommandText }}</span>
                      <button class="set-copy" type="button" aria-label="复制升级命令" @click="copyValue(upgradeCommandText, 'upgrade')">
                        <Check v-if="copiedKey === 'upgrade'" :size="13" />
                        <Copy v-else :size="13" />
                      </button>
                    </div>
                  </div>
                  <p v-if="!canApplyUpdate" class="set-group__foot is-warn">{{ applyBlockedReason || "当前环境不支持立即更新，请使用上面的命令。" }}</p>
                  <p v-else class="set-group__foot">立即更新只重启面板；应用与数据不受影响，失败会自动回滚。下载时如遇 GitHub 超时会自动切换内置加速镜像。</p>
                </div>

                <!-- 备用更新方式：手动下载并上传离线安装包（native 部署专用；在线下载失败时自动展开） -->
                <div v-if="isNativeInstall && heroState !== 'active'" class="set-group">
                  <button
                    class="set-disclosure"
                    type="button"
                    :aria-expanded="offlineUploadOpen"
                    aria-controls="set-offline-upload-body"
                    @click="offlineUploadOpen = !offlineUploadOpen"
                  >
                    <ChevronRight :size="13" :stroke-width="2.4" class="set-disclosure__chevron" aria-hidden="true" />
                    <span class="set-disclosure__title">备用更新方式：上传安装包</span>
                    <span class="set-group__meta">网络受限或离线环境可用</span>
                  </button>
                  <div v-show="offlineUploadOpen" id="set-offline-upload-body" class="set-group__body">
                    <div class="set-card">
                      <div v-if="expectedAsset" class="set-row-item set-row-item--wrap">
                        <span class="set-row-item__label">
                          推荐安装包
                          <small>
                            当前主机架构 linux_{{ hostArch }}
                            <template v-if="expectedAsset.size > 0"> · {{ formatBytes(expectedAsset.size) }}</template>
                          </small>
                        </span>
                        <span class="set-row-item__value is-mono" :title="expectedAsset.name">{{ expectedAsset.name }}</span>
                      </div>
                      <div v-if="quickDownloadLinks.length" class="set-row-item set-row-item--wrap">
                        <span class="set-row-item__label">
                          浏览器快速下载
                          <small>服务器直连较慢时，可先用当前浏览器通过加速镜像下载到本机再上传。</small>
                        </span>
                        <div class="set-upload-links">
                          <a
                            v-for="link in quickDownloadLinks"
                            :key="link.href"
                            class="set-btn set-btn--ghost set-upload-link"
                            :href="link.href"
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            <Download :size="12" aria-hidden="true" />
                            <span>{{ link.label }}</span>
                          </a>
                        </div>
                      </div>
                      <div class="set-row-item set-row-item--wrap">
                        <span class="set-row-item__label">
                          安装包（.tar.gz）
                          <small v-if="uploadArchive">{{ uploadArchive.name }} · {{ formatBytes(uploadArchive.size) }}</small>
                          <small v-else>选择 1nas-tools_&lt;版本&gt;_linux_{{ hostArch || "amd64" }}.tar.gz</small>
                        </span>
                        <div class="set-upload-picker">
                          <input
                            ref="uploadArchiveInput"
                            class="sr-only"
                            type="file"
                            accept=".tar.gz,.tgz,application/gzip,application/x-gzip"
                            :disabled="uploadingPackage"
                            aria-label="选择 .tar.gz 更新安装包"
                            @change="onPickUploadArchive"
                          >
                          <button
                            class="set-btn"
                            type="button"
                            :disabled="uploadingPackage"
                            @click="uploadArchiveInput?.click()"
                          >
                            <Upload :size="13" aria-hidden="true" />
                            <span>{{ uploadArchive ? "重新选择" : "选择安装包" }}</span>
                          </button>
                        </div>
                      </div>
                      <div class="set-row-item set-row-item--wrap">
                        <span class="set-row-item__label">
                          完全离线签名文件（可选）
                          <small v-if="panelStatus?.latest">面板已缓存最新签名清单，通常无需额外上传。</small>
                          <small v-else>面板尚未联网检查更新，完全离线升级请同时附带 SHA256SUMS 与 SHA256SUMS.sig。</small>
                        </span>
                        <button
                          class="set-link"
                          type="button"
                          :aria-expanded="offlineSigOpen"
                          @click="offlineSigOpen = !offlineSigOpen"
                        >
                          {{ offlineSigOpen ? "收起" : "附加签名文件" }}
                        </button>
                      </div>
                      <template v-if="offlineSigOpen">
                        <div class="set-row-item set-row-item--wrap">
                          <span class="set-row-item__label">
                            SHA256SUMS
                            <small>{{ uploadSums ? uploadSums.name : "发布页中的校验和清单文件" }}</small>
                          </span>
                          <div class="set-upload-picker">
                            <input
                              ref="uploadSumsInput"
                              class="sr-only"
                              type="file"
                              :disabled="uploadingPackage"
                              aria-label="选择 SHA256SUMS 文件"
                              @change="onPickUploadSums"
                            >
                            <button
                              class="set-btn set-btn--ghost"
                              type="button"
                              :disabled="uploadingPackage"
                              @click="uploadSumsInput?.click()"
                            >
                              {{ uploadSums ? "重新选择" : "选择 SHA256SUMS" }}
                            </button>
                          </div>
                        </div>
                        <div class="set-row-item set-row-item--wrap">
                          <span class="set-row-item__label">
                            SHA256SUMS.sig
                            <small>{{ uploadSig ? uploadSig.name : "对应的 Ed25519 签名文件" }}</small>
                          </span>
                          <div class="set-upload-picker">
                            <input
                              ref="uploadSigInput"
                              class="sr-only"
                              type="file"
                              :disabled="uploadingPackage"
                              aria-label="选择 SHA256SUMS.sig 文件"
                              @change="onPickUploadSig"
                            >
                            <button
                              class="set-btn set-btn--ghost"
                              type="button"
                              :disabled="uploadingPackage"
                              @click="uploadSigInput?.click()"
                            >
                              {{ uploadSig ? "重新选择" : "选择 .sig 签名" }}
                            </button>
                          </div>
                        </div>
                      </template>
                      <div class="set-row-item set-upload-footer">
                        <div v-if="uploadingPackage" class="set-upload-progress" role="status">
                          <RefreshCw :size="13" class="set-spin" aria-hidden="true" />
                          <span>{{ uploadProgress >= 100 ? "正在校验 Ed25519 签名并启动更新…" : `正在上传安装包 ${uploadProgress}%…` }}</span>
                        </div>
                        <span v-else class="set-row-item__label">
                          <small>所有上传的安装包都会经过内置公钥 Ed25519 签名与 SHA-256 校验，通过后自动安装并在失败时回滚。</small>
                        </span>
                        <div class="set-upload-actions">
                          <button
                            v-if="uploadArchive && !uploadingPackage"
                            class="set-btn set-btn--ghost"
                            type="button"
                            @click="clearUploadFiles"
                          >
                            清空
                          </button>
                          <button
                            class="set-btn set-btn--primary"
                            type="button"
                            :disabled="!uploadArchive || uploadingPackage || updateInProgress"
                            @click="submitOfflineUpload"
                          >
                            <Upload :size="13" aria-hidden="true" />
                            <span>{{ uploadingPackage ? "上传中…" : "上传并立即更新" }}</span>
                          </button>
                        </div>
                      </div>
                    </div>
                    <p v-if="uploadError" class="set-inline-error" role="alert">
                      <ShieldAlert :size="13" aria-hidden="true" />{{ uploadError }}
                    </p>
                  </div>
                </div>

                <!-- apple-design：按依赖顺序合并「自动检查」与「自动更新」：先检查，再安装 -->
                <div class="set-group">
                  <div class="set-group__title">自动更新</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        自动检查更新
                        <small>定期检查面板新版本与应用目录，只下载经过签名的内容。</small>
                      </span>
                      <NSwitch v-model:value="form.updatesEnabled" size="small" aria-label="自动检查更新" />
                    </div>
                    <div class="set-row-item set-row-item--wrap" :class="{ 'is-disabled': !form.updatesEnabled }">
                      <span class="set-row-item__label">检查频率</span>
                      <div class="set-segmented" role="group" aria-label="检查频率">
                        <button
                          v-for="hours in intervalPresets"
                          :key="hours"
                          class="set-seg"
                          :class="{ 'is-active': form.checkIntervalHours === hours }"
                          type="button"
                          :disabled="!form.updatesEnabled"
                          :aria-pressed="form.checkIntervalHours === hours"
                          @click="setCheckInterval(hours)"
                        >
                          每 {{ hours }} 小时
                        </button>
                      </div>
                    </div>
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        自动安装更新
                        <small>仅安装正式版；主版本更新需要手动确认，失败后暂停该版本。</small>
                      </span>
                      <NSwitch
                        v-model:value="form.autoUpdateEnabled"
                        size="small"
                        :disabled="Boolean(autoUpdateBlockedReason)"
                        aria-label="自动安装更新"
                      />
                    </div>
                    <div
                      class="set-row-item set-row-item--wrap"
                      :class="{ 'is-disabled': !form.autoUpdateEnabled || Boolean(autoUpdateBlockedReason) }"
                    >
                      <span class="set-row-item__label">
                        维护时段
                        <small>面板本地时区：{{ timeZoneName }}</small>
                      </span>
                      <div class="set-time-range" role="group" aria-label="自动更新维护时段">
                        <input
                          v-model="form.autoUpdateStart"
                          class="set-time"
                          type="time"
                          :disabled="!form.autoUpdateEnabled || Boolean(autoUpdateBlockedReason)"
                          aria-label="维护时段开始时间"
                        >
                        <span class="set-time-range__sep" aria-hidden="true">–</span>
                        <input
                          v-model="form.autoUpdateEnd"
                          class="set-time"
                          type="time"
                          :disabled="!form.autoUpdateEnabled || Boolean(autoUpdateBlockedReason)"
                          aria-label="维护时段结束时间"
                        >
                      </div>
                    </div>
                  </div>
                  <p v-if="autoUpdateBlockedReason" class="set-group__foot is-warn">{{ autoUpdateBlockedReason }}</p>
                  <p v-else-if="form.autoUpdateEnabled && !form.updatesEnabled" class="set-group__foot is-warn">需先开启「自动检查更新」，自动安装才会执行。</p>
                  <p v-else class="set-group__foot" :class="{ 'is-warn': autoUpdatePaused }">{{ autoUpdateSummary }}</p>
                  <p v-if="autoUpdateTimeError" class="set-inline-error" role="alert">
                    <ShieldAlert :size="13" aria-hidden="true" />{{ autoUpdateTimeError }}
                  </p>
                </div>

                <div class="set-group">
                  <div class="set-group__title set-group__title--split">
                    <span>应用目录</span>
                    <button class="set-link" type="button" :disabled="catalogChecking" @click="runCatalogCheck">
                      <RefreshCw :size="12" :class="{ 'set-spin': catalogChecking }" />
                      {{ catalogChecking ? "检查中…" : "立即检查" }}
                    </button>
                  </div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">当前版本</span>
                      <span class="set-row-item__value">{{ catalogStatus?.version || "—" }} · {{ catalogStatus?.appCount ?? 0 }} 个应用</span>
                    </div>
                    <div class="set-row-item">
                      <span class="set-row-item__label">来源</span>
                      <span class="set-row-item__value" :title="catalogSourceLabel">{{ catalogSourceLabel }}</span>
                    </div>
                    <div class="set-row-item">
                      <span class="set-row-item__label">上次检查</span>
                      <span class="set-badge" :class="catalogStatus?.lastResult === 'failed' ? 'set-badge--warn' : catalogStatus?.lastResult ? 'set-badge--ok' : ''">
                        <i aria-hidden="true" />{{ resultLabel(catalogStatus?.lastResult) }}{{ catalogStatus?.lastCheckAt ? ` · ${formatDateTime(new Date(catalogStatus.lastCheckAt))}` : "" }}
                      </span>
                    </div>
                  </div>
                  <div v-if="catalogCheckError || catalogStatus?.lastError" class="set-inline-error set-update-errors" role="alert">
                    <ShieldAlert :size="13" aria-hidden="true" />
                    <div>
                      <span>{{ catalogCheckError || catalogStatus?.lastError }}</span>
                      <ul v-if="catalogStatus?.attempts && catalogStatus.attempts.length > 1">
                        <li v-for="attempt in catalogStatus.attempts" :key="attempt.source"><b>{{ shortSource(attempt.source) }}</b>：{{ attempt.error }}</li>
                      </ul>
                    </div>
                  </div>
                  <p v-else class="set-group__foot">新应用与应用新版本通过应用目录发布，无需升级面板；目录须通过签名校验才会启用。</p>
                </div>

                <!-- 更新源：高级选项，macOS 披露三角折叠 -->
                <div class="set-group">
                  <button
                    class="set-disclosure"
                    type="button"
                    :aria-expanded="sourcesOpen"
                    aria-controls="set-sources-body"
                    @click="sourcesOpen = !sourcesOpen"
                  >
                    <ChevronRight :size="13" :stroke-width="2.4" class="set-disclosure__chevron" aria-hidden="true" />
                    <span class="set-disclosure__title">更新源</span>
                    <span class="set-group__meta">{{ sourcesSummary }}</span>
                  </button>
                  <div v-show="sourcesOpen" id="set-sources-body" class="set-group__body">
                    <div class="set-card">
                      <div v-for="source in loaded.updates.defaultSources" :key="source" class="set-row-item">
                        <span class="set-row-item__label">官方</span>
                        <span class="set-row-item__value is-mono" :title="source">{{ shortSource(source) }}</span>
                      </div>
                      <div v-for="(mirror, index) in form.mirrors" :key="index" class="set-row-item set-mirror">
                        <NInput
                          v-model:value="form.mirrors[index]"
                          size="small"
                          class="mono-input"
                          :theme-overrides="fieldTheme"
                          :placeholder="mirrorPlaceholder"
                          :input-props="{ 'aria-label': `镜像地址 ${index + 1}` }"
                        />
                        <button class="set-root__remove" type="button" :aria-label="`移除镜像地址 ${index + 1}`" title="移除" @click="removeMirror(index)">
                          <Minus :size="11" :stroke-width="3.2" aria-hidden="true" />
                        </button>
                      </div>
                      <div v-if="!loaded.updates.defaultSources.length && !form.mirrors.length" class="set-row-item">
                        <span class="set-row-item__label">
                          没有可用的更新源
                          <small>当前是自行构建的版本，请添加镜像地址，或使用官方发布的镜像。</small>
                        </span>
                      </div>
                    </div>
                    <div class="set-group__add">
                      <button class="set-add" type="button" :disabled="form.mirrors.length >= 5" @click="addMirror">
                        <span class="set-add__icon" aria-hidden="true"><Plus :size="13" :stroke-width="2.4" /></span>
                        <span>添加镜像地址</span>
                      </button>
                    </div>
                    <p class="set-group__foot">按顺序尝试，前一个失败时使用下一个。镜像只影响下载速度，所有内容仍须通过签名校验。</p>

                    <div class="set-subhead">
                      <span>安装包下载加速镜像</span>
                      <span class="set-group__meta">优先于直连与内置加速源</span>
                    </div>
                    <div class="set-card">
                      <div v-for="(mirror, index) in form.downloadMirrors" :key="index" class="set-row-item set-mirror">
                        <NInput
                          v-model:value="form.downloadMirrors[index]"
                          size="small"
                          class="mono-input"
                          :theme-overrides="fieldTheme"
                          :placeholder="downloadMirrorPlaceholder"
                          :input-props="{ 'aria-label': `安装包下载镜像 ${index + 1}` }"
                        />
                        <button
                          class="set-root__remove"
                          type="button"
                          :aria-label="`移除安装包下载镜像 ${index + 1}`"
                          title="移除"
                          @click="removeDownloadMirror(index)"
                        >
                          <Minus :size="11" :stroke-width="3.2" aria-hidden="true" />
                        </button>
                      </div>
                      <div v-if="!form.downloadMirrors.length" class="set-row-item set-row-item--muted">
                        <span class="set-row-item__label">
                          使用默认下载策略
                          <small>直连 GitHub 失败、超时或限速时，自动依次切换内置加速镜像并支持断点续传。</small>
                        </span>
                      </div>
                    </div>
                    <div class="set-group__add">
                      <button class="set-add" type="button" :disabled="form.downloadMirrors.length >= 5" @click="addDownloadMirror">
                        <span class="set-add__icon" aria-hidden="true"><Plus :size="13" :stroke-width="2.4" /></span>
                        <span>添加下载加速镜像</span>
                      </button>
                    </div>
                    <p class="set-group__foot">仅支持 HTTPS 前缀（如 https://ghfast.top/ 或自建反向代理）。所有安装包均经 Ed25519 签名与 SHA-256 校验。</p>
                  </div>
                </div>

                <!-- 更新记录：最不常看的信息放在最后（layout.md「Order content by relative importance」） -->
                <div class="set-group">
                  <div class="set-group__title set-group__title--split">
                    <span>更新记录</span>
                    <span v-if="updateHistory.length" class="set-group__meta">最近 {{ updateHistory.length }} 条</span>
                  </div>
                  <div v-if="updateHistory.length" class="set-card">
                    <div v-for="record in updateHistory" :key="record.id" class="set-row-item set-update-record">
                      <span class="set-row-item__label">
                        {{ formatDateTime(record.finishedAt || record.startedAt) }} · {{ triggerText(record.trigger) }}
                        <small v-if="record.error">{{ record.error }}</small>
                      </span>
                      <span class="set-row-item__value is-mono">{{ record.from }} → {{ record.to }}</span>
                      <span
                        class="set-badge"
                        :class="{
                          'set-badge--ok': record.result === 'succeeded',
                          'set-badge--warn': record.result === 'rolled_back',
                          'set-badge--danger': record.result === 'failed',
                        }"
                      >
                        <i aria-hidden="true" />{{ resultText(record.result) }}
                      </span>
                    </div>
                  </div>
                  <div v-else class="set-card">
                    <div v-if="historyErrorText" class="set-row-item set-row-item--muted" :title="historyError">
                      <ShieldAlert :size="13" aria-hidden="true" />
                      <span class="set-row-item__label">{{ historyErrorText }}</span>
                      <button class="set-link" type="button" @click="loadUpdateHistory">重试</button>
                    </div>
                    <div v-else class="set-row-item set-row-item--muted">
                      <span class="set-row-item__label">还没有更新记录，手动或自动更新完成后会显示在这里。</span>
                    </div>
                  </div>
                </div>
              </section>

              <!-- 外观：只有一种可用外观时，一行说明 + 缩略图即可，不再重复上方说明 -->
              <section v-else-if="activeSection === 'appearance'" key="appearance" class="set-section" aria-labelledby="set-h-appearance">
                <h2 id="set-h-appearance" class="sr-only">外观</h2>

                <div class="set-group">
                  <div class="set-card">
                    <div class="set-row-item set-appearance">
                      <span class="set-row-item__label">
                        外观
                        <small>{{ appearanceCaption }}</small>
                      </span>
                      <!-- 仅开放深色一种外观：浅色 / 跟随系统入口暂不展示。 -->
                      <div class="set-appearance__options">
                        <div
                          v-for="option in visibleThemeOptions"
                          :key="option.id"
                          class="set-swatch is-active"
                          :class="`set-swatch--${option.preview}`"
                          role="group"
                          :aria-label="`${option.label}外观（当前启用）`"
                        >
                          <span class="set-swatch__frame" aria-hidden="true">
                            <span class="set-swatch__menubar" />
                            <span class="set-swatch__window">
                              <span class="set-swatch__sidebar"><i /><i /><i /></span>
                              <span class="set-swatch__pane"><span /><span /><span /></span>
                            </span>
                          </span>
                          <span class="set-swatch__label">{{ option.label }}</span>
                        </div>
                      </div>
                    </div>
                  </div>
                  <p class="set-group__foot">浅色与「自动」外观即将推出。外观偏好只保存在当前浏览器。</p>
                </div>
              </section>

              <!-- 访问与安全 -->
              <section v-else-if="activeSection === 'access'" key="access" class="set-section" aria-labelledby="set-h-access">
                <h2 id="set-h-access" class="sr-only">访问与安全</h2>

                <div class="set-group">
                  <div class="set-group__title">登录</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        需要登录
                        <small>打开面板与调用接口前，需要使用管理员密码登录。</small>
                      </span>
                      <NSwitch v-model:value="form.requireAuth" size="small" aria-label="需要登录" />
                    </div>
                    <div class="set-row-item set-row-item--wrap" :class="{ 'is-disabled': !form.requireAuth }">
                      <span class="set-row-item__label">
                        空闲自动锁定
                        <small>超过该时长没有操作，需要重新登录。</small>
                      </span>
                      <div class="set-row-item__control">
                        <div class="set-segmented" role="group" aria-label="空闲自动锁定时长">
                          <button
                            v-for="minutes in lockPresets"
                            :key="minutes"
                            class="set-seg"
                            :class="{ 'is-active': !lockShowStepper && form.autoLockMinutes === minutes }"
                            type="button"
                            :disabled="!form.requireAuth"
                            :aria-pressed="!lockShowStepper && form.autoLockMinutes === minutes"
                            @click="setLockMinutes(minutes)"
                          >
                            {{ minutes }} 分钟
                          </button>
                          <button
                            class="set-seg"
                            :class="{ 'is-active': lockShowStepper }"
                            type="button"
                            :disabled="!form.requireAuth"
                            :aria-pressed="lockShowStepper"
                            @click="chooseCustomLock"
                          >
                            自定义
                          </button>
                        </div>
                        <NInputNumber
                          v-if="lockShowStepper"
                          v-model:value="form.autoLockMinutes"
                          size="small"
                          class="set-number"
                          :theme-overrides="stepperTheme"
                          :min="1"
                          :max="1440"
                          :step="1"
                          :disabled="!form.requireAuth"
                          :input-props="{ 'aria-label': '自动锁定分钟数' }"
                        >
                          <template #suffix>分钟</template>
                        </NInputNumber>
                      </div>
                    </div>
                  </div>
                  <p class="set-group__foot" :class="{ 'is-warn': !form.requireAuth }">
                    {{ form.requireAuth ? "未登录的访问会被拒绝。" : "当前未启用登录，请仅在完全隔离的网络中使用。" }}
                  </p>
                </div>

                <!-- 两条状态都来自同一个 CSRF 令牌：合并为一行，避免重复 -->
                <div class="set-group">
                  <div class="set-group__title">会话</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">当前账户</span>
                      <span class="set-row-item__value">{{ username }}</span>
                    </div>
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        会话保护
                        <small>所有写操作都需要携带有效的会话令牌。</small>
                      </span>
                      <span class="set-badge" :class="csrfReady ? 'set-badge--ok' : 'set-badge--warn'">
                        <i aria-hidden="true" />{{ csrfReady ? "已启用" : "需重新登录" }}
                      </span>
                    </div>
                    <div class="set-row-item">
                      <span class="set-row-item__label">网络范围</span>
                      <span class="set-row-item__value">仅本机与局域网</span>
                    </div>
                  </div>
                </div>
              </section>

              <!-- 存储与文件目录 -->
              <section v-else-if="activeSection === 'storage'" key="storage" class="set-section" aria-labelledby="set-h-storage">
                <h2 id="set-h-storage" class="sr-only">存储与文件目录</h2>

                <div class="set-group">
                  <div class="set-group__title">系统目录</div>
                  <div class="set-card">
                    <div class="set-row-item has-copy">
                      <span class="set-row-item__label">数据目录</span>
                      <span class="set-row-item__value is-mono" :title="dataDirectoryDisplay">{{ dataDirectoryDisplay }}</span>
                      <button
                        class="set-copy"
                        type="button"
                        aria-label="复制数据目录"
                        :title="copiedKey === 'dataDir' ? '已复制' : '复制路径'"
                        @click="copyValue(dataDirectoryDisplay, 'dataDir')"
                      >
                        <Check v-if="copiedKey === 'dataDir'" :size="13" />
                        <Copy v-else :size="13" />
                      </button>
                    </div>
                    <div class="set-row-item has-copy">
                      <span class="set-row-item__label">备份目录</span>
                      <span class="set-row-item__value is-mono" :title="backupDirectoryDisplay">{{ backupDirectoryDisplay }}</span>
                      <button
                        class="set-copy"
                        type="button"
                        aria-label="复制备份目录"
                        :title="copiedKey === 'backupDir' ? '已复制' : '复制路径'"
                        @click="copyValue(backupDirectoryDisplay, 'backupDir')"
                      >
                        <Check v-if="copiedKey === 'backupDir'" :size="13" />
                        <Copy v-else :size="13" />
                      </button>
                    </div>
                  </div>
                  <p class="set-group__foot">由安装配置决定，修改后需要重启管理器才会生效。</p>
                </div>

                <div class="set-group">
                  <div class="set-group__title set-group__title--split">
                    <span>文件页可访问的目录</span>
                    <button class="set-link" type="button" @click="goFiles">
                      在文件中打开<ChevronRight :size="12" :stroke-width="2.4" aria-hidden="true" />
                    </button>
                  </div>
                  <div v-if="form.roots.length" class="set-card">
                    <div v-for="(root, index) in form.roots" :key="index" class="set-root">
                      <div class="set-root__head">
                        <NInput
                          v-model:value="root.label"
                          size="small"
                          class="set-root__name"
                          :theme-overrides="fieldTheme"
                          placeholder="名称，例如 影视库"
                          :input-props="{ 'aria-label': `第 ${index + 1} 个目录的名称` }"
                        />
                        <div class="set-segmented" role="group" :aria-label="`第 ${index + 1} 个目录的访问权限`">
                          <button
                            v-for="option in modeOptions"
                            :key="option.value"
                            class="set-seg"
                            :class="{ 'is-active': root.mode === option.value }"
                            type="button"
                            :aria-pressed="root.mode === option.value"
                            @click="root.mode = option.value"
                          >
                            {{ option.label }}
                          </button>
                        </div>
                        <button
                          class="set-root__remove"
                          type="button"
                          :aria-label="`移除目录 ${root.label.trim() || index + 1}`"
                          title="移除该目录"
                          @click="removeRoot(index)"
                        >
                          <Minus :size="11" :stroke-width="3.2" aria-hidden="true" />
                        </button>
                      </div>
                      <NInput
                        v-model:value="root.path"
                        size="small"
                        class="mono-input set-root__path-input"
                        :theme-overrides="fieldTheme"
                        placeholder="/path/to/directory"
                        :input-props="{ 'aria-label': `第 ${index + 1} 个目录的绝对路径` }"
                      >
                        <template #prefix><HardDrive :size="13" /></template>
                      </NInput>
                    </div>
                  </div>
                  <div v-else class="set-card set-empty">
                    <HardDrive :size="22" aria-hidden="true" />
                    <strong>还没有添加目录</strong>
                    <span>添加一个可读写目录后，即可在文件页中浏览与管理文件。</span>
                  </div>

                  <!-- macOS 列表下方的「+」按钮 -->
                  <div class="set-group__add">
                    <button class="set-add" type="button" @click="addRoot">
                      <span class="set-add__icon" aria-hidden="true"><Plus :size="13" :stroke-width="2.4" /></span>
                      <span>添加目录</span>
                    </button>
                  </div>
                  <p v-if="rootsError" class="set-inline-error" role="alert">
                    <ShieldAlert :size="13" aria-hidden="true" />{{ rootsError }}
                  </p>
                  <p v-else-if="rootsDraft" class="set-group__foot">填写目录路径后会自动保存。</p>
                  <p v-else class="set-group__foot">
                    {{ readWriteCount }} 个可读写 · {{ readOnlyCount }} 个只读。只读目录只能浏览与下载，不能上传、新建、重命名、移动或删除。
                  </p>
                </div>
              </section>

              <!-- 备份与恢复 -->
              <section v-else key="backup" class="set-section" aria-labelledby="set-h-backup">
                <h2 id="set-h-backup" class="sr-only">备份与恢复</h2>

                <div class="set-group">
                  <div class="set-group__title">自动备份</div>
                  <div class="set-card">
                    <div class="set-row-item">
                      <span class="set-row-item__label">
                        更新前自动备份
                        <small>安装或更新应用前，自动归档当前配置与数据库。</small>
                      </span>
                      <NSwitch v-model:value="form.autoBackup" size="small" aria-label="更新前自动备份" />
                    </div>
                    <div class="set-row-item set-row-item--wrap" :class="{ 'is-disabled': !form.autoBackup }">
                      <span class="set-row-item__label">
                        每个应用保留
                        <small>超出数量后，最旧的备份会被自动清理。</small>
                      </span>
                      <NInputNumber
                        v-model:value="form.retentionCount"
                        size="small"
                        class="set-number"
                        :theme-overrides="stepperTheme"
                        :min="1"
                        :max="100"
                        :step="1"
                        :disabled="!form.autoBackup"
                        :input-props="{ 'aria-label': '每个应用保留的备份份数' }"
                      >
                        <template #suffix>份</template>
                      </NInputNumber>
                    </div>
                  </div>
                  <p class="set-group__foot">
                    {{ form.autoBackup ? "备份保存在「存储与文件目录」中的备份目录。" : "自动备份已关闭，更新前不会创建归档。" }}
                  </p>
                </div>

                <div class="set-group">
                  <div class="set-card">
                    <button class="set-row-item is-action" type="button" @click="goBackups">
                      <span class="set-row-item__label">备份历史</span>
                      <span class="set-row-item__value">在「备份」中查看与恢复</span>
                      <ChevronRight :size="13" class="set-chevron" aria-hidden="true" />
                    </button>
                  </div>
                </div>
              </section>
            </Transition>
          </div>
        </div>
      </main>
    </div>

    <!-- 「立即更新」确认框：重启说明、回滚与目标版本 -->
    <NModal v-model:show="confirmApplyOpen" :mask-closable="true">
      <div class="wizard-modal set-apply-modal" role="dialog" aria-labelledby="set-apply-title">
        <header class="wizard-head">
          <div class="wizard-head__copy">
            <span class="wizard-head__eyebrow">{{ UPDATE_ACTIONS.apply }}</span>
            <span id="set-apply-title" class="wizard-head__title">
              {{ currentVersionText }} → {{ latestVersion }}
            </span>
            <span class="wizard-head__desc">更新期间面板会重启约 1 分钟，页面会自动恢复并显示结果。</span>
          </div>
          <button class="wizard-close" type="button" aria-label="关闭" @click="confirmApplyOpen = false">
            <X :size="16" />
          </button>
        </header>
        <div class="wizard-body">
          <div class="set-card">
            <div class="set-row-item">
              <span class="set-row-item__label">面板重启<small>约 1 分钟，期间无法打开设置页。</small></span>
              <span class="set-badge set-badge--warn"><i aria-hidden="true" />短暂中断</span>
            </div>
            <div class="set-row-item">
              <span class="set-row-item__label">应用与数据<small>已安装的应用继续运行，数据不会被删除。</small></span>
              <span class="set-badge set-badge--ok"><i aria-hidden="true" />不受影响</span>
            </div>
            <div class="set-row-item">
              <span class="set-row-item__label">失败处理<small>新版本未通过健康检查时自动回滚到当前版本。</small></span>
              <span class="set-badge"><i aria-hidden="true" />自动回滚</span>
            </div>
          </div>
          <p v-if="composeImageHint" class="set-group__foot">{{ composeImageHint }}</p>
        </div>
        <footer class="wizard-foot">
          <div class="wizard-foot__note"><ArrowDownToLine :size="13" /> 目标版本 {{ latestVersion }}</div>
          <div class="wizard-foot__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="confirmApplyOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" @click="confirmApplyUpdate">
              <ArrowDownToLine :size="13" />
              {{ UPDATE_ACTIONS.apply }}
            </button>
          </div>
        </footer>
      </div>
    </NModal>
  </div>
</template>
