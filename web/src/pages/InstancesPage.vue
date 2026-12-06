<script setup lang="ts">
/**
 * 启动台 — macOS 访达家族的应用管理窗口（窗口外壳见 styles/window.css）。
 *
 * 与「系统设置 / 文件 / 备份」共用同一套 Split-View：
 *  - 左侧：交通灯 + 搜索 + 状态分组（全部 / 运行中 / 已停止 / 自定义部署，线性图标 + 实时数量）+「前往 › App Store」；
 *  - 右侧：52px 统一工具栏（分组标题 + 「n 个应用 · m 运行中」副标题 + 刷新 + 网格/列表）、应用卡片 / macOS 表格；
 *  - 卡片（参考 CasaOS）：大图标 + 名称 + 状态，点击打开应用（已停止则启动），⋯ 或右键弹出菜单（打开 / 设置 / 日志 / 更新 / 卸载 + 重启 · 启动停止）；
 *  - 设置窗口（居中 NModal，macOS 统一工具栏）：「设置」标签直接编辑端口与挂载目录，保存即重建容器；「日志」标签内嵌日志面板；
 *  - 卸载使用 macOS 提示框确认（卡片菜单与设置窗口共用）；
 *  - TaskProgressPanel 任务弹窗与 ?focus=<id> 自动打开详情保持不变。
 * 数据全部来自真实实例接口（refreshInstances / getInstance / actions / uninstall）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NModal, useMessage } from "naive-ui";
import {
  ArrowRight,
  Check,
  CircleArrowUp,
  Container,
  Copy,
  Ellipsis,
  ExternalLink,
  Eye,
  EyeOff,
  FolderOpen,
  Grid2X2,
  LayoutGrid,
  List,
  Lock,
  Minus,
  Monitor,
  Play,
  Plus,
  Power,
  RefreshCw,
  RotateCw,
  ScrollText,
  Search,
  Settings2,
  ShieldAlert,
  Square,
  Store,
  Terminal,
  Trash2,
  X,
} from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import TaskProgressPanel from "@/components/TaskProgressPanel.vue";
import WindowControls from "@/components/WindowControls.vue";
import SetupFolderPicker from "@/components/SetupFolderPicker.vue";
import AppLogsPane from "@/components/AppLogsPane.vue";
import {
  apiErrorMessage,
  createInstanceAction,
  getInstance,
  browseHostDir,
  getInstanceConfig,
  revealInstanceSecrets,
  updateInstanceConfig,
  type InstanceConfig,
  type InstanceConfigMount,
  type InstanceConfigPort,
  getInstanceUpdatePreview,
  getTaskDetail,
  listInstanceUpdates,
  startInstanceUpdate,
  uninstallInstance,
  updateExternalInstance,
  type InstanceDetail,
  type InstanceUpdateItem,
  type InstanceUpdatePreview,
} from "@/api/client";
import { useModalKeyboard } from "@/composables/useFocusTrap";
import { isTerminalStatus } from "@/composables/useTaskStream";
import {
  isExternalInstance,
  isLoopbackBindIP,
  resolveInstanceWebTarget,
  validateExternalWebUrl,
} from "@/lib/externalInstances";
import { authState } from "@/stores/auth";
import { hostState, refreshInstances } from "@/stores/host";
import { formatDateTime } from "@/utils/format";

type GroupId = "all" | "running" | "stopped" | "custom" | "external";
type ViewMode = "grid" | "list";

const route = useRoute();
const router = useRouter();
const message = useMessage();

const loading = ref(false);
const refreshedAt = ref<Date | null>(null);
const loadError = ref("");
const detailOpen = ref(false);
const detailTab = ref<"info" | "logs">("info");
const detailLoading = ref(false);
const selected = ref<InstanceDetail | null>(null);

const actionTaskId = ref("");
const actionTaskTitle = ref("");
const actionModalOpen = ref(false);
const actionModalRef = ref<HTMLElement | null>(null);
const actionError = ref("");
/** 卸载确认提示框的目标实例（卡片菜单与设置窗口共用）。 */
const uninstallTarget = ref<InstanceDetail | null>(null);
const uninstallBusy = ref(false);
const uninstallError = ref("");
const pendingAction = ref<"start" | "stop" | "restart" | "config" | "update" | "uninstall" | "">("");
/** 正在执行操作的实例：卡片上显示转圈。 */
const pendingId = ref("");
const copiedKey = ref("");
let copyTimer: ReturnType<typeof setTimeout> | undefined;

const group = ref<GroupId>("all");
const viewMode = ref<ViewMode>("grid");
const query = ref("");
const showHiddenExternal = ref(false);
const scrolled = ref(false);
const canvas = ref<HTMLElement | null>(null);

type PendingKind = "start" | "stop" | "restart" | "config" | "update" | "uninstall";

/**
 * 占用全局操作锁：同一时间只允许一个实例操作（启动/停止/重启/保存设置/更新/卸载），
 * 避免两个任务的进度与状态互相覆盖。已有操作在进行时返回 false。
 */
function beginPending(instance: InstanceDetail, kind: PendingKind): boolean {
  if (pendingId.value) {
    message.info("已有操作正在进行，请等待它完成");
    return false;
  }
  pendingAction.value = kind;
  pendingId.value = instance.id;
  return true;
}

/** 释放操作锁：只释放仍属于该实例的锁，迟到的旧任务不会清掉新操作的锁。 */
function endPending(instanceId: string) {
  if (pendingId.value !== instanceId) return;
  pendingAction.value = "";
  pendingId.value = "";
}

/**
 * 跟随一个任务直到结束：按任务 ID 轮询任务详情（每个任务各自轮询，不共用事件流），
 * 结束后释放操作锁、刷新实例列表与设置窗口，并提示失败结果。返回任务终态（超时为 ""）。
 */
async function followTask(taskId: string, instanceId: string): Promise<string> {
  const terminal = await waitForTask(taskId, 15 * 60_000);
  endPending(instanceId);
  if (terminal === "timeout" || terminal === "unknown") {
    message.warning("任务仍在后台执行，可稍后在任务列表中查看结果");
    return "";
  }
  await refreshInstances({ includeHidden: showHiddenExternal.value }).catch(() => undefined);
  refreshedAt.value = new Date();
  if (selected.value) {
    const detail = await getInstance(selected.value.id).catch(() => null);
    if (detail && selected.value) selected.value = detail;
  }
  if (terminal !== "succeeded") message.warning("实例操作未成功，可在任务列表中查看日志");
  return terminal;
}

function actionLabel(action: string): string {
  return action === "start" ? "启动" : action === "stop" ? "停止" : "重启";
}

const instances = computed(() => hostState.instances);
const visibleInstances = computed(() =>
  showHiddenExternal.value ? instances.value : instances.value.filter((item) => !item.external?.hidden),
);
const hiddenExternalCount = computed(() => hostState.hiddenExternalCount);

const statusLabels: Record<string, string> = {
  running: "运行中",
  stopped: "已停止",
  deploying: "部署中",
  pending: "等待部署",
  failed: "失败",
  uninstalled: "已卸载",
};

const PENDING_LABELS = {
  start: "正在启动…",
  stop: "正在停止…",
  restart: "正在重启…",
  config: "正在应用配置…",
  update: "正在更新…",
  uninstall: "正在卸载…",
} as const;
const pendingLabel = computed(() => (pendingAction.value ? PENDING_LABELS[pendingAction.value] : ""));

function statusLabel(status: string): string {
  return statusLabels[status] ?? (status || "未知");
}

/** 状态胶囊（.set-badge，与备份窗口一致）：运行中绿 / 部署中与等待部署橙 / 失败红 / 其余灰。 */
function capsuleClass(status: string): string {
  const tone = statusClass(status);
  if (tone === "is-good") return "set-badge--ok";
  if (tone === "is-warn") return "set-badge--warn";
  if (tone === "is-bad") return "set-badge--danger";
  return "";
}

/** 图标色调：与桌面主网格同一套规则（停止 / 等待部署变淡去饱和，失败红点，部署中橙点）。 */
function iconTone(instance: InstanceDetail): "running" | "warning" | "failed" | "muted" {
  if (instance.status === "failed") return "failed";
  if (instance.status === "deploying") return "warning";
  if (instance.status === "stopped" || instance.status === "uninstalled" || instance.status === "pending") return "muted";
  return "running";
}

function statusClass(status: string): string {
  if (status === "running") return "is-good";
  if (status === "failed") return "is-bad";
  if (status === "deploying" || status === "pending") return "is-warn";
  return "is-muted";
}

/** 自定义部署实例：来自应用中心的「新增自定义应用（直接部署到系统）」。 */
function isCustom(instance: InstanceDetail | null | undefined): boolean {
  return instance?.source === "custom" || Boolean(instance?.custom);
}

/** 外部 Docker 容器：从宿主机无感发现的非面板部署容器 / Compose 项目。 */
function isExternal(instance: InstanceDetail | null | undefined): boolean {
  return isExternalInstance(instance);
}

function appIconSrc(instance: InstanceDetail): string {
  if (isCustom(instance) || isExternal(instance)) return instance.iconUrl || "";
  return "";
}

function appIconColor(instance: InstanceDetail): string {
  return instance.custom?.iconColor || instance.external?.iconColor || "";
}

function appIconUseCatalog(instance: InstanceDetail): boolean {
  return !isExternal(instance) || Boolean(instance.iconUrl);
}

function portURL(port: { hostPort: number; protocol: string }): string {
  const scheme = port.protocol === "https" ? "https" : "http";
  return `${scheme}://${window.location.hostname}:${port.hostPort}`;
}

function webTarget(instance: InstanceDetail) {
  return resolveInstanceWebTarget(instance, window.location.hostname);
}

function openWeb(instance: InstanceDetail) {
  const target = webTarget(instance);
  if (target.url) {
    window.open(target.url, "_blank", "noopener,noreferrer");
    return;
  }
  if (target.loopbackOnly && target.port) {
    message.info(`「${instance.name}」仅监听本机 127.0.0.1:${target.port.hostPort}，可在详情中填写自定义访问地址`);
    return;
  }
  message.info("该实例没有暴露访问端口");
}

function primaryPort(instance: InstanceDetail | null | undefined): string {
  if (!instance) return "—";
  if (instance.external?.webUrl) return "自定义";
  const port = instance.ports?.[0];
  if (!port) return "—";
  return isLoopbackBindIP(port.bindIp) ? `${port.hostPort} (本机)` : String(port.hostPort);
}

/** 卡片副信息：优先显示主访问端口（直观看清入口），无端口时回退版本或容器数。 */
function tileMetaDetail(instance: InstanceDetail): string {
  if (instance.external?.webUrl) return "自定义入口";
  const port = instance.ports?.[0];
  if (port) return isLoopbackBindIP(port.bindIp) ? `:${port.hostPort} 本机` : `:${port.hostPort}`;
  const ver = instance.templateVersion?.trim();
  if (ver) return /^v/i.test(ver) ? ver : `v${ver}`;
  if (isExternal(instance) && (instance.external?.containerCount ?? 0) > 1) {
    return `${instance.external?.containerCount} 个容器`;
  }
  return "";
}

/** 卡片底部主操作：运行中且有入口 → 打开；已停止/失败 → 启动；其余 → 设置/详情。 */
function tilePrimaryAction(instance: InstanceDetail): "open" | "start" | "detail" {
  if (canOpen(instance)) return "open";
  if (instance.status === "stopped" || instance.status === "failed") return "start";
  return "detail";
}

/* ---------- 分组 / 搜索 ---------- */

const counts = computed(() => ({
  all: visibleInstances.value.length,
  running: visibleInstances.value.filter((item) => item.status === "running").length,
  stopped: visibleInstances.value.filter((item) => item.status === "stopped").length,
  custom: visibleInstances.value.filter((item) => isCustom(item)).length,
  external: visibleInstances.value.filter((item) => isExternal(item)).length,
}));

const groups: { id: GroupId; label: string; tone: string; icon: typeof List }[] = [
  { id: "all", label: "全部应用", tone: "blue", icon: LayoutGrid },
  { id: "running", label: "运行中", tone: "green", icon: Play },
  { id: "stopped", label: "已停止", tone: "gray", icon: Square },
  { id: "custom", label: "自定义部署", tone: "violet", icon: Terminal },
  { id: "external", label: "外部容器", tone: "orange", icon: Container },
];

const groupLabel = computed(() => groups.find((item) => item.id === group.value)?.label ?? "全部应用");

const filtered = computed(() => {
  const needle = query.value.trim().toLowerCase();
  return visibleInstances.value.filter((instance) => {
    if (group.value === "running" && instance.status !== "running") return false;
    if (group.value === "stopped" && instance.status !== "stopped") return false;
    if (group.value === "custom" && !isCustom(instance)) return false;
    if (group.value === "external" && !isExternal(instance)) return false;
    if (!needle) return true;
    const extHaystack = `${instance.external?.image ?? ""} ${instance.external?.composeProject ?? ""} ${instance.external?.defaultName ?? ""}`;
    return `${instance.name} ${instance.appId} ${instance.id} ${extHaystack}`.toLowerCase().includes(needle);
  });
});

async function toggleShowHiddenExternal() {
  showHiddenExternal.value = !showHiddenExternal.value;
  if (showHiddenExternal.value) group.value = "external";
  await load();
}

function onScroll(event: Event) {
  const next = (event.target as HTMLElement).scrollTop > 4;
  if (next !== scrolled.value) scrolled.value = next;
}

/* ---------- 数据装载 ---------- */

/* ---------- 应用更新 ---------- */

/** instanceId → 可更新到的版本（来自 GET /instances/updates，按当前应用目录计算）。 */
const updates = ref<Record<string, InstanceUpdateItem>>({});
const updateOpen = ref(false);
const updateLoading = ref(false);
const updateError = ref("");
const updatePreview = ref<InstanceUpdatePreview | null>(null);
const updateAcceptRisks = ref(false);
const updateBusy = ref(false);

async function loadUpdates() {
  try {
    const list = await listInstanceUpdates();
    updates.value = Object.fromEntries(list.map((item) => [item.instanceId, item]));
  } catch {
    updates.value = {};
  }
}

function updateFor(instance: InstanceDetail | null | undefined): InstanceUpdateItem | undefined {
  return instance ? updates.value[instance.id] : undefined;
}

async function openUpdate(instance: InstanceDetail) {
  updateOpen.value = true;
  updateLoading.value = true;
  updateError.value = "";
  updatePreview.value = null;
  updateAcceptRisks.value = false;
  try {
    updatePreview.value = await getInstanceUpdatePreview(instance.id);
  } catch (error) {
    updateError.value = apiErrorMessage(error);
  } finally {
    updateLoading.value = false;
  }
}

/** 同一仓库只换 tag 时只显示 tag，仓库变化时显示完整镜像名。 */
function splitImage(ref?: string): [string, string] {
  if (!ref) return ["", ""];
  const at = ref.indexOf("@");
  if (at > 0) return [ref.slice(0, at), ref.slice(at + 1, at + 20)];
  const colon = ref.lastIndexOf(":");
  return colon > ref.lastIndexOf("/") ? [ref.slice(0, colon), ref.slice(colon + 1)] : [ref, ""];
}

function imageRepo(image: { service: string; from?: string; to?: string }): string {
  const [from] = splitImage(image.from);
  const [to] = splitImage(image.to);
  return from && to && from !== to ? image.service : to || from || image.service;
}

function imageTag(ref: string | undefined, image: { from?: string; to?: string }): string {
  const sameRepo = splitImage(image.from)[0] === splitImage(image.to)[0];
  return sameRepo ? splitImage(ref)[1] : ref || "";
}

const canConfirmUpdate = computed(() => {
  const preview = updatePreview.value;
  if (!preview?.available || preview.blocked || updateBusy.value) return false;
  return preview.newRisks.length === 0 || updateAcceptRisks.value;
});

async function confirmUpdate() {
  const preview = updatePreview.value;
  if (!preview || !canConfirmUpdate.value) return;
  if (!authState.csrfToken) {
    updateError.value = "会话缺少 CSRF token，请重新登录。";
    return;
  }
  const target = instances.value.find((item) => item.id === preview.instanceId);
  if (!target || !beginPending(target, "update")) return;
  updateBusy.value = true;
  updateError.value = "";
  try {
    const key = globalThis.crypto?.randomUUID?.() ?? `update-${Date.now()}`;
    const response = await startInstanceUpdate(
      preview.instanceId,
      { targetVersion: preview.latestVersion, acceptRisks: updateAcceptRisks.value },
      { csrfToken: authState.csrfToken, idempotencyKey: key },
    );
    updateOpen.value = false;
    actionTaskId.value = response.taskId;
    actionTaskTitle.value = `更新 ${preview.name} 到 ${preview.latestVersion}`;
    actionModalOpen.value = true;
    void followTask(response.taskId, target.id).then(loadUpdates);
  } catch (error) {
    endPending(target.id);
    updateError.value = apiErrorMessage(error);
  } finally {
    updateBusy.value = false;
  }
}

async function load() {
  loading.value = true;
  loadError.value = "";
  try {
    await refreshInstances({ includeHidden: showHiddenExternal.value });
    void loadUpdates();
    refreshedAt.value = new Date();
  } catch (error) {
    loadError.value = apiErrorMessage(error);
  } finally {
    loading.value = false;
  }
}

const revealedSecrets = ref<Record<string, string> | null>(null);
const revealingSecrets = ref(false);

async function toggleRevealSecrets() {
  const target = selected.value;
  if (!target) return;
  if (revealedSecrets.value) {
    revealedSecrets.value = null;
    return;
  }
  if (!authState.csrfToken) {
    message.warning("会话缺少 CSRF token，请重新登录");
    return;
  }
  revealingSecrets.value = true;
  try {
    const res = await revealInstanceSecrets(target.id, { csrfToken: authState.csrfToken });
    if (selected.value?.id === target.id) {
      revealedSecrets.value = res.secrets ?? {};
    }
  } catch (error) {
    message.error(apiErrorMessage(error));
  } finally {
    revealingSecrets.value = false;
  }
}

async function openDetail(instance: InstanceDetail, tab: "info" | "logs" = "info") {
  const switched = selected.value?.id !== instance.id || !detailOpen.value;
  selected.value = instance;
  detailTab.value = instance.status === "uninstalled" ? "info" : tab;
  if (switched) {
    configCache.value = null;
    revealedSecrets.value = null;
    resetEdit();
    syncExternalPrefDraft(instance);
    void loadConfig(instance.id);
  }
  copiedKey.value = "";
  detailOpen.value = true;
  detailLoading.value = true;
  try {
    const detail = await getInstance(instance.id);
    if (selected.value?.id === instance.id) {
      selected.value = detail;
      if (!extPrefChanged.value) syncExternalPrefDraft(detail);
    }
  } catch (error) {
    message.warning(apiErrorMessage(error));
  } finally {
    detailLoading.value = false;
  }
}

/* ---------- 设置表单（参考 CasaOS 应用设置）：端口与挂载目录直接编辑，保存即重建容器 ---------- */

interface PortDraft extends InstanceConfigPort {
  key: string;
  input: string;
  containerInput: string;
  isNew?: boolean;
}
interface MountDraft extends InstanceConfigMount {
  key: string;
  isNew?: boolean;
}

const configLoading = ref(false);
const configError = ref("");
const editSaving = ref(false);
const editError = ref("");
const portDraft = ref<PortDraft[]>([]);
const mountDraft = ref<MountDraft[]>([]);
const configCache = ref<InstanceConfig | null>(null);
const mountPicker = ref<MountDraft | null>(null);
let draftSeq = 0;

function toPortDraft(port: InstanceConfigPort): PortDraft {
  return { ...port, key: `p${draftSeq++}`, input: String(port.hostPort), containerInput: String(port.containerPort) };
}
function toMountDraft(mount: InstanceConfigMount): MountDraft {
  return { ...mount, key: `m${draftSeq++}` };
}

function portNumber(value: string): number | null {
  const v = value.trim();
  if (!/^\d{1,5}$/.test(v)) return null;
  const n = Number(v);
  return n >= 1 && n <= 65535 ? n : null;
}
function portLabel(port: PortDraft): string {
  return port.extra ? "新端口" : `「${port.name}」`;
}
const portDraftProblem = computed(() => {
  const hosts = new Set<string>();
  const containers = new Set<string>();
  for (const port of portDraft.value) {
    const host = portNumber(port.input);
    if (host === null) return `${portLabel(port)}的宿主端口需为 1-65535 的数字`;
    const container = portNumber(port.containerInput);
    if (container === null) return `${portLabel(port)}的容器端口需为 1-65535 的数字`;
    const proto = port.protocol.replace(/6$/, "");
    if (hosts.has(`${host}/${proto}`)) return `宿主端口 ${host} 重复`;
    if (containers.has(`${container}/${proto}`)) return `容器端口 ${container} 被重复映射`;
    hosts.add(`${host}/${proto}`);
    containers.add(`${container}/${proto}`);
  }
  return "";
});
const portDraftChanged = computed(() => {
  const original = configCache.value?.ports ?? [];
  if (portDraft.value.length !== original.length) return true;
  return portDraft.value.some((port, i) => {
    const o = original[i];
    return !o || port.input.trim() !== String(o.hostPort) || port.containerInput.trim() !== String(o.containerPort) || port.protocol !== o.protocol;
  });
});

function cleanPath(value: string | undefined): string {
  const v = (value ?? "").trim().replace(/\/+/g, "/");
  return v.length > 1 ? v.replace(/\/$/, "") : v;
}
const mountDraftProblem = computed(() => {
  const targets = new Set<string>();
  for (const mount of mountDraft.value) {
    const name = mount.isNew ? "新挂载" : `「${mount.role}」`;
    const target = cleanPath(mount.target);
    if (!target.startsWith("/")) return `${name}的容器路径必须是以 / 开头的绝对路径`;
    if (targets.has(target)) return `容器路径 ${target} 重复`;
    targets.add(target);
    if (mount.type === "volume") continue;
    const host = cleanPath(mount.hostPath);
    if (!host.startsWith("/")) return `${name}的宿主路径必须是绝对路径`;
    if (host.split("/").includes("..")) return "路径不能包含 ..";
  }
  return "";
});
const mountDraftChanged = computed(() => {
  const original = configCache.value?.mounts ?? [];
  if (mountDraft.value.length !== original.length) return true;
  return mountDraft.value.some((mount, i) => {
    const o = original[i];
    return !o || cleanPath(mount.hostPath) !== cleanPath(o.hostPath) || cleanPath(mount.target) !== cleanPath(o.target) || mount.mode !== o.mode;
  });
});
const editProblem = computed(() => portDraftProblem.value || mountDraftProblem.value);
const editChanged = computed(
  () => !isExternal(selected.value) && Boolean(configCache.value) && (portDraftChanged.value || mountDraftChanged.value),
);

/* ---------- 外部 Docker 容器的面板显示偏好（显示名称 / 访问地址 / 桌面显隐 / 面板隐藏） ---------- */

const extNameDraft = ref("");
const extWebUrlDraft = ref("");
const extShowDesktopDraft = ref<number>(-1);
const extPrefSaving = ref(false);
const extPrefError = ref("");

function externalDisplayNameOrigin(instance: InstanceDetail | null | undefined): string {
  if (!instance?.external) return "";
  return instance.name !== instance.external.defaultName ? instance.name : "";
}

function syncExternalPrefDraft(instance: InstanceDetail | null | undefined) {
  extPrefError.value = "";
  extPrefSaving.value = false;
  if (!instance?.external) {
    extNameDraft.value = "";
    extWebUrlDraft.value = "";
    extShowDesktopDraft.value = -1;
    return;
  }
  extNameDraft.value = externalDisplayNameOrigin(instance);
  extWebUrlDraft.value = instance.external.webUrl || "";
  extShowDesktopDraft.value = instance.external.showDesktopMode ?? -1;
}

const extPrefProblem = computed(() => {
  if (!isExternal(selected.value)) return "";
  if (Array.from(extNameDraft.value.trim()).length > 64) return "显示名称不能超过 64 个字符";
  return validateExternalWebUrl(extWebUrlDraft.value);
});

const extPrefChanged = computed(() => {
  const cur = selected.value;
  if (!cur?.external) return false;
  return (
    extNameDraft.value.trim() !== externalDisplayNameOrigin(cur) ||
    extWebUrlDraft.value.trim() !== (cur.external.webUrl || "") ||
    extShowDesktopDraft.value !== (cur.external.showDesktopMode ?? -1)
  );
});

async function saveExternalPrefs() {
  const cur = selected.value;
  if (!cur || !isExternal(cur) || extPrefSaving.value || extPrefProblem.value || !extPrefChanged.value) return;
  if (!authState.csrfToken) {
    extPrefError.value = "会话缺少 CSRF token，请重新登录。";
    return;
  }
  extPrefSaving.value = true;
  extPrefError.value = "";
  try {
    const updated = await updateExternalInstance(
      cur.id,
      {
        displayName: extNameDraft.value.trim(),
        webUrl: extWebUrlDraft.value.trim(),
        showDesktop: extShowDesktopDraft.value,
      },
      authState.csrfToken,
    );
    selected.value = updated;
    syncExternalPrefDraft(updated);
    await refreshInstances({ includeHidden: showHiddenExternal.value }).catch(() => undefined);
    refreshedAt.value = new Date();
    message.success("已保存外部容器偏好设置");
  } catch (error) {
    extPrefError.value = apiErrorMessage(error);
  } finally {
    extPrefSaving.value = false;
  }
}

async function toggleExternalDesktop(instance: InstanceDetail) {
  if (!isExternal(instance) || !authState.csrfToken) return;
  const nextMode = instance.external?.showOnDesktop ? 0 : 1;
  try {
    const updated = await updateExternalInstance(instance.id, { showDesktop: nextMode }, authState.csrfToken);
    if (selected.value?.id === instance.id) {
      selected.value = updated;
      syncExternalPrefDraft(updated);
    }
    await refreshInstances({ includeHidden: showHiddenExternal.value }).catch(() => undefined);
    message.success(nextMode === 1 ? `已将「${updated.name}」显示在桌面` : `已将「${updated.name}」从桌面隐藏`);
  } catch (error) {
    message.error(apiErrorMessage(error));
  }
}

async function toggleExternalHidden(instance: InstanceDetail) {
  if (!isExternal(instance) || !authState.csrfToken) return;
  const nextHidden = !instance.external?.hidden;
  try {
    const updated = await updateExternalInstance(instance.id, { hidden: nextHidden }, authState.csrfToken);
    if (nextHidden && selected.value?.id === instance.id && !showHiddenExternal.value) {
      detailOpen.value = false;
      selected.value = null;
    } else if (selected.value?.id === instance.id) {
      selected.value = updated;
      syncExternalPrefDraft(updated);
    }
    await refreshInstances({ includeHidden: showHiddenExternal.value }).catch(() => undefined);
    message.success(
      nextHidden
        ? `已从面板隐藏「${updated.name}」（底层容器不受影响，可在外部容器分组恢复）`
        : `已恢复显示「${updated.name}」`,
    );
  } catch (error) {
    message.error(apiErrorMessage(error));
  }
}

/** 把草稿恢复成服务器上的配置。 */
function resetEdit() {
  const config = configCache.value;
  editSaving.value = false;
  editError.value = "";
  mountPicker.value = null;
  portDraft.value = config ? config.ports.map(toPortDraft) : [];
  mountDraft.value = config ? config.mounts.map(toMountDraft) : [];
}

async function loadConfig(instanceId: string) {
  configLoading.value = true;
  configError.value = "";
  try {
    const config = await getInstanceConfig(instanceId);
    if (selected.value?.id !== instanceId) return;
    configCache.value = config;
    resetEdit();
  } catch (error) {
    if (selected.value?.id !== instanceId) return;
    configCache.value = null;
    configError.value = apiErrorMessage(error);
    resetEdit();
  } finally {
    configLoading.value = false;
  }
}

function addPort() {
  portDraft.value.push({ key: `p${draftSeq++}`, name: "", hostPort: 0, containerPort: 0, protocol: "tcp", extra: true, isNew: true, input: "", containerInput: "" });
}
function removePort(port: PortDraft) {
  portDraft.value = portDraft.value.filter((p) => p.key !== port.key);
}
function addMount() {
  const n = mountDraft.value.filter((m) => m.extra).length + 1;
  const draft: MountDraft = { key: `m${draftSeq++}`, role: `extra-${Date.now().toString(36)}-${n}`, hostPath: "", target: "", mode: "rw", type: "bind", extra: true, isNew: true };
  mountDraft.value.push(draft);
  mountPicker.value = draft;
}
function removeMount(mount: MountDraft) {
  mountDraft.value = mountDraft.value.filter((m) => m.key !== mount.key);
}
function pickMountPath(path: string) {
  const draft = mountPicker.value;
  if (draft) {
    draft.hostPath = path;
    if (draft.isNew && !draft.target.trim()) draft.target = "/" + (path.split("/").filter(Boolean).pop() ?? "data");
  }
  mountPicker.value = null;
}
const pickerPlaces = computed(() => {
  const places: { name: string; path: string; freeBytes: number; writable: boolean }[] = [];
  const root = configCache.value?.dataRoot;
  if (root) places.push({ name: "应用数据", path: root, freeBytes: 0, writable: true });
  places.push({ name: "宿主机根目录", path: "/", freeBytes: 0, writable: true });
  return places;
});

/** 保存：一次提交端口与挂载；后端写入新的 compose 文件并重建容器（运行中的应用会短暂中断）。 */
async function saveEdit() {
  const instance = selected.value;
  if (!instance || editSaving.value || editProblem.value || !editChanged.value) return;
  if (!authState.csrfToken) {
    editError.value = "会话缺少 CSRF token，请重新登录。";
    return;
  }
  if (!beginPending(instance, "config")) return;
  editSaving.value = true;
  editError.value = "";
  try {
    const body = {
      ports: portDraft.value.map(({ key, input, containerInput, isNew, ...port }) => ({
        ...port,
        hostPort: Number(input.trim()),
        containerPort: Number(containerInput.trim()),
      })),
      mounts: mountDraft.value.map(({ key, isNew, ...mount }) => ({
        ...mount,
        hostPath: mount.type === "volume" ? mount.hostPath : cleanPath(mount.hostPath),
        target: cleanPath(mount.target),
      })),
    };
    const response = await updateInstanceConfig(instance.id, body, {
      csrfToken: authState.csrfToken,
      idempotencyKey: globalThis.crypto?.randomUUID?.() ?? `config-${Date.now()}`,
    });
    editSaving.value = false;
    actionTaskId.value = response.taskId;
    actionTaskTitle.value = `应用设置 · ${instance.name}`;
    actionModalOpen.value = true;
    void followTask(response.taskId, instance.id).then(() => {
      if (selected.value?.id === instance.id) void loadConfig(instance.id);
    });
  } catch (error) {
    endPending(instance.id);
    editError.value = apiErrorMessage(error);
    editSaving.value = false;
  }
}

/** 关闭设置窗口：有未保存的端口/挂载修改时先确认是否放弃。 */
const confirmDiscard = ref(false);
function requestCloseDetail() {
  if (editSaving.value || extPrefSaving.value) return;
  if (editChanged.value || extPrefChanged.value) {
    confirmDiscard.value = true;
    return;
  }
  detailOpen.value = false;
}
/** 点击遮罩关闭；忽略来自提示框、菜单、消息等浮层（它们被传送到 body，也算「窗口外」）的点击。 */
function onDetailMaskClick(event: MouseEvent) {
  const target = event.target instanceof Element ? event.target : null;
  if (target?.closest(".fm-scrim, .fm-menu-layer, .n-message-container, .n-modal-container .wizard-modal")) return;
  if (mountPicker.value || uninstallTarget.value || confirmDiscard.value) return;
  requestCloseDetail();
}
function discardAndClose() {
  confirmDiscard.value = false;
  resetEdit();
  syncExternalPrefDraft(selected.value);
  detailOpen.value = false;
}

watch(detailOpen, (open) => {
  if (!open) {
    confirmDiscard.value = false;
    detailTab.value = "info";
    configCache.value = null;
    resetEdit();
    syncExternalPrefDraft(null);
  }
});

/* ---------- 卡片菜单（参考 CasaOS：⋯ 按钮或右键弹出） ---------- */

const menuOpen = ref(false);
const menuAt = ref({ x: 0, y: 0 });
const menuTarget = ref<InstanceDetail | null>(null);

function openCardMenu(instance: InstanceDetail, event: MouseEvent) {
  menuTarget.value = instance;
  const width = 220;
  const height = 270;
  let x = event.clientX;
  let y = event.clientY;
  const anchor = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
  if (event.type === "click" && anchor) {
    const rect = anchor.getBoundingClientRect();
    x = rect.right - width;
    y = rect.bottom + 4 + height > window.innerHeight - 10 ? rect.top - height - 4 : rect.bottom + 4;
  }
  menuAt.value = {
    x: Math.max(8, Math.min(x, window.innerWidth - width - 10)),
    y: Math.max(8, Math.min(y, window.innerHeight - height - 10)),
  };
  menuOpen.value = true;
  void nextTick(() => window.addEventListener("scroll", closeCardMenu, { once: true, capture: true }));
}
function closeCardMenu() {
  menuOpen.value = false;
}

function onMenuKeydown(event: KeyboardEvent) {
  if (event.key !== "Escape") return;
  event.preventDefault();
  closeCardMenu();
}

watch(menuOpen, (open) => {
  if (open) window.addEventListener("keydown", onMenuKeydown, true);
  else window.removeEventListener("keydown", onMenuKeydown, true);
});

function canOpen(instance: InstanceDetail): boolean {
  return instance.status === "running" && Boolean(webTarget(instance).url);
}

async function handleCardMenu(
  key: "open" | "settings" | "logs" | "update" | "uninstall" | "restart" | "power" | "desktop" | "hide",
) {
  const instance = menuTarget.value;
  menuOpen.value = false;
  if (!instance) return;
  if (key === "open") openWeb(instance);
  else if (key === "settings") await openDetail(instance);
  else if (key === "logs") await openDetail(instance, "logs");
  else if (key === "update") await openUpdate(instance);
  else if (key === "desktop") await toggleExternalDesktop(instance);
  else if (key === "hide") await toggleExternalHidden(instance);
  else if (key === "uninstall") askUninstall(instance);
  else if (key === "restart") await runAction(instance, "restart");
  else if (key === "power") await runAction(instance, instance.status === "running" ? "stop" : "start");
}

/** 点击卡片：运行中且可访问直接打开；无外部可访问地址时打开详情；已停止先启动。 */
async function launch(instance: InstanceDetail) {
  if (pendingId.value === instance.id) return;
  const target = webTarget(instance);
  if ((!target.url && !target.loopbackOnly) || instance.status === "uninstalled" || instance.status === "deploying") {
    await openDetail(instance);
    return;
  }
  if (target.loopbackOnly && instance.status === "running") {
    await openDetail(instance);
    return;
  }
  if (instance.status === "running") {
    openWeb(instance);
    return;
  }
  message.info(`正在启动「${instance.name}」，启动完成后再次点击即可打开`);
  await runAction(instance, "start");
}

function launchTitle(instance: InstanceDetail): string {
  const target = webTarget(instance);
  if (!target.url) return "详情";
  if (instance.status === "running") return "打开";
  if (instance.status === "stopped" || instance.status === "failed") return "启动";
  return statusLabel(instance.status);
}

/** 刷新详情窗口里的实例：若该实例已从列表消失则关闭窗口。 */
async function syncSelected() {
  const current = selected.value;
  if (!current) return;
  const fresh = hostState.instances.find((item) => item.id === current.id);
  if (!fresh) {
    detailOpen.value = false;
    selected.value = null;
    return;
  }
  selected.value = fresh;
}

watch(() => hostState.instances, () => void syncSelected());

/* ---------- 操作 / 卸载 ---------- */

function actionDisabled(instance: InstanceDetail, action: "start" | "stop" | "restart"): boolean {
  if (instance.status === "uninstalled") return true;
  if (action === "start") return instance.status === "running" || instance.status === "deploying";
  if (action === "stop") return instance.status === "stopped";
  return false;
}

/** 等待任务结束（轮询任务详情）。返回终态；连续读取失败返回 "unknown"，超过 maxMs 返回 "timeout"。 */
async function waitForTask(taskId: string, maxMs = 5 * 60_000): Promise<string> {
  const started = Date.now();
  let failures = 0;
  while (Date.now() - started < maxMs) {
    const detail = await getTaskDetail(taskId).catch(() => null);
    if (detail && isTerminalStatus(detail.status)) return detail.status;
    failures = detail ? 0 : failures + 1;
    if (failures > 5) return "unknown";
    await new Promise((resolve) => setTimeout(resolve, 700));
  }
  return "timeout";
}

async function runAction(instance: InstanceDetail, action: "start" | "stop" | "restart") {
  actionError.value = "";
  if (!authState.csrfToken) {
    actionError.value = "会话缺少 CSRF token，请重新登录。";
    return;
  }
  if (!beginPending(instance, action)) return;
  try {
    const key = globalThis.crypto?.randomUUID?.() ?? `action-${Date.now()}`;
    const response = await createInstanceAction(instance.id, action, {
      csrfToken: authState.csrfToken,
      idempotencyKey: key,
    });
    actionTaskId.value = response.taskId;
    actionTaskTitle.value = `${actionLabel(action)} ${instance.name}`;
    if (!actionModalOpen.value) actionModalOpen.value = true;
    void followTask(response.taskId, instance.id);
  } catch (error) {
    endPending(instance.id);
    actionError.value = apiErrorMessage(error);
    message.error(actionError.value);
  }
}

function askUninstall(instance: InstanceDetail) {
  uninstallError.value = "";
  uninstallTarget.value = instance;
}

/** 卸载：停止 compose 项目、标记已卸载并清理自定义元信息。 */
async function runUninstall() {
  const instance = uninstallTarget.value;
  if (!instance || uninstallBusy.value) return;
  if (!authState.csrfToken) {
    uninstallError.value = "会话缺少 CSRF token，请重新登录。";
    return;
  }
  if (!beginPending(instance, "uninstall")) return;
  uninstallBusy.value = true;
  uninstallError.value = "";
  try {
    const response = await uninstallInstance(instance.id, authState.csrfToken);
    // 后端先 compose down 停止并移除容器，成功后才标记已卸载。
    const status = await waitForTask(response.taskId, 5 * 60_000);
    if (status !== "succeeded") {
      const detail = await getTaskDetail(response.taskId).catch(() => null);
      uninstallError.value =
        status === "timeout" || status === "unknown"
          ? "卸载仍在后台执行，可稍后在任务列表中查看结果"
          : `卸载失败：${detail?.errorMessage || "停止容器失败"}。应用未被卸载。`;
      await refreshInstances().catch(() => undefined);
      return;
    }
    message.success(isExternal(instance) ? `已删除外部容器「${instance.name}」` : `已卸载「${instance.name}」`);
    uninstallTarget.value = null;
    if (selected.value?.id === instance.id) {
      detailOpen.value = false;
      selected.value = null;
    }
    await refreshInstances({ includeHidden: showHiddenExternal.value });
    refreshedAt.value = new Date();
  } catch (error) {
    uninstallError.value = apiErrorMessage(error);
  } finally {
    endPending(instance.id);
    uninstallBusy.value = false;
  }
}

/* ---------- 复制 ---------- */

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

/* ---------- 杂项 ---------- */

const viewportWidth = ref(typeof window === "undefined" ? 1440 : window.innerWidth);
function syncViewport() {
  viewportWidth.value = window.innerWidth;
}

function goStore() {
  void router.push("/store");
}

function closeActionModal() {
  actionModalOpen.value = false;
}

/* ---------- 初始化 ---------- */

void load().then(async () => {
  const focus = typeof route.query.focus === "string" ? route.query.focus : "";
  if (!focus) return;
  const found =
    hostState.instances.find((item) => item.id === focus) ?? hostState.instances.find((item) => item.appId === focus);
  if (found) await openDetail(found);
});

onMounted(() => {
  syncViewport();
  window.addEventListener("resize", syncViewport, { passive: true });
});

onBeforeUnmount(() => {
  window.removeEventListener("resize", syncViewport);
  window.removeEventListener("keydown", onMenuKeydown, true);
  if (copyTimer) clearTimeout(copyTimer);
});
</script>

<template>
  <div class="ac-page ia-page">
    <h1 class="sr-only">启动台</h1>
    <div class="ac-panel ia-window window-split">
      <!-- 手机上的 iOS 导航栏（≥900px 隐藏，交通灯与工具栏标题取代整行标题栏） -->
      <header class="ac-header ia-window__header">
        <WindowControls variant="back" />
        <div class="ac-title">启动台</div>
      </header>

      <!-- 左侧：访达式侧栏——交通灯 + 搜索 + 应用分组 + 前往 -->
      <aside class="ia-sidebar window-sidebar window-sidebar--finder" aria-label="应用分组">
        <div class="window-sidebar__top">
          <WindowControls />
        </div>

        <div class="window-sidebar__body">
          <label class="window-search ia-search">
            <Search :size="13" class="window-search__icon" aria-hidden="true" />
            <input v-model="query" class="window-search__input" type="text" placeholder="搜索应用" aria-label="搜索应用">
            <button v-if="query" class="window-search__clear" type="button" aria-label="清空搜索" @click.prevent="query = ''">
              <X :size="10" :stroke-width="3" />
            </button>
          </label>

          <div class="window-sidebar__section">
            <div class="window-sidebar__heading">应用</div>
            <div class="window-sidebar__list" role="tablist" aria-label="应用分组">
              <button
                v-for="item in groups"
                :key="item.id"
                class="set-nav__item"
                :class="{ 'is-active': group === item.id }"
                type="button"
                role="tab"
                :aria-selected="group === item.id"
                @click="group = item.id"
              >
                <component
                  :is="item.icon"
                  :size="16"
                  :stroke-width="1.8"
                  class="window-sidebar__glyph"
                  :class="`is-${item.tone}`"
                  aria-hidden="true"
                />
                <span class="set-nav__label">{{ item.label }}</span>
                <span class="set-nav__count">{{ counts[item.id] }}</span>
              </button>
            </div>
          </div>

          <div class="window-sidebar__section window-sidebar__section--links">
            <div class="window-sidebar__heading">前往</div>
            <div class="window-sidebar__list">
              <button class="set-nav__item" type="button" aria-label="前往 App Store" title="前往 App Store" @click="goStore">
                <Store :size="16" :stroke-width="1.8" class="window-sidebar__glyph" aria-hidden="true" />
                <span class="set-nav__label">App Store</span>
              </button>
            </div>
          </div>

          <div class="window-sidebar__foot">
            <span class="window-sidebar__status" :class="counts.running ? 'is-ok' : 'is-idle'">
              <i aria-hidden="true" />
              {{ counts.running }} 个应用正在运行
            </span>
            <span>{{ refreshedAt ? `更新于 ${formatDateTime(refreshedAt)}` : "尚未同步" }}</span>
          </div>
        </div>
      </aside>

      <!-- 右侧：52px 统一工具栏 + 应用画布 -->
      <main class="ia-main window-pane">
        <header class="window-toolbar ia-toolbar" :class="{ 'is-scrolled': scrolled }">
          <div class="window-toolbar__lead">
            <div class="ia-toolbar__heading">
              <span class="window-toolbar__title">{{ groupLabel }}</span>
              <span class="window-toolbar__subtitle">
                {{ filtered.length }} 个应用 · {{ counts.running }} 运行中<template v-if="query"> · 搜索「{{ query }}」</template>
              </span>
            </div>
          </div>
          <div class="window-toolbar__actions">
            <button
              v-if="hiddenExternalCount > 0 || showHiddenExternal"
              class="ia-hidden-toggle"
              :class="{ 'is-active': showHiddenExternal }"
              type="button"
              :title="showHiddenExternal ? '收起已隐藏的外部容器' : '显示已隐藏的外部容器'"
              @click="toggleShowHiddenExternal"
            >
              <EyeOff v-if="showHiddenExternal" :size="13" />
              <Eye v-else :size="13" />
              <span>{{ showHiddenExternal ? "收起已隐藏" : `已隐藏 (${hiddenExternalCount})` }}</span>
            </button>
            <button class="fm-icon-btn" type="button" aria-label="刷新应用列表" title="刷新" :disabled="loading" @click="load">
              <RefreshCw :size="16" :class="{ 'set-spin': loading }" />
            </button>
            <div class="fm-seg" role="group" aria-label="视图方式">
              <span class="fm-seg__thumb" :class="viewMode === 'list' ? 'is-list' : ''" aria-hidden="true" />
              <button
                class="fm-seg__btn"
                :class="{ 'is-active': viewMode === 'grid' }"
                type="button"
                aria-label="卡片视图"
                :aria-pressed="viewMode === 'grid'"
                @click="viewMode = 'grid'"
              >
                <Grid2X2 :size="14" />
              </button>
              <button
                class="fm-seg__btn"
                :class="{ 'is-active': viewMode === 'list' }"
                type="button"
                aria-label="列表视图"
                :aria-pressed="viewMode === 'list'"
                @click="viewMode = 'list'"
              >
                <List :size="14" />
              </button>
            </div>
          </div>
        </header>

        <div ref="canvas" class="ia-canvas" @scroll.passive="onScroll">
          <div v-if="loadError" class="set-alert ia-alert" role="alert">
            <ShieldAlert :size="16" />
            <div>
              <strong>无法读取应用列表</strong>
              <p>{{ loadError }}</p>
            </div>
            <button class="set-btn set-btn--ghost" type="button" @click="load">
              <RefreshCw :size="13" /> 重试
            </button>
          </div>
          <div v-if="actionError" class="set-alert ia-alert" role="alert">
            <ShieldAlert :size="16" />
            <div>
              <strong>操作未完成</strong>
              <p>{{ actionError }}</p>
            </div>
          </div>

          <div v-if="loading && !instances.length" class="ia-empty">
            <span class="ia-empty__glyph"><RefreshCw :size="22" class="set-spin" /></span>
            <strong>正在读取应用…</strong>
            <span>同步已部署实例及其运行状态</span>
          </div>

          <div v-else-if="!instances.length" class="ia-empty">
            <AppIcon id="app-store" :size="64" alt="App Store" class="ia-empty__icon" />
            <strong>还没有部署任何应用</strong>
            <span>前往 App Store 选择 qBittorrent、Jellyfin 等应用，部署成功的实例会出现在这里。</span>
            <button class="set-btn set-btn--primary" type="button" @click="goStore">
              <Store :size="13" /> 前往 App Store
            </button>
          </div>

          <div v-else-if="!filtered.length" class="ia-empty">
            <span class="ia-empty__glyph"><Search :size="22" /></span>
            <strong>此分组下没有应用</strong>
            <span v-if="query">没有与「{{ query }}」匹配的应用。</span>
            <span v-else>{{ groupLabel }}分组暂时为空。</span>
          </div>

          <!-- 卡片：大图标 + 名称 + 状态/端口；底栏突出主操作，破坏性启停收进 ⋯ 菜单避免误触 -->
          <div v-else-if="viewMode === 'grid'" class="ia-grid">
            <article
              v-for="instance in filtered"
              :key="instance.id"
              class="ia-tile"
              :class="{ 'is-menu': menuOpen && menuTarget?.id === instance.id, 'is-hidden-ext': instance.external?.hidden }"
              @contextmenu.prevent="openCardMenu(instance, $event)"
            >
              <button
                class="ia-tile__main"
                type="button"
                :title="`${launchTitle(instance)}「${instance.name}」`"
                :aria-label="`${launchTitle(instance)} ${instance.name}`"
                @click="launch(instance)"
              >
                <span class="ia-icon ia-tile__icon" :class="`ia-icon--${iconTone(instance)}`">
                  <AppIcon
                    :id="instance.appId"
                    :instance="isCustom(instance) ? instance.id : ''"
                    :src="appIconSrc(instance)"
                    :catalog="appIconUseCatalog(instance)"
                    :color="appIconColor(instance)"
                    :size="64"
                    :alt="instance.name"
                  />
                  <i v-if="iconTone(instance) === 'failed' || iconTone(instance) === 'warning'" class="ia-icon__alert" aria-hidden="true" />
                  <span v-if="updateFor(instance)" class="ia-tile__update" :title="`可更新到 ${updateFor(instance)?.latestVersion}`" aria-label="有可用更新" />
                  <span v-if="pendingId === instance.id" class="ia-tile__busy" aria-hidden="true"><RefreshCw :size="18" class="set-spin" /></span>
                </span>
                <strong class="ia-tile__name">{{ instance.name }}</strong>
                <span class="ia-tile__meta">
                  <i class="ia-status-dot" :class="statusClass(instance.status)" aria-hidden="true" />
                  <span>{{ pendingId === instance.id ? pendingLabel : statusLabel(instance.status) }}</span>
                  <template v-if="pendingId !== instance.id && tileMetaDetail(instance)">
                    <span class="ia-tile__sep" aria-hidden="true">·</span>
                    <span class="ia-tile__detail">{{ tileMetaDetail(instance) }}</span>
                  </template>
                </span>
              </button>
              <!-- 底部操作栏：桌面端「主操作 + 日志/设置 + ⋯」，手机端收拢为「主操作 + ⋯」防止误触停止/重启 -->
              <div class="ia-tile__bar" role="group" :aria-label="`${instance.name} 快捷操作`">
                <button
                  v-if="tilePrimaryAction(instance) === 'open'"
                  class="ia-tile__primary is-open"
                  type="button"
                  :aria-label="`打开 ${instance.name}`"
                  @click="openWeb(instance)"
                >
                  <ExternalLink :size="13" aria-hidden="true" />
                  <span>打开</span>
                </button>
                <button
                  v-else-if="tilePrimaryAction(instance) === 'start'"
                  class="ia-tile__primary is-start"
                  type="button"
                  :aria-label="`启动 ${instance.name}`"
                  :disabled="actionDisabled(instance, 'start') || Boolean(pendingId)"
                  @click="runAction(instance, 'start')"
                >
                  <Play :size="13" aria-hidden="true" />
                  <span>启动</span>
                </button>
                <button
                  v-else
                  class="ia-tile__primary is-detail"
                  type="button"
                  :aria-label="`${instance.name} ${isExternal(instance) ? '详情' : '设置'}`"
                  @click="openDetail(instance)"
                >
                  <Settings2 :size="13" aria-hidden="true" />
                  <span>{{ isExternal(instance) ? "详情" : "设置" }}</span>
                </button>
                <button
                  class="ia-tile__subact"
                  type="button"
                  title="日志"
                  :aria-label="`${instance.name} 日志`"
                  :disabled="instance.status === 'uninstalled'"
                  @click="openDetail(instance, 'logs')"
                >
                  <ScrollText :size="14" aria-hidden="true" />
                </button>
                <button
                  v-if="tilePrimaryAction(instance) !== 'detail'"
                  class="ia-tile__subact"
                  type="button"
                  :title="isExternal(instance) ? '详情' : '设置'"
                  :aria-label="`${instance.name} ${isExternal(instance) ? '详情' : '设置'}`"
                  @click="openDetail(instance)"
                >
                  <Settings2 :size="14" aria-hidden="true" />
                </button>
                <button
                  class="ia-tile__menubtn"
                  type="button"
                  :aria-label="`${instance.name} 的更多操作`"
                  title="更多操作（启停、重启、更新、卸载）"
                  aria-haspopup="menu"
                  @click.stop="openCardMenu(instance, $event)"
                >
                  <Ellipsis :size="15" aria-hidden="true" />
                </button>
              </div>
              <span v-if="instance.external?.hidden" class="ia-tag ia-tag--muted ia-tile__tag">已隐藏</span>
              <span v-else-if="isExternal(instance)" class="ia-tag ia-tag--external ia-tile__tag">
                {{ (instance.external?.containerCount ?? 1) > 1 ? `外部 · ${instance.external?.containerCount}` : "外部" }}
              </span>
              <span v-else-if="isCustom(instance)" class="ia-tag ia-tile__tag">自定义</span>
            </article>
          </div>

          <div v-else class="ia-table" role="table" aria-label="应用列表">
            <div class="ia-table__head" role="row">
              <span role="columnheader">应用</span>
              <span role="columnheader">状态</span>
              <span role="columnheader" class="fm-num">端口</span>
              <span role="columnheader" class="fm-num">挂载</span>
              <span class="ia-table__end" />
            </div>
            <div
              v-for="instance in filtered"
              :key="instance.id"
              class="ia-table__row"
              :class="{ 'is-hidden-ext': instance.external?.hidden }"
              role="row"
              @click="openDetail(instance)"
              @contextmenu.prevent="openCardMenu(instance, $event)"
            >
              <div class="ia-table__app" role="cell">
                <span class="ia-icon ia-icon--sm" :class="`ia-icon--${iconTone(instance)}`">
                  <AppIcon
                    :id="instance.appId"
                    :instance="isCustom(instance) ? instance.id : ''"
                    :src="appIconSrc(instance)"
                    :catalog="appIconUseCatalog(instance)"
                    :color="appIconColor(instance)"
                    :size="26"
                    :alt="instance.name"
                  />
                </span>
                <div class="ia-table__copy">
                  <strong>
                    <span>{{ instance.name }}</span>
                    <em v-if="instance.external?.hidden" class="ia-tag ia-tag--muted">已隐藏</em>
                    <em v-else-if="isExternal(instance)" class="ia-tag ia-tag--external">外部</em>
                    <em v-else-if="isCustom(instance)" class="ia-tag">自定义</em>
                  </strong>
                  <span v-if="isExternal(instance)">
                    <template v-if="(instance.external?.containerCount ?? 1) > 1">{{ instance.external?.containerCount }} 个容器 · </template>{{ instance.external?.image || instance.appId }}
                  </span>
                  <span v-else>{{ instance.appId }} · v{{ instance.templateVersion }}</span>
                </div>
              </div>
              <span class="ia-status-text" :class="statusClass(instance.status)" role="cell">
                <span class="ia-status-dot" :class="statusClass(instance.status)" aria-hidden="true" />
                {{ statusLabel(instance.status) }}
              </span>
              <span class="fm-num ia-table__muted" role="cell">{{ primaryPort(instance) }}</span>
              <span class="fm-num ia-table__muted" role="cell">{{ instance.mounts?.length || 0 }}</span>
              <div class="ia-table__acts" role="cell" @click.stop>
                <button
                  class="ia-capsule ia-capsule--sm"
                  type="button"
                  :disabled="!canOpen(instance)"
                  @click="openWeb(instance)"
                >
                  打开
                </button>
                <button
                  class="fm-icon-btn"
                  type="button"
                  :aria-label="`${instance.name} 的更多操作`"
                  title="更多操作"
                  aria-haspopup="menu"
                  @click.stop="openCardMenu(instance, $event)"
                >
                  <Ellipsis :size="15" />
                </button>
              </div>
            </div>
          </div>
        </div>
      </main>
    </div>

    <!-- 应用设置窗口：macOS 统一工具栏（交通灯 · 设置/日志分段控件 · 无边框工具按钮）+ CasaOS 式可直接编辑的设置表单 -->
    <NModal
      v-model:show="detailOpen"
      :mask-closable="false"
      :close-on-esc="false"
      @mask-click="onDetailMaskClick"
      @esc="!mountPicker && !uninstallTarget && !confirmDiscard && requestCloseDetail()"
    >
      <div class="ia-sheet" :class="{ 'is-logs': detailTab === 'logs' }" role="dialog" aria-modal="true" :aria-label="selected?.name || '应用设置'">
        <header class="ia-sheet__toolbar">
          <div class="ia-sheet__lead">
            <div class="mi-lights">
              <button class="mi-light mi-light--close" type="button" aria-label="关闭" title="关闭" @click="requestCloseDetail">
                <svg viewBox="0 0 8 8" aria-hidden="true"><path d="M2.2 2.2l3.6 3.6M5.8 2.2L2.2 5.8" /></svg>
              </button>
              <span class="mi-light" aria-hidden="true" />
              <span class="mi-light" aria-hidden="true" />
            </div>
            <span class="ia-sheet__title">{{ selected?.name || "应用详情" }}</span>
          </div>

          <div v-if="selected" class="mi-tabs" role="tablist" aria-label="详情视图">
            <button type="button" role="tab" :aria-selected="detailTab === 'info'" :class="{ 'is-on': detailTab === 'info' }" @click="detailTab = 'info'">
              {{ isExternal(selected) ? "详情" : "设置" }}
            </button>
            <button
              type="button"
              role="tab"
              :aria-selected="detailTab === 'logs'"
              :class="{ 'is-on': detailTab === 'logs' }"
              :disabled="selected.status === 'uninstalled'"
              @click="detailTab = 'logs'"
            >
              日志
            </button>
          </div>

          <div v-if="selected" class="mi-tools" role="group" aria-label="快捷操作">
            <button
              v-if="selected.status !== 'running'"
              class="mi-tool"
              type="button"
              title="启动"
              aria-label="启动"
              :disabled="actionDisabled(selected, 'start') || Boolean(pendingAction)"
              @click="runAction(selected, 'start')"
            >
              <RefreshCw v-if="pendingAction === 'start'" :size="14" class="set-spin" />
              <Play v-else :size="15" />
            </button>
            <button
              v-else
              class="mi-tool"
              type="button"
              title="停止"
              aria-label="停止"
              :disabled="actionDisabled(selected, 'stop') || Boolean(pendingAction)"
              @click="runAction(selected, 'stop')"
            >
              <RefreshCw v-if="pendingAction === 'stop'" :size="14" class="set-spin" />
              <Square v-else :size="13" />
            </button>
            <button
              class="mi-tool"
              type="button"
              title="重启"
              aria-label="重启"
              :disabled="actionDisabled(selected, 'restart') || Boolean(pendingAction)"
              @click="runAction(selected, 'restart')"
            >
              <RefreshCw v-if="pendingAction === 'restart'" :size="14" class="set-spin" />
              <RotateCw v-else :size="15" />
            </button>
            <button class="mi-tool" type="button" title="在浏览器中打开" aria-label="在浏览器中打开" :disabled="!webTarget(selected).url" @click="openWeb(selected)">
              <ExternalLink :size="15" />
            </button>
          </div>
        </header>

        <AppLogsPane v-if="selected && detailTab === 'logs'" :instance-id="selected.id" />

        <div v-else-if="selected && isExternal(selected)" class="ia-sheet__body">
          <!-- 外部容器头部 -->
          <section class="mi-head">
            <span class="mi-head__icon ia-icon" :class="`ia-icon--${iconTone(selected)}`">
              <AppIcon
                :id="selected.appId"
                :src="appIconSrc(selected)"
                :catalog="appIconUseCatalog(selected)"
                :color="appIconColor(selected)"
                :size="56"
                :alt="selected.name"
              />
            </span>
            <div class="mi-head__text">
              <strong>{{ selected.name }}</strong>
              <span>
                {{ selected.external?.kind === "compose" ? `外部 Compose 项目 · ${selected.external.containerCount} 个容器` : "外部 Docker 容器" }}
                <template v-if="selected.external?.image"> · {{ selected.external.image }}</template>
              </span>
              <span class="mi-status" :class="pendingId === selected.id ? 'is-pending' : 'is-' + selected.status"><i />{{ pendingId === selected.id ? pendingLabel : statusLabel(selected.status) }}</span>
            </div>
          </section>

          <div class="ia-ext-banner">
            <Container :size="14" aria-hidden="true" />
            <span>由宿主机已有 Docker 无感导入：启停、重启与日志查看直接作用于原容器，不会修改或重建原有配置。</span>
          </div>

          <!-- 面板显示偏好（无需重启容器） -->
          <h3 class="mi-title">面板显示设置</h3>
          <div class="mi-group ia-ext-prefs">
            <div class="mi-row ia-ext-pref-row">
              <span class="mi-row__label">显示名称</span>
              <input
                v-model="extNameDraft"
                class="mi-field ia-ext-input"
                maxlength="64"
                :placeholder="selected.external?.defaultName || '容器原名'"
                aria-label="显示名称"
              />
            </div>
            <div class="mi-row ia-ext-pref-row">
              <span class="mi-row__label">自定义访问地址</span>
              <input
                v-model="extWebUrlDraft"
                class="mi-field ia-ext-input"
                spellcheck="false"
                placeholder="可选，例如 https://git.example.com"
                aria-label="自定义访问地址"
              />
            </div>
            <div class="mi-row ia-ext-pref-row">
              <span class="mi-row__label">桌面显示</span>
              <span class="mi-seg" role="radiogroup" aria-label="桌面显示方式">
                <button type="button" role="radio" :class="{ 'is-on': extShowDesktopDraft === -1 }" :aria-checked="extShowDesktopDraft === -1" @click="extShowDesktopDraft = -1">自动</button>
                <button type="button" role="radio" :class="{ 'is-on': extShowDesktopDraft === 1 }" :aria-checked="extShowDesktopDraft === 1" @click="extShowDesktopDraft = 1">显示</button>
                <button type="button" role="radio" :class="{ 'is-on': extShowDesktopDraft === 0 }" :aria-checked="extShowDesktopDraft === 0" @click="extShowDesktopDraft = 0">隐藏</button>
              </span>
            </div>
          </div>

          <!-- 端口映射（只读） -->
          <h3 class="mi-title">端口映射（只读）</h3>
          <div v-if="(configCache?.ports ?? selected.ports ?? []).length" class="mi-group">
            <div v-for="(port, idx) in configCache?.ports ?? selected.ports" :key="`${port.hostPort}-${port.containerPort}-${idx}`" class="mi-row">
              <span class="mi-row__label is-mono">
                {{ port.hostPort }} → {{ port.containerPort }}/{{ port.protocol.toUpperCase() }}
                <small v-if="port.name" class="ia-ext-sub">{{ port.name }}</small>
              </span>
              <span v-if="isLoopbackBindIP(port.bindIp)" class="ia-ext-loopback" title="仅监听本机回环地址，局域网/公网无法直接打开">
                仅本机 ({{ port.bindIp }})
              </span>
              <template v-else>
                <span class="mi-row__value is-mono">{{ port.bindIp || "0.0.0.0" }}</span>
                <button
                  class="mi-icon-btn"
                  type="button"
                  :aria-label="`复制端口 ${port.hostPort} 访问地址`"
                  :title="copiedKey === `ext-port-${idx}` ? '已复制' : '复制访问地址'"
                  @click="copyValue(portURL(port), `ext-port-${idx}`)"
                >
                  <Check v-if="copiedKey === `ext-port-${idx}`" :size="12" /><Copy v-else :size="12" />
                </button>
              </template>
            </div>
          </div>
          <div v-else class="mi-group mi-empty">
            该容器未映射宿主机端口（可能使用 host 网络或仅内部通信）
          </div>

          <!-- 挂载目录（只读） -->
          <h3 class="mi-title">挂载目录（只读）</h3>
          <div v-if="configCache?.mounts?.length" class="mi-group">
            <div v-for="(mount, idx) in configCache.mounts" :key="`${mount.target}-${idx}`" class="mi-row">
              <span class="mi-row__label is-mono" :title="mount.target">{{ mount.target }}</span>
              <span class="mi-row__value is-mono" :title="mount.hostPath || mount.type">
                {{ mount.type === "volume" ? `卷 · ${mount.hostPath || mount.role}` : mount.hostPath || "—" }} · {{ mount.mode === "ro" ? "只读" : "读写" }}
              </span>
              <button
                v-if="mount.type !== 'volume' && mount.hostPath"
                class="mi-icon-btn"
                type="button"
                aria-label="复制宿主路径"
                @click="copyValue(mount.hostPath, `ext-mount-${idx}`)"
              >
                <Check v-if="copiedKey === `ext-mount-${idx}`" :size="12" /><Copy v-else :size="12" />
              </button>
            </div>
          </div>
          <div v-else-if="configLoading" class="mi-group mi-empty">
            <RefreshCw :size="11" class="set-spin" /> 正在检查容器挂载…
          </div>
          <div v-else class="mi-group mi-empty">无挂载目录</div>

          <!-- 包含容器 -->
          <template v-if="configCache?.containers?.length">
            <h3 class="mi-title">容器列表（{{ configCache.containers.length }}）</h3>
            <div class="mi-group">
              <div v-for="ctr in configCache.containers" :key="ctr.id" class="mi-row ia-ext-ctr-row">
                <span class="mi-row__label">
                  <strong>{{ ctr.service || ctr.name }}</strong>
                  <small class="ia-ext-sub is-mono">{{ ctr.image }}</small>
                </span>
                <span class="mi-row__value">
                  {{ ctr.state }}
                  <template v-if="ctr.networkMode"> · {{ ctr.networkMode }}</template>
                  <template v-if="ctr.restartPolicy && ctr.restartPolicy !== 'no'"> · {{ ctr.restartPolicy }}</template>
                </span>
              </div>
            </div>
          </template>

          <!-- 环境变量（只读，敏感值已脱敏） -->
          <details v-if="configCache?.externalEnv?.length" class="ia-definition ia-ext-env">
            <summary>环境变量（{{ configCache.externalEnv.length }} 项，敏感字段已脱敏）</summary>
            <div class="ia-ext-env__list">
              <div v-for="(env, idx) in configCache.externalEnv" :key="`${env.container || ''}-${env.key}-${idx}`" class="ia-ext-env__row">
                <span class="ia-ext-env__key">
                  <Lock v-if="env.masked" :size="11" aria-label="已脱敏" />
                  <em v-if="env.container">[{{ env.container }}]</em>
                  {{ env.key }}
                </span>
                <span class="ia-ext-env__val" :class="{ 'is-masked': env.masked }">{{ env.value }}</span>
              </div>
            </div>
          </details>

          <!-- 基础信息 -->
          <h3 class="mi-title">基础信息</h3>
          <div class="mi-group">
            <div class="mi-row">
              <span class="mi-row__label">来源</span>
              <span class="mi-row__value">{{ selected.external?.kind === "compose" ? "外部 Docker Compose 项目" : "外部独立 Docker 容器" }}</span>
            </div>
            <div v-if="selected.external?.composeProject" class="mi-row">
              <span class="mi-row__label">Compose 项目</span>
              <span class="mi-row__value is-mono">{{ selected.external.composeProject }}</span>
            </div>
            <div v-if="selected.external?.composeWorkingDir" class="mi-row">
              <span class="mi-row__label">工作目录</span>
              <span class="mi-row__value is-mono" :title="selected.external.composeWorkingDir">{{ selected.external.composeWorkingDir }}</span>
              <button class="mi-icon-btn" type="button" aria-label="复制工作目录" @click="copyValue(selected.external.composeWorkingDir, 'extWorkDir')">
                <Check v-if="copiedKey === 'extWorkDir'" :size="12" /><Copy v-else :size="12" />
              </button>
            </div>
            <div class="mi-row">
              <span class="mi-row__label">创建时间</span>
              <span class="mi-row__value">{{ formatDateTime(selected.createdAt) }}</span>
            </div>
          </div>

          <p v-if="detailLoading" class="mi-foot mi-loading"><RefreshCw :size="11" class="set-spin" />正在同步…</p>
        </div>

        <div v-else-if="selected" class="ia-sheet__body">
          <!-- 头部：左侧图标，右侧名称、来源与状态（macOS「显示简介」） -->
          <section class="mi-head">
            <span class="mi-head__icon ia-icon" :class="`ia-icon--${iconTone(selected)}`">
              <AppIcon
                :id="selected.appId"
                :instance="isCustom(selected) ? selected.id : ''"
                :src="isCustom(selected) ? selected.iconUrl || '' : ''"
                :color="selected.custom?.iconColor || ''"
                :size="56"
                :alt="selected.name"
              />
            </span>
            <div class="mi-head__text">
              <strong>{{ selected.name }}</strong>
              <span>{{ isCustom(selected) ? "自定义 Docker 应用" : `内置应用 · ${selected.appId}` }}<template v-if="selected.templateVersion"> · {{ selected.templateVersion }}</template></span>
              <span class="mi-status" :class="pendingId === selected.id ? 'is-pending' : 'is-' + selected.status"><i />{{ pendingId === selected.id ? pendingLabel : statusLabel(selected.status) }}</span>
            </div>
          </section>

          <button v-if="updateFor(selected)" class="mi-update" type="button" @click="openUpdate(selected)">
            <CircleArrowUp :size="15" aria-hidden="true" />
            <span>有新版本 <strong>{{ updateFor(selected)?.latestVersion }}</strong>，当前 {{ selected.templateVersion }}</span>
            <em>更新…</em>
          </button>

          <!-- 端口：宿主 → 容器 / 协议，逐行直接编辑（CasaOS 应用设置的端口表） -->
          <h3 class="mi-title">端口</h3>
          <div v-if="configCache" class="mi-group">
            <div v-if="portDraft.length" class="mi-thead mi-grid--ports" aria-hidden="true">
              <span>宿主端口</span><span /><span>容器端口</span><span>协议</span><span />
            </div>
            <div v-for="port in portDraft" :key="port.key" class="mi-trow mi-grid--ports">
              <input
                v-model="port.input"
                class="mi-field mi-field--num"
                :class="{ 'is-changed': !port.isNew && port.input.trim() !== String(port.hostPort) }"
                inputmode="numeric"
                maxlength="5"
                spellcheck="false"
                placeholder="8080"
                :aria-label="`${port.extra ? '新端口' : port.name} 宿主端口`"
              />
              <ArrowRight :size="12" class="mi-arrow" aria-hidden="true" />
              <input
                v-if="port.extra"
                v-model="port.containerInput"
                class="mi-field mi-field--num"
                inputmode="numeric"
                maxlength="5"
                spellcheck="false"
                placeholder="80"
                :aria-label="`${port.extra ? '新端口' : port.name} 容器端口`"
              />
              <span v-else class="mi-cell">{{ port.containerPort }}<small>{{ port.name }}</small></span>
              <span v-if="port.extra" class="mi-seg" role="radiogroup" aria-label="协议">
                <button type="button" role="radio" :class="{ 'is-on': port.protocol !== 'udp' }" :aria-checked="port.protocol !== 'udp'" @click="port.protocol = 'tcp'">TCP</button>
                <button type="button" role="radio" :class="{ 'is-on': port.protocol === 'udp' }" :aria-checked="port.protocol === 'udp'" @click="port.protocol = 'udp'">UDP</button>
              </span>
              <span v-else class="mi-cell mi-cell--muted">{{ port.protocol.toUpperCase() }}</span>
              <button v-if="port.extra" class="mi-icon-btn mi-icon-btn--danger" type="button" :aria-label="`移除端口 ${port.input || ''}`" title="移除" @click="removePort(port)">
                <Minus :size="12" />
              </button>
              <button
                v-else
                class="mi-icon-btn"
                type="button"
                :aria-label="`复制 ${port.name} 访问地址`"
                :title="copiedKey === `port-${port.name}` ? '已复制' : '复制访问地址'"
                @click="copyValue(portURL(port), `port-${port.name}`)"
              >
                <Check v-if="copiedKey === `port-${port.name}`" :size="12" /><Copy v-else :size="12" />
              </button>
            </div>
            <button class="mi-add" type="button" @click="addPort"><Plus :size="13" />添加端口</button>
          </div>
          <div v-else class="mi-group mi-empty">
            <template v-if="configLoading"><RefreshCw :size="11" class="set-spin" /> 正在读取配置…</template>
            <template v-else>{{ configError || "无法读取端口配置" }}</template>
          </div>

          <!-- 挂载目录：宿主路径 → 容器路径 / 读写权限 -->
          <h3 class="mi-title">挂载目录</h3>
          <div v-if="configCache" class="mi-group">
            <div v-if="mountDraft.length" class="mi-thead mi-grid--mounts" aria-hidden="true">
              <span>宿主路径</span><span /><span>容器路径</span><span>权限</span><span />
            </div>
            <div v-for="mount in mountDraft" :key="mount.key" class="mi-trow mi-grid--mounts">
              <span v-if="mount.type === 'volume'" class="mi-cell mi-cell--muted" title="由 Docker 管理的命名卷">Docker 命名卷</span>
              <span v-else class="mi-path">
                <input
                  v-model="mount.hostPath"
                  class="mi-field mi-field--path"
                  :class="{ 'is-changed': !mount.isNew && cleanPath(mount.hostPath) !== cleanPath(configCache.mounts.find((m) => m.role === mount.role)?.hostPath) }"
                  spellcheck="false"
                  placeholder="/vol1/media"
                  :title="mount.hostPath"
                  :aria-label="`${mount.isNew ? '新挂载' : mount.role} 宿主路径`"
                />
                <button class="mi-icon-btn" type="button" title="选取文件夹…" :aria-label="`为 ${mount.isNew ? '新挂载' : mount.role} 选取宿主文件夹`" @click="mountPicker = mount">
                  <FolderOpen :size="13" />
                </button>
              </span>
              <ArrowRight :size="12" class="mi-arrow" aria-hidden="true" />
              <input
                v-if="mount.extra"
                v-model="mount.target"
                class="mi-field mi-field--path"
                spellcheck="false"
                placeholder="/data"
                :aria-label="`${mount.isNew ? '新挂载' : mount.role} 容器路径`"
              />
              <span v-else class="mi-cell mi-cell--mono" :title="mount.target">{{ mount.target }}</span>
              <span class="mi-seg" role="radiogroup" aria-label="读写权限">
                <button type="button" role="radio" :class="{ 'is-on': mount.mode !== 'ro' }" :aria-checked="mount.mode !== 'ro'" @click="mount.mode = 'rw'">读写</button>
                <button type="button" role="radio" :class="{ 'is-on': mount.mode === 'ro' }" :aria-checked="mount.mode === 'ro'" @click="mount.mode = 'ro'">只读</button>
              </span>
              <button v-if="mount.extra" class="mi-icon-btn mi-icon-btn--danger" type="button" aria-label="移除挂载" title="移除" @click="removeMount(mount)">
                <Minus :size="12" />
              </button>
              <span v-else />
            </div>
            <button class="mi-add" type="button" @click="addMount"><Plus :size="13" />添加挂载目录</button>
          </div>
          <div v-else class="mi-group mi-empty">
            <template v-if="configLoading"><RefreshCw :size="11" class="set-spin" /> 正在读取配置…</template>
            <template v-else>{{ configError || "无法读取挂载配置" }}</template>
          </div>

          <template v-if="selected.secretKeys?.length">
            <h3 class="mi-title">
              密钥
              <button
                class="mi-icon-btn"
                type="button"
                :aria-label="revealedSecrets ? '隐藏密钥' : '查看密钥明文'"
                :title="revealedSecrets ? '隐藏密钥' : '查看密钥明文'"
                :disabled="revealingSecrets"
                @click="toggleRevealSecrets"
              >
                <EyeOff v-if="revealedSecrets" :size="12" /><Eye v-else :size="12" />
              </button>
            </h3>
            <div class="mi-group">
              <div v-for="key in selected.secretKeys" :key="key" class="mi-row">
                <span class="mi-row__label"><Lock :size="12" class="mi-row__ico" />{{ key }}</span>
                <span
                  class="mi-row__value"
                  :class="{ 'is-mono': !!revealedSecrets }"
                  :title="revealedSecrets ? (revealedSecrets[key] ?? '—') : '已加密保存'"
                >
                  {{ revealedSecrets ? (revealedSecrets[key] || "—") : "已加密保存" }}
                </span>
                <button
                  v-if="revealedSecrets && revealedSecrets[key]"
                  class="mi-icon-btn"
                  type="button"
                  :aria-label="`复制 ${key}`"
                  @click="copyValue(revealedSecrets[key], `secret-${key}`)"
                >
                  <Check v-if="copiedKey === `secret-${key}`" :size="12" /><Copy v-else :size="12" />
                </button>
              </div>
            </div>
          </template>

          <template v-if="isCustom(selected)">
            <h3 class="mi-title">自定义来源</h3>
            <div class="mi-group">
              <div class="mi-row">
                <span class="mi-row__label">镜像</span>
                <span class="mi-row__value is-mono" :title="selected.custom?.image || '见 Compose'">{{ selected.custom?.image || "见 Compose" }}</span>
              </div>
              <div class="mi-row">
                <span class="mi-row__label">定义方式</span>
                <span class="mi-row__value">{{ selected.custom?.mode === "compose" ? "Docker Compose YAML" : "镜像表单" }}</span>
              </div>
              <div class="mi-row">
                <span class="mi-row__label">Compose 目录</span>
                <span class="mi-row__value is-mono" :title="selected.composeDir || '—'">{{ selected.composeDir || "—" }}</span>
                <button class="mi-icon-btn" type="button" aria-label="复制 Compose 目录" :disabled="!selected.composeDir" @click="copyValue(selected.composeDir || '', 'composeDir')">
                  <Check v-if="copiedKey === 'composeDir'" :size="12" /><Copy v-else :size="12" />
                </button>
              </div>
            </div>
            <details v-if="selected.custom?.definition" class="ia-definition">
              <summary>查看提交的 Compose 定义</summary>
              <pre>{{ selected.custom.definition }}</pre>
            </details>
          </template>

          <!-- 基础信息 -->
          <h3 class="mi-title">基础信息</h3>
          <div class="mi-group">
            <div class="mi-row">
              <span class="mi-row__label">实例 ID</span>
              <span class="mi-row__value is-mono" :title="selected.id">{{ selected.id }}</span>
              <button class="mi-icon-btn" type="button" aria-label="复制实例 ID" @click="copyValue(selected.id, 'id')">
                <Check v-if="copiedKey === 'id'" :size="12" /><Copy v-else :size="12" />
              </button>
            </div>
            <div class="mi-row">
              <span class="mi-row__label">来源</span>
              <span class="mi-row__value">{{ isCustom(selected) ? "自定义（应用中心直接部署）" : "内置应用" }}</span>
            </div>
            <div class="mi-row">
              <span class="mi-row__label">创建时间</span>
              <span class="mi-row__value">{{ formatDateTime(selected.createdAt) }}</span>
            </div>
          </div>

          <p v-if="detailLoading" class="mi-foot mi-loading"><RefreshCw :size="11" class="set-spin" />正在同步…</p>
        </div>

        <footer v-if="selected && detailTab === 'info' && isExternal(selected)" class="ia-sheet__footer">
          <div class="ia-sheet__footer-left">
            <button class="mi-btn" type="button" :disabled="extPrefSaving || Boolean(pendingId)" @click="toggleExternalHidden(selected)">
              {{ selected.external?.hidden ? "恢复显示" : "从面板隐藏" }}
            </button>
            <button class="mi-btn mi-btn--danger-ghost" type="button" :disabled="extPrefSaving || Boolean(pendingId)" @click="askUninstall(selected)">
              删除容器…
            </button>
          </div>
          <p class="ia-sheet__note" :class="{ 'is-warn': extPrefError || (extPrefChanged && extPrefProblem) }" role="status">
            <template v-if="extPrefError">{{ extPrefError }}</template>
            <template v-else-if="extPrefChanged && extPrefProblem">{{ extPrefProblem }}</template>
            <template v-else-if="extPrefChanged">仅更新面板显示偏好，不会重启原容器。</template>
          </p>
          <template v-if="extPrefChanged">
            <button class="mi-btn" type="button" :disabled="extPrefSaving" @click="syncExternalPrefDraft(selected)">还原</button>
            <button class="mi-btn mi-btn--primary" type="button" :disabled="extPrefSaving || Boolean(extPrefProblem)" @click="saveExternalPrefs">
              {{ extPrefSaving ? "保存中…" : "保存" }}
            </button>
          </template>
          <button v-else class="mi-btn" type="button" @click="requestCloseDetail">完成</button>
        </footer>

        <footer v-else-if="selected && detailTab === 'info'" class="ia-sheet__footer">
          <button class="mi-btn mi-btn--danger-ghost" type="button" :disabled="selected.status === 'uninstalled' || editSaving || Boolean(pendingId)" @click="askUninstall(selected)">卸载…</button>
          <p class="ia-sheet__note" :class="{ 'is-warn': editError || (editChanged && editProblem) }" role="status">
            <template v-if="editError">{{ editError }}</template>
            <template v-else-if="editChanged && editProblem">{{ editProblem }}</template>
            <template v-else-if="editChanged">{{ selected.status === "running" ? "保存后用新配置重建容器，应用会短暂中断。" : "保存后用新配置启动应用。" }}</template>
          </p>
          <template v-if="editChanged">
            <button class="mi-btn" type="button" :disabled="editSaving" @click="resetEdit">还原</button>
            <button class="mi-btn mi-btn--primary" type="button" :disabled="editSaving || Boolean(editProblem) || Boolean(pendingId)" @click="saveEdit">
              {{ editSaving ? "正在保存…" : "保存" }}
            </button>
          </template>
          <button v-else class="mi-btn" type="button" @click="requestCloseDetail">完成</button>
        </footer>

        <SetupFolderPicker
          v-if="mountPicker"
          title="选择宿主目录"
          :initial-path="mountPicker.hostPath || configCache?.dataRoot || '/'"
          :places="pickerPlaces"
          :browse="browseHostDir"
          @select="pickMountPath"
          @close="mountPicker = null"
        />
      </div>
    </NModal>

    <!-- 卡片菜单：macOS 上下文菜单，底部一行「重启 / 启动·停止」（参考 CasaOS） -->
    <Teleport to="body">
      <div v-if="menuOpen && menuTarget" class="fm-menu-layer" @click="closeCardMenu" @contextmenu.prevent="closeCardMenu" @keydown.esc="closeCardMenu">
        <div class="fm-menu ia-menu" role="menu" :aria-label="`${menuTarget.name} 操作`" :style="{ left: menuAt.x + 'px', top: menuAt.y + 'px' }" @click.stop>
          <div class="fm-menu__head"><span>{{ menuTarget.name }}</span></div>
          <button class="fm-menu__item" type="button" role="menuitem" :disabled="!canOpen(menuTarget)" @click="handleCardMenu('open')">
            <ExternalLink :size="13" /><span>打开</span>
          </button>
          <button class="fm-menu__item" type="button" role="menuitem" @click="handleCardMenu('settings')">
            <Settings2 :size="13" /><span>{{ isExternal(menuTarget) ? "详情与设置…" : "设置…" }}</span>
          </button>
          <button class="fm-menu__item" type="button" role="menuitem" :disabled="menuTarget.status === 'uninstalled'" @click="handleCardMenu('logs')">
            <ScrollText :size="13" /><span>日志</span>
          </button>
          <button v-if="updateFor(menuTarget)" class="fm-menu__item" type="button" role="menuitem" :disabled="Boolean(pendingId)" @click="handleCardMenu('update')">
            <CircleArrowUp :size="13" /><span>更新到 {{ updateFor(menuTarget)?.latestVersion }}…</span>
          </button>
          <template v-if="isExternal(menuTarget)">
            <div class="fm-menu__sep" role="separator" />
            <button class="fm-menu__item" type="button" role="menuitem" @click="handleCardMenu('desktop')">
              <Monitor :size="13" /><span>{{ menuTarget.external?.showOnDesktop ? "从桌面隐藏" : "在桌面显示" }}</span>
            </button>
            <button class="fm-menu__item" type="button" role="menuitem" @click="handleCardMenu('hide')">
              <Eye v-if="menuTarget.external?.hidden" :size="13" /><EyeOff v-else :size="13" />
              <span>{{ menuTarget.external?.hidden ? "在面板恢复显示" : "从面板隐藏" }}</span>
            </button>
          </template>
          <div class="fm-menu__sep" role="separator" />
          <button class="fm-menu__item is-danger" type="button" role="menuitem" :disabled="menuTarget.status === 'uninstalled' || Boolean(pendingId)" @click="handleCardMenu('uninstall')">
            <Trash2 :size="13" /><span>{{ isExternal(menuTarget) ? "删除容器…" : "卸载…" }}</span>
          </button>
          <div class="fm-menu__sep" role="separator" />
          <div class="ia-menu__power">
            <button
              type="button"
              role="menuitem"
              :disabled="actionDisabled(menuTarget, 'restart') || Boolean(pendingId)"
              @click="handleCardMenu('restart')"
            >
              <RotateCw :size="14" /><span>重启</span>
            </button>
            <button
              type="button"
              role="menuitem"
              :class="menuTarget.status === 'running' ? 'is-stop' : 'is-start'"
              :disabled="menuTarget.status === 'uninstalled' || menuTarget.status === 'deploying' || Boolean(pendingId)"
              @click="handleCardMenu('power')"
            >
              <Power :size="14" /><span>{{ menuTarget.status === "running" ? "停止" : "启动" }}</span>
            </button>
          </div>
        </div>
      </div>
    </Teleport>

    <!-- 放弃修改确认：关闭设置窗口时有未保存的端口/挂载修改 -->
    <Teleport to="body">
      <Transition name="fm-sheet">
        <div v-if="confirmDiscard" class="fm-scrim fm-scrim--front" @click.self="confirmDiscard = false">
          <div class="fm-sheet fm-sheet--confirm" role="alertdialog" aria-modal="true" aria-labelledby="ia-discard-title" aria-describedby="ia-discard-desc">
            <span class="fm-sheet__icon fm-sheet__icon--gray" aria-hidden="true"><Settings2 :size="24" /></span>
            <h2 id="ia-discard-title" class="fm-sheet__title">放弃未保存的修改？</h2>
            <p id="ia-discard-desc" class="fm-sheet__desc">「{{ selected?.name }}」的端口或挂载目录有修改尚未保存，关闭后这些修改会丢失。</p>
            <div class="fm-sheet__actions">
              <button class="set-btn set-btn--ghost" type="button" @click="confirmDiscard = false">继续编辑</button>
              <button class="set-btn set-btn--danger" type="button" @click="discardAndClose">放弃修改</button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- 卸载确认：macOS 提示框（应用图标 + 标题 + 说明 + 并排按钮） -->
    <Teleport to="body">
      <Transition name="fm-sheet">
        <div v-if="uninstallTarget" class="fm-scrim fm-scrim--front" @click.self="!uninstallBusy && (uninstallTarget = null)">
          <div class="fm-sheet fm-sheet--confirm" role="alertdialog" aria-modal="true" aria-labelledby="ia-un-title" aria-describedby="ia-un-desc">
            <span class="fm-sheet__icon ia-alert-icon" aria-hidden="true">
              <AppIcon
                :id="uninstallTarget.appId"
                :instance="isCustom(uninstallTarget) ? uninstallTarget.id : ''"
                :src="appIconSrc(uninstallTarget)"
                :catalog="appIconUseCatalog(uninstallTarget)"
                :color="appIconColor(uninstallTarget)"
                :size="48"
                :alt="uninstallTarget.name"
              />
            </span>
            <h2 id="ia-un-title" class="fm-sheet__title">
              {{ isExternal(uninstallTarget) ? `要删除外部容器「${uninstallTarget.name}」吗？` : `要卸载「${uninstallTarget.name}」吗？` }}
            </h2>
            <p id="ia-un-desc" class="fm-sheet__desc">
              <template v-if="isExternal(uninstallTarget)">
                会停止并删除宿主机 Docker 容器（共 {{ uninstallTarget.external?.containerCount || 1 }} 个），数据目录与数据卷保留在本机。如果只是不想显示它，建议使用「从面板隐藏」。
              </template>
              <template v-else>
                会停止并移除容器。数据目录保留在本机，可手动删除。
              </template>
            </p>
            <p v-if="uninstallError" class="fm-sheet__error">{{ uninstallError }}</p>
            <div class="fm-sheet__actions">
              <button class="set-btn set-btn--ghost" type="button" :disabled="uninstallBusy" @click="uninstallTarget = null">取消</button>
              <button class="set-btn set-btn--danger" type="button" :disabled="uninstallBusy" @click="runUninstall">
                <template v-if="isExternal(uninstallTarget)">{{ uninstallBusy ? "正在删除…" : "删除容器" }}</template>
                <template v-else>{{ uninstallBusy ? "正在卸载…" : "卸载" }}</template>
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>

    <!-- 更新确认：版本、镜像、权限、配置变化与备份说明 -->
    <NModal v-model:show="updateOpen" :mask-closable="!updateBusy">
      <div class="wizard-modal ia-update-modal" role="dialog" aria-labelledby="ia-update-title">
        <header class="wizard-head">
          <div class="wizard-head__copy">
            <span class="wizard-head__eyebrow">应用更新</span>
            <span id="ia-update-title" class="wizard-head__title">
              {{ updatePreview ? `${updatePreview.name}：${updatePreview.currentVersion} → ${updatePreview.latestVersion}` : "检查更新内容…" }}
            </span>
            <span class="wizard-head__desc">更新前会停止应用并备份配置与数据，失败时自动回滚到当前版本。</span>
          </div>
          <button class="wizard-close" type="button" aria-label="关闭" :disabled="updateBusy" @click="updateOpen = false">
            <X :size="16" />
          </button>
        </header>
        <div class="wizard-body">
          <div v-if="updateLoading" class="ia-update-loading"><RefreshCw :size="16" class="set-spin" /> 正在比较新旧版本…</div>
          <template v-else-if="updatePreview">
            <div v-if="!updatePreview.available" class="set-banner set-banner--ok"><Check :size="16" /><span class="set-banner__copy"><strong>已是最新版本</strong></span></div>
            <div v-if="updatePreview.blocked" class="set-banner set-banner--error" role="alert">
              <ShieldAlert :size="16" />
              <span class="set-banner__copy"><strong>无法用当前配置更新</strong><span>{{ updatePreview.blocked }}</span></span>
            </div>
            <div class="set-group">
              <div class="set-group__title">变更内容</div>
              <div class="set-card">
                <div v-for="image in updatePreview.images" :key="image.service" class="set-row-item">
                  <span class="set-row-item__label">镜像<small :title="image.to || image.from">{{ imageRepo(image) }}</small></span>
                  <span class="set-row-item__value is-mono ia-update-diff"><s>{{ imageTag(image.from, image) || "—" }}</s> → <b>{{ imageTag(image.to, image) || "移除" }}</b></span>
                </div>
                <div v-if="!updatePreview.images.length" class="set-row-item">
                  <span class="set-row-item__label">镜像<small>镜像不变，只更新部署模板</small></span>
                </div>
                <div v-if="updatePreview.newEnv.length" class="set-row-item">
                  <span class="set-row-item__label">新增设置项<small>使用默认值，更新后可在配置中修改</small></span>
                  <span class="set-row-item__value is-mono">{{ updatePreview.newEnv.join("、") }}</span>
                </div>
                <div v-if="updatePreview.addedPorts.length || updatePreview.removedPorts.length" class="set-row-item">
                  <span class="set-row-item__label">端口</span>
                  <span class="set-row-item__value">
                    <template v-if="updatePreview.addedPorts.length">新增 {{ updatePreview.addedPorts.join("、") }}</template>
                    <template v-if="updatePreview.removedPorts.length"> 移除 {{ updatePreview.removedPorts.join("、") }}</template>
                  </span>
                </div>
                <div v-if="updatePreview.addedMounts.length || updatePreview.removedMounts.length" class="set-row-item">
                  <span class="set-row-item__label">挂载目录</span>
                  <span class="set-row-item__value">
                    <template v-if="updatePreview.addedMounts.length">新增 {{ updatePreview.addedMounts.join("、") }}</template>
                    <template v-if="updatePreview.removedMounts.length"> 移除 {{ updatePreview.removedMounts.join("、") }}</template>
                  </span>
                </div>
              </div>
            </div>
            <div v-if="updatePreview.newRisks.length" class="set-group">
              <div class="set-group__title">新版本需要的额外权限</div>
              <div class="set-card">
                <div v-for="risk in updatePreview.newRisks" :key="risk.id" class="set-row-item">
                  <span class="set-row-item__label">{{ risk.id }}<small>{{ risk.message }}</small></span>
                  <span class="set-badge set-badge--warn"><i aria-hidden="true" />{{ risk.level }}</span>
                </div>
                <label class="set-row-item ia-update-accept">
                  <input v-model="updateAcceptRisks" type="checkbox" />
                  <span class="set-row-item__label">我了解这些权限的影响，继续更新</span>
                </label>
              </div>
            </div>
            <div class="set-group">
              <div class="set-group__title">备份与回滚</div>
              <div class="set-card">
                <div class="set-row-item">
                  <span class="set-row-item__label">
                    {{ updatePreview.autoBackup ? "更新前自动备份" : "自动备份已关闭" }}
                    <small v-if="updatePreview.autoBackup">备份应用配置{{ updatePreview.backupPaths.length ? `与目录 ${updatePreview.backupPaths.join("、")}` : "" }}；更新失败时连同数据一起恢复。应用会短暂停止。</small>
                    <small v-else>失败时只能回滚配置文件，新版本改动过的数据无法恢复。可在「设置 › 备份与恢复」开启。</small>
                  </span>
                  <span class="set-badge" :class="updatePreview.autoBackup ? 'set-badge--ok' : 'set-badge--warn'"><i aria-hidden="true" />{{ updatePreview.autoBackup ? "已开启" : "已关闭" }}</span>
                </div>
              </div>
            </div>
          </template>
          <p v-if="updateError" class="set-inline-error" role="alert"><ShieldAlert :size="13" />{{ updateError }}</p>
        </div>
        <footer class="wizard-foot">
          <div class="wizard-foot__note"><CircleArrowUp :size="13" /> 应用目录 {{ updatePreview?.catalogVersion || "—" }}</div>
          <div class="wizard-foot__actions">
            <button class="set-btn set-btn--ghost" type="button" :disabled="updateBusy" @click="updateOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="!canConfirmUpdate" @click="confirmUpdate">
              <RefreshCw v-if="updateBusy" :size="13" class="set-spin" />
              {{ updateBusy ? "正在提交…" : "更新" }}
            </button>
          </div>
        </footer>
      </div>
    </NModal>

    <!-- 任务面板（TaskProgressPanel，真实 SSE 事件） -->
    <NModal v-model:show="actionModalOpen" :mask-closable="false">
      <div ref="actionModalRef" class="wizard-modal action-task-modal ia-task-modal">
        <header class="wizard-head">
          <div class="wizard-head__copy">
            <span class="wizard-head__eyebrow">正在执行</span>
            <span class="wizard-head__title">{{ actionTaskTitle }}</span>
            <span class="wizard-head__desc">由本机任务引擎执行，状态与日志来自实时事件。</span>
          </div>
          <button class="wizard-close" type="button" aria-label="关闭任务面板" @click="closeActionModal">
            <X :size="16" />
          </button>
        </header>
        <div class="wizard-body">
          <TaskProgressPanel v-if="actionTaskId" :task-id="actionTaskId" :title="actionTaskTitle" />
        </div>
        <footer class="wizard-foot">
          <div class="wizard-foot__note"><Power :size="13" /> 任务 {{ actionTaskId }}</div>
          <div class="wizard-foot__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="closeActionModal">在后台继续</button>
          </div>
        </footer>
      </div>
    </NModal>
  </div>
</template>
