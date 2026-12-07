<script setup lang="ts">
// 首次部署：仿 macOS「设置助理」。全屏壁纸 + 居中窗口，一步一屏，底部「返回 / 继续」。
// 流程：你好 → 了解设备（读取系统、Docker 与存储卷，为存储位置做准备） → 创建管理员 → 存储位置 → 确认目录 → 正在设置 → 欢迎。
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { useRouter } from "vue-router";
import {
  ArrowRight,
  Check,
  CircleAlert,
  Eye,
  EyeOff,
  RotateCcw,
  LoaderCircle,
} from "lucide-vue-next";
import {
  ApiError,
  apiErrorMessage,
  checkSetupPort,
  fetchSetupEnvironment,
  type SetupEnvironment,
  type SetupResponse,
  type SetupStorageVolume,
} from "@/api/client";
import { formatBytes } from "@/utils/format";
import { authState, bootstrapAuth, completeSetup, login } from "@/stores/auth";
import SetupArt from "@/components/SetupArt.vue";
import SetupFolderPicker from "@/components/SetupFolderPicker.vue";

type Step = "hello" | "device" | "account" | "storage" | "paths" | "installing" | "done";
const FLOW: Step[] = ["hello", "device", "account", "storage", "paths", "installing", "done"];

const router = useRouter();
const step = ref<Step>("hello");
const direction = ref<"forward" | "back">("forward");
const error = ref("");
const showPassword = ref(false);
const checking = ref(false);
// "default" | "custom" | 存储卷 path
const storageChoice = ref("default");
const storageTouched = ref(false);
const env = ref<SetupEnvironment | null>(null);
const envError = ref("");
const progress = ref(0);
const progressLabel = ref("");
const result = ref<SetupResponse | null>(null);
const loggedIn = ref(false);

const form = reactive({
  username: "admin",
  password: "",
  confirm: "",
  dataRoot: "",
  backupDir: "",
  port: "",
});

// ---------- 你好：多语言问候轮播 ----------
const GREETINGS = ["你好", "Hello", "Bonjour", "Hola", "こんにちは", "안녕하세요", "Ciao", "Hallo", "Olá", "Привет"];
const greetingIndex = ref(0);
// 中日韩文字在超细字重下笔画过细，单独用稍粗的字重与字距
const greetingIsCJK = computed(() => /[\u3040-\u30ff\u3400-\u9fff\uac00-\ud7af]/.test(GREETINGS[greetingIndex.value]));
let greetingTimer: number | undefined;
onMounted(() => {
  greetingTimer = window.setInterval(() => {
    greetingIndex.value = (greetingIndex.value + 1) % GREETINGS.length;
  }, 2200);
  window.addEventListener("keydown", onKeydown);
});
onBeforeUnmount(() => {
  window.clearInterval(greetingTimer);
  window.removeEventListener("keydown", onKeydown);
});

// ---------- 校验（与后端规则一致） ----------
const USERNAME_RE = /^[A-Za-z0-9][A-Za-z0-9_.-]{2,31}$/;
const MIN_PASSWORD = 8;

const strength = computed(() => {
  const value = form.password;
  let score = 0;
  if (value.length >= MIN_PASSWORD) score += 1;
  if (value.length >= 12) score += 1;
  if (/[A-Z]/.test(value) && /[a-z]/.test(value)) score += 1;
  if (/[0-9]/.test(value)) score += 1;
  if (/[^A-Za-z0-9]/.test(value)) score += 1;
  return Math.min(4, score);
});
const strengthLabel = computed(() => ["太弱", "偏弱", "一般", "良好", "很强"][strength.value]);
const avatarLetter = computed(() => (form.username.trim()[0] || "A").toUpperCase());
// 即时校验（entering-data.md：发现问题立即反馈），只在用户输入过之后提示
const usernameProblem = computed(() =>
  form.username.trim() && !USERNAME_RE.test(form.username.trim()) ? "3-32 位字母、数字、点、横线或下划线，以字母或数字开头" : "",
);
const confirmState = computed<"" | "ok" | "bad">(() => {
  if (!form.confirm) return "";
  return form.confirm === form.password ? "ok" : "bad";
});

// 步骤指示（page-controls.md：表示有序页面之间的移动，居中放在窗口底部）
const DOT_STEPS: Step[] = ["device", "account", "storage", "paths"];
const dotIndex = computed(() => DOT_STEPS.indexOf(step.value));

// 进入新步骤后把焦点放到该步第一个需要填写的控件
const bodyRef = ref<HTMLElement | null>(null);
function focusPane() {
  bodyRef.value?.querySelector<HTMLElement>("[data-autofocus]")?.focus({ preventScroll: true });
}

function lowSpace(total: number, free: number): boolean {
  return total > 0 && free / total < 0.1;
}

function pathProblem(value: string): string {
  const v = value.trim();
  if (!v) return "";
  if (!v.startsWith("/")) return "必须是以 / 开头的绝对路径";
  if (v.split("/").includes("..")) return "不能包含 ..";
  return "";
}

const stepError = computed<string>(() => {
  switch (step.value) {
    case "device":
      return authState.bootError ? "无法连接管理器 API" : "";
    case "account":
      if (!USERNAME_RE.test(form.username.trim())) return "账户名称为 3-32 位字母、数字、点、横线或下划线，且以字母或数字开头";
      if ([...form.password].length < MIN_PASSWORD) return `密码至少 ${MIN_PASSWORD} 位`;
      if (form.password !== form.confirm) return "两次输入的密码不一致";
      return "";
    case "paths":
      if (!form.dataRoot.trim()) return "请填写数据目录";
      if (!form.backupDir.trim()) return "请填写备份目录";
      return (
        pathProblem(form.dataRoot) ||
        pathProblem(form.backupDir) ||
        pathPlacement(form.dataRoot) ||
        pathPlacement(form.backupDir) ||
        portProblem.value
      );
    default:
      return "";
  }
});
const canContinue = computed(() => !stepError.value && !checking.value);

// ---------- 导航 ----------
const showBack = computed(() => !["hello", "device", "installing", "done"].includes(step.value));

function go(target: Step) {
  direction.value = FLOW.indexOf(target) >= FLOW.indexOf(step.value) ? "forward" : "back";
  error.value = "";
  step.value = target;
}

function back() {
  const i = FLOW.indexOf(step.value);
  if (i > 1) go(FLOW[i - 1]);
}

async function next() {
  if (!canContinue.value) {
    // 字段下方已经给出提示时不再重复报错，直接把焦点移到出错的字段
    if (step.value === "account" && (usernameProblem.value || confirmState.value === "bad")) {
      bodyRef.value?.querySelector<HTMLElement>("[aria-invalid='true']")?.focus();
      return;
    }
    error.value = stepError.value;
    return;
  }
  if (step.value === "storage") {
    prefillPaths();
    go("paths");
    return;
  }
  if (step.value === "paths") {
    void install();
    return;
  }
  if (step.value === "done") {
    void enterDesktop();
    return;
  }
  const i = FLOW.indexOf(step.value);
  go(FLOW[i + 1]);
}

async function start() {
  go("device");
  await recheck();
}

async function recheck() {
  checking.value = true;
  envError.value = "";
  try {
    const [, environment] = await Promise.all([
      bootstrapAuth(true),
      fetchSetupEnvironment().catch((err) => {
        envError.value = apiErrorMessage(err);
        return null;
      }),
      new Promise((r) => setTimeout(r, 700)),
    ]);
    env.value = environment;
    if (environment && !storageTouched.value) applyStorageChoice(environment.recommended, false);
    if (environment && !form.port) form.port = String(environment.port.current);
  } finally {
    checking.value = false;
  }
}

// ---------- 设备信息 → 存储位置 ----------
const volumes = computed<SetupStorageVolume[]>(() => env.value?.volumes ?? []);
// 默认位置所在的存储卷由「默认位置」卡片代表，不重复列出
const choiceVolumes = computed(() => volumes.value.filter((v) => v.path !== env.value?.default.volume));
const defaultRootLabel = computed(() => {
  const root = env.value?.default.dataRoot ?? "";
  return root.replace(/\/appdata$/, "") || root;
});
const selectedVolume = computed(() => volumes.value.find((v) => v.path === storageChoice.value) ?? null);
const platformLabel = computed(() => {
  const p = env.value?.platform;
  if (!p) return "—";
  const version = p.osVersion ? ` ${p.osVersion}` : "";
  return `${p.name}${version} · ${p.arch}`;
});
const modeLabel = computed(() => {
  if (!env.value) return "—";
  return env.value.mode === "docker" ? "Docker 容器" : env.value.mode === "native" ? "直接安装" : env.value.mode || "—";
});
const deviceStatus = computed<"ok" | "warn" | "bad" | null>(() => {
  if (authState.bootError) return "bad";
  if (!env.value) return envError.value ? "warn" : null;
  return env.value.docker.available ? "ok" : "warn";
});
const storageSummary = computed(() => {
  if (!env.value) return "—";
  const usable = volumes.value.filter((v) => v.usable).length;
  if (!volumes.value.length) return "仅数据目录";
  return usable === volumes.value.length ? `${usable} 个存储卷` : `${volumes.value.length} 个存储卷（${usable} 个可写）`;
});

function usedPercent(total: number, free: number): number {
  if (!total) return 0;
  return Math.min(100, Math.max(0, ((total - free) / total) * 100));
}

function applyStorageChoice(choice: string, touched = true) {
  if (touched) storageTouched.value = true;
  const volume = volumes.value.find((v) => v.path === choice);
  if (volume && !volume.usable) return;
  storageChoice.value = volume || choice === "custom" ? choice : "default";
}

// ---------- 访问端口 ----------
const portState = ref<{ port: number; available: boolean; reason?: string } | null>(null);
const portChecking = ref(false);
const currentPort = computed(() => env.value?.port.current ?? 0);
const portEditable = computed(() => env.value?.port.editable ?? false);
const portNumber = computed(() => {
  const v = form.port.trim();
  return /^\d{1,5}$/.test(v) ? Number(v) : NaN;
});
const portChanged = computed(() => portEditable.value && portNumber.value !== currentPort.value);
const portProblem = computed(() => {
  if (!portEditable.value || !env.value) return "";
  const n = portNumber.value;
  if (!Number.isInteger(n) || n < 1 || n > 65535) return "端口范围为 1-65535";
  if (n === currentPort.value) return "";
  if (portState.value?.port === n && !portState.value.available) return portState.value.reason || `端口 ${n} 已被占用`;
  return "";
});
const hostLabel = computed(() => location.hostname || "localhost");
type PortStatus = "current" | "checking" | "ok" | "bad" | "locked";
const portStatus = computed<PortStatus>(() => {
  if (!portEditable.value) return "locked";
  if (portProblem.value) return "bad";
  if (!portChanged.value) return "current";
  if (portChecking.value || portState.value?.port !== portNumber.value) return "checking";
  return "ok";
});
const portStatusLabel = computed(() => ({ current: "当前端口", checking: "检查中", ok: "可用", bad: "不可用", locked: "不可修改" })[portStatus.value]);
const portNote = computed(() => {
  if (!env.value) return "";
  if (!portEditable.value) return env.value.port.reason || "";
  if (portChanged.value) return `完成设置后切换到新端口，旧端口保留 30 秒。`;
  return "浏览器通过这个端口访问 1NAS-TOOLS。";
});
const storageProblem = computed(() => pathCards.value.map((c) => c.problem).find(Boolean) || "");
const storageFoot = computed(() => {
  const d = dataPlacement.value;
  const root = form.dataRoot.trim();
  const where = root.startsWith("/") ? `应用位于 ${joinPath(root, "appdata")}/<应用>。` : "";
  return `${where}${d ? `${d.label} 可用 ${formatBytes(d.freeBytes)}。` : ""}目录不存在时会自动创建。`;
});
let portTimer: number | undefined;
let portAbort: AbortController | null = null;
watch(portNumber, (n) => {
  window.clearTimeout(portTimer);
  portAbort?.abort();
  if (!portChanged.value || !Number.isInteger(n) || n < 1 || n > 65535) {
    portChecking.value = false;
    return;
  }
  portChecking.value = true;
  portTimer = window.setTimeout(async () => {
    portAbort = new AbortController();
    try {
      portState.value = await checkSetupPort(n, portAbort.signal);
    } catch (err) {
      if (!(err instanceof DOMException && err.name === "AbortError")) portState.value = null;
    } finally {
      portChecking.value = false;
    }
  }, 350);
});

// ---------- 确认目录 ----------
const picker = ref<"dataRoot" | "backupDir" | null>(null);
const pickerPlaces = computed(() => {
  const places = volumes.value.filter((v) => v.path !== "/").map((v) => ({ name: v.path, path: v.path, freeBytes: v.freeBytes, writable: v.writable }));
  const defaultRoot = env.value?.default.dataRoot.replace(/\/appdata$/, "");
  if (defaultRoot) places.unshift({ name: "管理器数据目录", path: defaultRoot, freeBytes: env.value?.default.freeBytes ?? 0, writable: true });
  places.push({ name: "宿主机根目录", path: "/", freeBytes: 0, writable: true });
  return places;
});
function pickFolder(path: string) {
  if (picker.value) form[picker.value] = path;
  picker.value = null;
}
// 进入「确认目录」时按所选位置填入建议值；位置没变时保留用户上次的修改
const prefilledFor = ref<string | null>(null);
const suggestion = computed(() => {
  if (storageChoice.value === "default") {
    return { dataRoot: env.value?.default.dataRoot ?? "", backupDir: env.value?.default.backupDir ?? "" };
  }
  const volume = selectedVolume.value;
  if (volume) return { dataRoot: volume.suggestedDataRoot, backupDir: volume.suggestedBackupDir };
  return { dataRoot: "", backupDir: "" };
});
function prefillPaths(force = false) {
  if (!force && prefilledFor.value === storageChoice.value) return;
  prefilledFor.value = storageChoice.value;
  form.dataRoot = suggestion.value.dataRoot;
  form.backupDir = suggestion.value.backupDir;
}
const pathsChanged = computed(
  () => form.dataRoot.trim() !== suggestion.value.dataRoot || form.backupDir.trim() !== suggestion.value.backupDir,
);

function normalizePath(value: string): string {
  const v = value.trim().replace(/\/+/g, "/");
  return v.length > 1 ? v.replace(/\/$/, "") : v;
}
function joinPath(base: string, child: string): string {
  const b = normalizePath(base);
  return b === "/" ? `/${child}` : `${b}/${child}`;
}

// 路径落在哪个存储卷上（最长前缀匹配），用于显示可用空间与只读提示
interface Placement {
  label: string;
  freeBytes: number;
  totalBytes: number;
  writable: boolean;
}
function placementOf(value: string): Placement | null {
  const v = normalizePath(value);
  if (!v.startsWith("/") || !env.value) return null;
  const within = (root: string) => root === "/" || v === root || v.startsWith(root + "/");
  const defaultRoot = normalizePath(env.value.default.dataRoot).replace(/\/appdata$/, "");
  if (defaultRoot && within(defaultRoot)) {
    return { label: "管理器数据目录", freeBytes: env.value.default.freeBytes, totalBytes: env.value.default.totalBytes, writable: true };
  }
  let best: SetupStorageVolume | null = null;
  for (const volume of volumes.value) {
    if (within(volume.path) && (!best || volume.path.length > best.path.length)) best = volume;
  }
  if (!best) return null;
  return { label: best.path, freeBytes: best.freeBytes, totalBytes: best.totalBytes, writable: best.writable };
}
const doneAddress = computed(() => `${location.hostname}:${result.value?.port || location.port || currentPort.value}`);
const pathCards = computed(() => [
  {
    field: "dataRoot" as const,
    label: "应用数据",
    placeholder: "/vol1/1nas",
    placement: dataPlacement.value,
    problem: pathProblem(form.dataRoot) || pathPlacement(form.dataRoot),
    hint: form.dataRoot.trim().startsWith("/") ? `应用位于 ${joinPath(form.dataRoot, "appdata")}/<应用>` : "应用配置与数据的根目录",
  },
  {
    field: "backupDir" as const,
    label: "备份",
    placeholder: "/vol1/1nas/backups",
    placement: backupPlacement.value,
    problem: pathProblem(form.backupDir) || pathPlacement(form.backupDir),
    hint: form.backupDir.trim().startsWith("/") ? "" : "应用备份存放的位置",
  },
]);
const dataPlacement = computed(() => placementOf(form.dataRoot));
const backupPlacement = computed(() => placementOf(form.backupDir));
function pathPlacement(value: string): string {
  const v = normalizePath(value);
  const d = env.value?.default;
  if (d && v.startsWith("/")) {
    const root = normalizePath(d.dataRoot).replace(/\/appdata$/, "");
    const inside = v === root || v.startsWith(root + "/");
    if (inside && v !== normalizePath(d.dataRoot) && v !== normalizePath(d.backupDir)) {
      return "管理器数据目录内只能使用默认目录";
    }
  }
  const placement = placementOf(value);
  if (placement && !placement.writable) {
    return env.value?.mode === "docker" ? `${placement.label} 是只读的：Docker 部署需要先把它挂载进面板容器` : `${placement.label} 是只读的`;
  }
  return "";
}

// 只有与默认值一致时才留空交给后端：后端不接受数据目录内的显式路径
function payloadPath(value: string, fallback: string | undefined): string {
  const v = normalizePath(value);
  return fallback && v === normalizePath(fallback) ? "" : v;
}

function onKeydown(event: KeyboardEvent) {
  if (picker.value) return;
  if (event.key !== "Enter" || event.isComposing) return;
  if ((event.target as HTMLElement | null)?.tagName === "BUTTON") return;
  if (step.value === "hello") {
    event.preventDefault();
    void start();
  } else if (step.value !== "installing") {
    event.preventDefault();
    void next();
  }
}

// ---------- 安装 ----------
const ERROR_STEP: Record<string, Step> = {
  E_INVALID_USERNAME: "account",
  E_WEAK_PASSWORD: "account",
  E_INVALID_DATA_ROOT: "paths",
  E_PORT_UNAVAILABLE: "paths",
  E_DATA_ROOT_NOT_WRITABLE: "paths",
};

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

async function install() {
  go("installing");
  progress.value = 0.08;
  progressLabel.value = "正在检查存储位置…";
  try {
    await sleep(500);
    progress.value = 0.35;
    progressLabel.value = "正在创建管理员账户…";
    result.value = await completeSetup({
      username: form.username.trim(),
      password: form.password,
      dataRoot: payloadPath(form.dataRoot, env.value?.default.dataRoot),
      backupDir: payloadPath(form.backupDir, env.value?.default.backupDir),
      port: portChanged.value ? portNumber.value : 0,
    });
    progress.value = 0.72;
    progressLabel.value = "正在登录…";
    try {
      await login(form.username.trim(), form.password);
      loggedIn.value = true;
    } catch {
      loggedIn.value = false;
    }
    progress.value = 1;
    progressLabel.value = "即将完成…";
    await sleep(600);
    go("done");
  } catch (err) {
    if (err instanceof ApiError && err.code === "E_ALREADY_INITIALIZED") {
      await bootstrapAuth(true);
      await router.replace("/login");
      return;
    }
    const target = err instanceof ApiError ? ERROR_STEP[err.code] ?? "paths" : "paths";
    go(target);
    error.value = apiErrorMessage(err);
  }
}

async function enterDesktop() {
  // 端口已切换：跳到新地址。会话 Cookie 只绑定主机名，换端口后仍然有效
  if (result.value?.portChanged) {
    const url = new URL(location.href);
    url.port = String(result.value.port);
    url.pathname = loggedIn.value ? "/" : "/login";
    url.search = loggedIn.value ? "" : `?username=${encodeURIComponent(form.username.trim() || "admin")}`;
    location.assign(url.toString());
    return;
  }
  if (loggedIn.value) {
    await router.replace("/");
  } else {
    await router.replace({ path: "/login", query: { username: form.username.trim() || "admin" } });
  }
}

watch(step, () => {
  showPassword.value = false;
});
watch([form, storageChoice], () => {
  error.value = "";
}, { deep: true });
</script>

<template>
  <div class="sa-screen" :class="{ 'is-hello': step === 'hello' }">
    <!-- 你好 -->
    <Transition name="sa-fade">
      <section v-if="step === 'hello'" class="sa-hello" aria-label="欢迎">
        <div class="sa-hello__stage" aria-live="polite">
          <Transition name="sa-greet" mode="out-in">
            <h1 :key="greetingIndex" class="sa-hello__word" :class="{ 'is-cjk': greetingIsCJK }">{{ GREETINGS[greetingIndex] }}</h1>
          </Transition>
        </div>
        <div class="sa-hello__foot">
          <button type="button" class="sa-hello__go" aria-label="开始设置" @click="start">
            <ArrowRight :size="22" :stroke-width="2.2" />
          </button>
          <span>开始设置 1NAS-TOOLS</span>
        </div>
      </section>
    </Transition>

    <!-- 设置助理窗口 -->
    <Transition name="sa-window">
      <div v-if="step !== 'hello'" class="sa-window" role="dialog" aria-modal="true" aria-label="1NAS-TOOLS 设置助理">
        <div ref="bodyRef" class="sa-window__body">
          <Transition :name="direction === 'forward' ? 'sa-forward' : 'sa-back'" mode="out-in" @after-enter="focusPane">
            <!-- 了解这台设备：读取系统、Docker 与存储卷，供「存储位置」推荐使用 -->
            <section v-if="step === 'device'" key="device" class="sa-pane">
              <SetupArt kind="device" :busy="checking" :status="deviceStatus" />
              <h2>了解这台设备</h2>
              <p class="sa-lead">{{ checking ? "正在读取系统、Docker 与存储卷…" : "下一步会据此推荐数据的存放位置。" }}</p>
              <ul class="sa-list">
                <li>
                  <span>系统</span>
                  <strong v-if="checking" class="is-pending"><LoaderCircle :size="14" class="sa-spin" />正在读取…</strong>
                  <strong v-else-if="authState.bootError" class="is-bad"><CircleAlert :size="14" />无法连接管理器</strong>
                  <strong v-else>{{ platformLabel }}</strong>
                </li>
                <li><span>部署方式</span><strong>{{ checking ? "…" : modeLabel }}</strong></li>
                <li>
                  <span>Docker</span>
                  <strong v-if="checking">…</strong>
                  <strong v-else-if="env?.docker.available" class="is-ok"><Check :size="14" />{{ env.docker.version ? "v" + env.docker.version : "可用" }}</strong>
                  <strong v-else-if="env" class="is-bad"><CircleAlert :size="14" />不可用</strong>
                  <strong v-else>—</strong>
                </li>
                <li><span>存储</span><strong>{{ checking ? "…" : storageSummary }}</strong></li>
              </ul>
              <div v-if="authState.bootError && !checking" class="sa-note sa-note--bad">
                <span>{{ authState.bootError }}</span>
                <button type="button" class="sa-link" @click="recheck">重新检查</button>
              </div>
              <div v-else-if="envError && !checking" class="sa-note sa-note--warn">
                <span>未能读取存储卷，仍可使用默认位置或手动填写。</span>
                <button type="button" class="sa-link" @click="recheck">重新读取</button>
              </div>
              <div v-else-if="env && !env.docker.available && !checking" class="sa-note sa-note--warn">
                <span>Docker 不可用。可以先完成设置，安装应用前再连接。</span>
                <button type="button" class="sa-link" @click="recheck">重新读取</button>
              </div>
            </section>

            <!-- 创建管理员 -->
            <section v-else-if="step === 'account'" key="account" class="sa-pane">
              <SetupArt kind="account" :letter="avatarLetter" :level="form.password ? strength : 0" />
              <h2>创建管理员账户</h2>
              <p class="sa-lead">用于登录并管理这台设备上的全部应用。</p>
              <div class="sa-form sa-form--grid">
                <label class="sa-row">
                  <span>账户名称</span>
                  <input
                    v-model="form.username"
                    class="sa-input"
                    :class="{ 'is-invalid': !!usernameProblem }"
                    autocomplete="username"
                    autocapitalize="off"
                    spellcheck="false"
                    placeholder="admin"
                    :aria-invalid="!!usernameProblem"
                    aria-describedby="sa-username-hint"
                  />
                </label>
                <p v-if="usernameProblem" id="sa-username-hint" class="sa-row sa-row--hint is-bad">
                  <span /><span>{{ usernameProblem }}</span>
                </p>
                <label class="sa-row">
                  <span>密码</span>
                  <span class="sa-password">
                    <input
                      v-model="form.password"
                      class="sa-input"
                      :type="showPassword ? 'text' : 'password'"
                      autocomplete="new-password"
                      :placeholder="`至少 ${MIN_PASSWORD} 位`"
                      aria-describedby="sa-strength"
                      data-autofocus
                    />
                    <button type="button" class="sa-eye" :aria-label="showPassword ? '隐藏密码' : '显示密码'" @click="showPassword = !showPassword">
                      <EyeOff v-if="showPassword" :size="15" />
                      <Eye v-else :size="15" />
                    </button>
                  </span>
                </label>
                <div id="sa-strength" class="sa-row sa-row--hint" aria-live="polite">
                  <span />
                  <span class="sa-strength" :class="'level-' + (form.password ? strength : 0)">
                    <span class="sa-strength__bars" aria-hidden="true"><i v-for="n in 4" :key="n" :class="{ on: form.password && n <= Math.max(1, strength) }" /></span>
                    <em>{{ form.password ? `密码强度：${strengthLabel}` : "建议混合大小写字母、数字和符号" }}</em>
                  </span>
                </div>
                <label class="sa-row">
                  <span>验证</span>
                  <span class="sa-password">
                    <input
                      v-model="form.confirm"
                      class="sa-input"
                      :class="{ 'is-invalid': confirmState === 'bad' }"
                      type="password"
                      autocomplete="new-password"
                      placeholder="再次输入密码"
                      :aria-invalid="confirmState === 'bad'"
                      aria-describedby="sa-confirm-hint"
                    />
                    <span v-if="confirmState === 'ok'" class="sa-field-check" aria-hidden="true"><Check :size="14" :stroke-width="2.6" /></span>
                  </span>
                </label>
                <p id="sa-confirm-hint" class="sa-row sa-row--hint" :class="confirmState ? 'is-' + confirmState : ''" aria-live="polite">
                  <span /><span>{{ confirmState === "ok" ? "两次输入一致" : confirmState === "bad" ? "两次输入的密码不一致" : "" }}</span>
                </p>
              </div>
            </section>

            <!-- 存储位置：基于「了解这台设备」读到的存储卷 -->
            <section v-else-if="step === 'storage'" key="storage" class="sa-pane">
              <SetupArt kind="storage" />
              <h2>选择存储位置</h2>
              <p class="sa-lead">应用数据和备份保存在这里，之后可在「设置」中修改。</p>
              <div class="sa-choices" role="radiogroup" aria-label="存储位置">
                <button
                  type="button"
                  role="radio"
                  class="sa-choice"
                  :class="{ 'is-on': storageChoice === 'default' }"
                  :aria-checked="storageChoice === 'default'"
                  @click="applyStorageChoice('default')"
                >
                  <i class="sa-radio" />
                  <span class="sa-choice__main">
                    <span class="sa-choice__head">
                      <span class="sa-choice__title">
                        <strong>默认位置</strong>
                        <em v-if="env?.recommended === 'default'" class="sa-badge">推荐</em>
                      </span>
                      <small v-if="env?.default.totalBytes" class="sa-cap">可用 {{ formatBytes(env.default.freeBytes) }} / {{ formatBytes(env.default.totalBytes) }}</small>
                    </span>
                    <span v-if="env?.default.totalBytes" class="sa-meter" :class="{ 'is-low': lowSpace(env.default.totalBytes, env.default.freeBytes) }">
                      <i :style="{ width: usedPercent(env.default.totalBytes, env.default.freeBytes) + '%' }" />
                    </span>
                    <small class="is-mono">{{ env ? defaultRootLabel : "管理器数据目录下的 appdata 与 backups" }}</small>
                  </span>
                </button>
                <button
                  v-for="volume in choiceVolumes"
                  :key="volume.path"
                  type="button"
                  role="radio"
                  class="sa-choice"
                  :class="{ 'is-on': storageChoice === volume.path }"
                  :aria-checked="storageChoice === volume.path"
                  :disabled="!volume.usable"
                  @click="applyStorageChoice(volume.path)"
                >
                  <i class="sa-radio" />
                  <span class="sa-choice__main">
                    <span class="sa-choice__head">
                      <span class="sa-choice__title">
                        <strong class="is-mono">{{ volume.path }}</strong>
                        <em class="sa-tag">{{ volume.fstype }}</em>
                        <em v-if="env?.recommended === volume.path" class="sa-badge">推荐</em>
                      </span>
                      <small class="sa-cap">可用 {{ formatBytes(volume.freeBytes) }} / {{ formatBytes(volume.totalBytes) }}</small>
                    </span>
                    <span class="sa-meter" :class="{ 'is-low': lowSpace(volume.totalBytes, volume.freeBytes) }"><i :style="{ width: usedPercent(volume.totalBytes, volume.freeBytes) + '%' }" /></span>
                    <small v-if="!volume.usable" class="is-warn">{{ volume.reason }}</small>
                  </span>
                </button>
                <button
                  type="button"
                  role="radio"
                  class="sa-choice"
                  :class="{ 'is-on': storageChoice === 'custom' }"
                  :aria-checked="storageChoice === 'custom'"
                  @click="applyStorageChoice('custom')"
                >
                  <i class="sa-radio" />
                  <span class="sa-choice__main">
                    <span class="sa-choice__head">
                      <strong>其他位置</strong>
                      <small class="sa-cap">下一步手动填写</small>
                    </span>
                  </span>
                </button>
              </div>
            </section>

            <!-- 确认目录：两张位置卡片，可直接改路径或用「更改…」浏览、新建文件夹 -->
            <section v-else-if="step === 'paths'" key="paths" class="sa-pane">
              <SetupArt kind="folder" />
              <h2>确认目录与端口</h2>
              <p class="sa-lead">之后也可以在「设置」中修改。</p>

              <!-- macOS 系统设置式分组表单 -->
              <div class="sa-group-wrap">
                <div class="sa-group-head">
                  <h3 class="sa-group-title">存储</h3>
                  <Transition name="sa-fade-quick">
                    <button v-if="pathsChanged && suggestion.dataRoot" type="button" class="sa-group-action" @click="prefillPaths(true)">
                      <RotateCcw :size="11" :stroke-width="2.2" />恢复建议目录
                    </button>
                  </Transition>
                </div>
                <div class="sa-group">
                  <div v-for="item in pathCards" :key="item.field" class="sa-grow sa-grow--path" :class="{ 'is-warn': !!item.problem }">
                    <span class="sa-grow__label">{{ item.label }}</span>
                    <input
                      v-model="form[item.field]"
                      class="sa-grow__field is-path"
                      spellcheck="false"
                      autocapitalize="off"
                      :placeholder="item.placeholder"
                      :aria-label="`${item.label}目录`"
                      :aria-invalid="!!item.problem"
                      :title="form[item.field]"
                    />
                    <button type="button" class="sa-mbtn" :aria-label="`选取${item.label}目录`" @click="picker = item.field">选取…</button>
                  </div>
                </div>
                <p class="sa-group-foot" :class="{ 'is-warn': !!storageProblem }">
                  <template v-if="storageProblem">{{ storageProblem }}</template>
                  <template v-else>{{ storageFoot }}</template>
                </p>

                <div class="sa-group-head"><h3 class="sa-group-title">网络</h3></div>
                <div class="sa-group">
                  <div class="sa-grow" :class="{ 'is-warn': !!portProblem }">
                    <span class="sa-grow__label">访问端口</span>
                    <span class="sa-grow__status" :class="'is-' + portStatus">
                      <LoaderCircle v-if="portStatus === 'checking'" :size="11" class="sa-spin" />
                      <template v-else-if="portStatus === 'ok' || portStatus === 'bad'">{{ portStatusLabel }}</template>
                    </span>
                    <input
                      v-model="form.port"
                      class="sa-grow__field is-port"
                      inputmode="numeric"
                      maxlength="5"
                      spellcheck="false"
                      aria-label="访问端口"
                      :readonly="!portEditable"
                      :disabled="!portEditable"
                      :placeholder="String(currentPort || 9080)"
                    />
                  </div>
                </div>
                <p class="sa-group-foot" :class="{ 'is-warn': !!portProblem }">
                  <template v-if="portProblem">{{ portProblem }}</template>
                  <template v-else-if="!portEditable">{{ portNote }}</template>
                  <template v-else>
                    访问地址 <span class="is-mono">http://{{ hostLabel }}:{{ form.port || currentPort }}</span>
                    <template v-if="portChanged">。完成后切换，旧端口保留 30 秒。</template>
                  </template>
                </p>
              </div>
            </section>

            <!-- 正在设置 -->
            <section v-else-if="step === 'installing'" key="installing" class="sa-pane sa-pane--center">
              <SetupArt kind="installing" />
              <h2>正在设置你的 1NAS-TOOLS</h2>
              <div class="sa-progress" role="progressbar" :aria-valuenow="Math.round(progress * 100)" aria-valuemin="0" aria-valuemax="100">
                <i :style="{ transform: `scaleX(${progress})` }" />
              </div>
              <p class="sa-lead sa-lead--small">{{ progressLabel }}</p>
            </section>

            <!-- 欢迎 -->
            <section v-else key="done" class="sa-pane sa-pane--center">
              <SetupArt kind="done" />
              <h2>欢迎使用 1NAS-TOOLS</h2>
              <p class="sa-lead">{{ loggedIn ? "你已登录为" : "请使用刚创建的账户登录：" }}
                <strong>{{ result?.user.username || form.username }}</strong>。</p>
              <ul class="sa-list sa-list--compact">
                <li><span>数据目录</span><strong class="is-mono">{{ result?.dataRoot || "默认位置" }}</strong></li>
                <li><span>备份</span><strong class="is-mono">{{ result?.backupDir || "默认位置" }}</strong></li>
                <li><span>访问地址</span><strong class="is-mono">{{ doneAddress }}</strong></li>
              </ul>
            </section>
          </Transition>
          <Transition name="sa-fade-quick">
            <p v-if="error" class="sa-alert" role="alert"><CircleAlert :size="14" aria-hidden="true" />{{ error }}</p>
          </Transition>
        </div>

        <SetupFolderPicker
          v-if="picker"
          :title="picker === 'dataRoot' ? '选择数据目录' : '选择备份目录'"
          :initial-path="form[picker] || selectedVolume?.path || '/'"
          :places="pickerPlaces"
          @select="pickFolder"
          @close="picker = null"
        />

        <footer v-if="step !== 'installing'" class="sa-window__bar">
          <div class="sa-bar__side">
            <button v-if="showBack" type="button" class="sa-btn" @click="back">返回</button>
          </div>
          <div class="sa-dots">
            <template v-if="dotIndex >= 0">
              <i v-for="(s, i) in DOT_STEPS" :key="s" :class="{ 'is-on': i === dotIndex, 'is-done': i < dotIndex }" aria-hidden="true" />
              <span class="sa-sr">第 {{ dotIndex + 1 }} 步，共 {{ DOT_STEPS.length }} 步</span>
            </template>
          </div>
          <div class="sa-bar__side sa-bar__side--end">
            <button
              type="button"
              class="sa-btn sa-btn--primary"
              :disabled="step === 'device' && (checking || Boolean(authState.bootError))"
              @click="next"
            >
              {{ step === "done" ? (loggedIn ? "开始使用" : "前往登录") : "继续" }}
            </button>
          </div>
        </footer>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
/* ============================================================
   设置助理（macOS Setup Assistant）
   - 背景：清晰的桌面壁纸 + 径向压暗，与登录页一致；模糊只留给窗口这一层功能面板（liquid-glass.md）
   - 窗口：固定尺寸，标题区在每一步的同一位置，换步时不跳动；底部居中步骤指示（page-controls.md）
   - 内容列统一 460px；文字 ≥ 12px，手机输入框 16px 防止 iOS 聚焦放大
   ============================================================ */

.sa-screen {
  --sa-text: #f5f5f7;
  --sa-text-2: rgb(235 235 245 / 0.68);
  --sa-text-3: rgb(235 235 245 / 0.55);
  --sa-hair: rgb(255 255 255 / 0.1);
  --sa-fill: rgb(255 255 255 / 0.055);
  --sa-fill-2: rgb(255 255 255 / 0.09);
  --sa-accent: #0a84ff;
  --sa-accent-text: #4aa3ff;
  --sa-ok: #30d158;
  --sa-warn: #ffb340;
  --sa-bad: #ff7a72;
  --sa-col: 460px;
  position: relative;
  display: grid;
  min-height: 100vh;
  min-height: 100dvh;
  place-items: center;
  padding: 24px;
  overflow: hidden;
  color: var(--sa-text);
  background: var(--desktop-backdrop);
  font-family: var(--font-sans);
  font-size: 13px;
  letter-spacing: 0;
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
}

.sa-screen::before {
  position: absolute;
  inset: 0;
  background: radial-gradient(ellipse at 50% 40%, rgb(0 0 0 / 0.18) 0%, rgb(0 0 0 / 0.5) 100%);
  content: "";
  transition: background 0.8s ease;
}

.sa-screen.is-hello::before {
  background: radial-gradient(ellipse at 50% 42%, rgb(0 0 0 / 0.28) 0%, rgb(0 0 0 / 0.62) 100%);
}

/* ---------- 你好 ---------- */
.sa-hello {
  position: absolute;
  inset: 0;
  z-index: 1;
  display: grid;
  grid-template-rows: 1fr auto;
  place-items: center;
  padding: 0 24px 9vh;
}

.sa-hello__stage {
  display: grid;
  min-height: 160px;
  place-items: center;
}

.sa-hello__word {
  margin: 0;
  padding: 0.08em 0.04em;
  background: linear-gradient(180deg, #fff 30%, rgb(255 255 255 / 0.74));
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
  font-family: var(--font-display);
  font-size: clamp(68px, 11vw, 132px);
  font-weight: 200;
  letter-spacing: -0.035em;
  line-height: 1.05;
  text-shadow: 0 2px 30px rgb(0 0 0 / 0.18);
}

/* 中日韩文字：苹方 Ultralight 笔画过细，改用 Light 并恢复正常字距 */
.sa-hello__word.is-cjk {
  font-size: clamp(60px, 9.5vw, 116px);
  font-weight: 300;
  letter-spacing: 0.02em;
}

.sa-hello__foot {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  color: rgb(255 255 255 / 0.72);
  font-size: 14px;
  font-weight: 500;
}

.sa-hello__go {
  display: grid;
  width: 56px;
  height: 56px;
  place-items: center;
  border: 0.5px solid rgb(255 255 255 / 0.32);
  border-radius: 50%;
  background: rgb(255 255 255 / 0.16);
  box-shadow: inset 0 0.5px 0 rgb(255 255 255 / 0.38), 0 10px 28px rgb(0 0 0 / 0.32);
  backdrop-filter: blur(20px) saturate(160%);
  -webkit-backdrop-filter: blur(20px) saturate(160%);
  color: #fff;
  cursor: pointer;
  transition: background 0.2s ease, transform 0.2s ease;
}

.sa-hello__go:hover {
  background: rgb(255 255 255 / 0.24);
  transform: translateX(2px);
}

.sa-hello__go:focus-visible {
  outline: 3px solid rgb(10 132 255 / 0.7);
  outline-offset: 3px;
}

/* ---------- 窗口 ---------- */
.sa-window {
  position: relative;
  z-index: 1;
  display: flex;
  width: min(680px, 100%);
  height: min(620px, calc(100dvh - 48px));
  flex-direction: column;
  border: 0.5px solid rgb(255 255 255 / 0.15);
  border-radius: 18px;
  background: rgb(30 31 35 / 0.74);
  backdrop-filter: blur(40px) saturate(170%);
  -webkit-backdrop-filter: blur(40px) saturate(170%);
  box-shadow:
    inset 0 0.5px 0 rgb(255 255 255 / 0.12),
    0 0 0 0.5px rgb(0 0 0 / 0.7),
    0 24px 60px rgb(0 0 0 / 0.4),
    0 60px 140px rgb(0 0 0 / 0.3);
  overflow: hidden;
}

.sa-window__body {
  display: flex;
  min-height: 0;
  flex: 1;
  flex-direction: column;
  padding: 40px 72px 4px;
  overflow: hidden auto;
  scrollbar-width: thin;
}

/* 标题区在每一步都从同一高度开始，换步时插图与标题不跳动 */
.sa-pane {
  display: flex;
  flex: 1 0 auto;
  flex-direction: column;
  align-items: center;
  padding-bottom: 12px;
  text-align: center;
}

/* 正在设置 / 欢迎：没有表单，整体在窗口里居中 */
.sa-pane--center {
  justify-content: center;
  padding-bottom: 36px;
}

.sa-pane h2 {
  margin: 0 0 8px;
  font-family: var(--font-display);
  font-size: 28px;
  font-weight: 600;
  letter-spacing: -0.012em;
  line-height: 1.2;
}

.sa-lead {
  max-width: var(--sa-col);
  margin: 0 0 24px;
  color: var(--sa-text-2);
  font-size: 13px;
  line-height: 1.55;
}

.sa-lead strong {
  color: var(--sa-text);
  font-weight: 600;
}

.sa-lead--small {
  margin-top: 14px;
  font-size: 12px;
}

/* 内联错误：放在内容下方，读屏通过 role="alert" 播报 */
.sa-alert {
  display: flex;
  width: min(var(--sa-col), 100%);
  align-items: flex-start;
  gap: 8px;
  margin: 4px auto 8px;
  border: 0.5px solid rgb(255 105 97 / 0.32);
  border-radius: 10px;
  background: rgb(255 69 58 / 0.12);
  padding: 9px 12px;
  color: #ffa49e;
  font-size: 12.5px;
  line-height: 1.5;
  text-align: left;
}

.sa-alert svg {
  flex: none;
  margin-top: 2.5px;
}

/* ---------- 信息列表（类似「关于本机」） ---------- */
.sa-list {
  width: min(var(--sa-col), 100%);
  margin: 0;
  padding: 0;
  border: 0.5px solid var(--sa-hair);
  border-radius: 12px;
  background: var(--sa-fill);
  list-style: none;
  text-align: left;
}

.sa-list li {
  display: flex;
  min-height: 42px;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 0 16px;
  font-size: 13px;
}

.sa-list li + li {
  box-shadow: inset 0 0.5px 0 var(--sa-hair);
}

.sa-list span {
  color: rgb(245 245 247 / 0.9);
}

.sa-list strong {
  display: inline-flex;
  min-width: 0;
  align-items: center;
  gap: 6px;
  color: var(--sa-text-2);
  font-weight: 400;
  text-align: right;
}

.sa-list strong.is-ok {
  color: var(--sa-ok);
}

.sa-list strong.is-bad {
  color: var(--sa-bad);
}

.sa-list strong.is-mono {
  font-family: var(--font-mono);
  font-size: 12px;
  word-break: break-all;
}

.sa-list--compact li {
  min-height: 38px;
}

.sa-note {
  display: flex;
  width: min(var(--sa-col), 100%);
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 12px;
  font-size: 12.5px;
  text-align: left;
}

.sa-note--bad span {
  color: #ff9a93;
  line-height: 1.5;
}

.sa-note--warn span {
  color: #ffcc66;
  line-height: 1.5;
}

.sa-link {
  flex: none;
  border: 0;
  border-radius: 6px;
  background: none;
  padding: 2px 6px;
  color: var(--sa-accent-text);
  font: inherit;
  font-size: 12.5px;
  cursor: pointer;
}

.sa-link:hover {
  background: rgb(10 132 255 / 0.14);
}

.sa-link:focus-visible {
  outline: 3px solid rgb(10 132 255 / 0.5);
}

/* ---------- 账户表单：右对齐标签 + 输入框，提示紧跟所属字段 ---------- */
.sa-form {
  display: grid;
  width: min(var(--sa-col), 100%);
  gap: 10px;
  text-align: left;
}

.sa-row {
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr);
  align-items: center;
  gap: 12px;
  margin: 0;
  font-size: 13px;
}

.sa-row > span:first-child {
  color: rgb(245 245 247 / 0.88);
  text-align: right;
}

/* 字段下方的提示行：与输入框左缘对齐，收紧与上一行的间距 */
.sa-row--hint {
  min-height: 16px;
  margin-top: -4px;
  color: var(--sa-text-3);
  font-size: 12px;
  line-height: 1.4;
}

.sa-row--hint:empty,
.sa-row--hint > span:last-child:empty {
  min-height: 0;
}

.sa-row--hint.is-bad > span:last-child {
  color: var(--sa-bad);
}

.sa-row--hint.is-ok > span:last-child {
  color: var(--sa-ok);
}

.sa-input {
  width: 100%;
  height: 32px;
  box-sizing: border-box;
  border: 0.5px solid rgb(255 255 255 / 0.18);
  border-radius: 8px;
  background: rgb(255 255 255 / 0.07);
  box-shadow: inset 0 0.5px 1px rgb(0 0 0 / 0.25);
  padding: 0 11px;
  color: var(--sa-text);
  font: inherit;
  font-size: 13px;
  outline: none;
  transition: box-shadow 0.15s ease, border-color 0.15s ease;
}

.sa-input::placeholder {
  color: rgb(245 245 247 / 0.36);
}

.sa-input:focus {
  border-color: rgb(10 132 255 / 0.9);
  box-shadow: 0 0 0 3.5px rgb(10 132 255 / 0.4);
}

.sa-input.is-invalid {
  border-color: rgb(255 105 97 / 0.85);
}

.sa-input.is-invalid:focus {
  box-shadow: 0 0 0 3.5px rgb(255 69 58 / 0.32);
}

.sa-password {
  position: relative;
  display: block;
}

.sa-password .sa-input {
  padding-right: 36px;
}

.sa-eye {
  position: absolute;
  top: 3px;
  right: 3px;
  display: grid;
  width: 26px;
  height: 26px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: none;
  color: rgb(245 245 247 / 0.55);
  cursor: pointer;
}

.sa-eye:hover {
  background: rgb(255 255 255 / 0.08);
  color: var(--sa-text);
}

.sa-eye:focus-visible {
  outline: 2px solid rgb(10 132 255 / 0.7);
}

.sa-field-check {
  position: absolute;
  top: 50%;
  right: 11px;
  display: grid;
  color: var(--sa-ok);
  transform: translateY(-50%);
  animation: sa-pop 0.3s cubic-bezier(0.2, 0.9, 0.3, 1.4) both;
}

/* 密码强度：四格指示 + 文字（颜色不是唯一信息来源） */
.sa-strength {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.sa-strength__bars {
  display: inline-flex;
  gap: 3px;
}

.sa-strength__bars i {
  width: 22px;
  height: 4px;
  border-radius: 2px;
  background: rgb(255 255 255 / 0.12);
  transition: background 0.25s ease;
}

.sa-strength em {
  color: var(--sa-text-3);
  font-style: normal;
}

.sa-strength.level-1 .sa-strength__bars i.on { background: #ff6961; }
.sa-strength.level-2 .sa-strength__bars i.on { background: #ffb340; }
.sa-strength.level-3 .sa-strength__bars i.on { background: #409cff; }
.sa-strength.level-4 .sa-strength__bars i.on { background: #30d158; }
.sa-strength.level-1 em { color: #ff8a82; }
.sa-strength.level-2 em { color: #ffc266; }
.sa-strength.level-3 em { color: #6cb4ff; }
.sa-strength.level-4 em { color: #4cd964; }

/* ---------- 存储位置：单选卡片 ---------- */
.sa-choices {
  display: flex;
  width: min(var(--sa-col), 100%);
  flex-direction: column;
  gap: 8px;
}

.sa-choice {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  border: 0.5px solid var(--sa-hair);
  border-radius: 12px;
  background: var(--sa-fill);
  padding: 13px 16px;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background 0.15s ease, border-color 0.15s ease, box-shadow 0.2s ease;
}

.sa-choice:hover {
  background: var(--sa-fill-2);
}

.sa-choice.is-on {
  border-color: rgb(10 132 255 / 0.85);
  background: rgb(10 132 255 / 0.13);
  box-shadow: 0 0 0 0.5px rgb(10 132 255 / 0.85);
}

.sa-choice:focus-visible {
  outline: 3px solid rgb(10 132 255 / 0.5);
  outline-offset: 1px;
}

.sa-choice span {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.sa-choice strong {
  font-size: 13.5px;
  font-weight: 600;
}

.sa-choice small {
  color: var(--sa-text-3);
  font-size: 12px;
  line-height: 1.45;
}

.sa-radio {
  flex: none;
  width: 16px;
  height: 16px;
  margin-top: 1px;
  box-sizing: border-box;
  border: 1px solid rgb(255 255 255 / 0.38);
  border-radius: 50%;
  transition: border-width 0.18s cubic-bezier(0.2, 0.9, 0.3, 1.4);
}

.sa-choice.is-on .sa-radio {
  border: 5px solid var(--sa-accent);
  background: #fff;
}

.sa-choice:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.sa-choice:disabled:hover {
  background: var(--sa-fill);
}

.sa-choice__main {
  min-width: 0;
  flex: 1;
}

.sa-choice .sa-choice__title {
  flex-direction: row;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.sa-choice .sa-choice__head {
  flex-direction: row;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.sa-choice small.sa-cap {
  flex: none;
  color: var(--sa-text-3);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

.sa-choice .is-mono {
  font-family: var(--font-mono);
  font-weight: 500;
  letter-spacing: 0;
  word-break: break-all;
}

.sa-choice small.is-mono {
  font-size: 12px;
  font-weight: 400;
}

.sa-choice small.is-warn {
  color: var(--sa-warn);
}

.sa-badge,
.sa-tag {
  border-radius: 5px;
  padding: 1px 6px;
  font-size: 11px;
  font-style: normal;
  font-weight: 600;
  line-height: 16px;
}

.sa-badge {
  background: rgb(10 132 255 / 0.22);
  color: #6cb4ff;
}

.sa-tag {
  background: rgb(255 255 255 / 0.1);
  color: var(--sa-text-2);
  font-weight: 500;
}

.sa-choice .sa-meter {
  display: block;
  width: 100%;
  height: 4px;
  margin: 5px 0 2px;
  border-radius: 2px;
  background: rgb(255 255 255 / 0.12);
  overflow: hidden;
}

.sa-meter i {
  display: block;
  height: 100%;
  border-radius: 2px;
  background: linear-gradient(90deg, #64d2ff, #0a84ff);
}

/* 剩余空间不足 10%：容量条改为橙色，提醒换一个位置 */
.sa-meter.is-low i {
  background: linear-gradient(90deg, #ffd060, #ff9f0a);
}

/* ---------- 确认目录与端口：系统设置式分组 ---------- */
.sa-lead .is-mono,
.sa-group-foot .is-mono {
  font-family: var(--font-mono);
  font-size: 12px;
}

.sa-group-wrap {
  width: min(var(--sa-col), 100%);
  text-align: left;
  animation: sa-rise 0.42s cubic-bezier(0.2, 0.8, 0.2, 1) 0.08s both;
}

.sa-group-head {
  display: flex;
  min-height: 22px;
  align-items: flex-end;
  justify-content: space-between;
  margin: 0 2px 6px 12px;
}

.sa-group-title {
  margin: 0;
  color: var(--sa-text-2);
  font-size: 12px;
  font-weight: 600;
}

.sa-group-action {
  display: inline-flex;
  height: 22px;
  align-items: center;
  gap: 4px;
  border: 0;
  border-radius: 6px;
  background: none;
  padding: 0 7px;
  color: var(--sa-accent-text);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
  transition: background 0.15s ease;
}

.sa-group-action:hover {
  background: rgb(10 132 255 / 0.14);
}

.sa-group-action:active {
  background: rgb(10 132 255 / 0.22);
}

.sa-group-action:focus-visible {
  outline: 3px solid rgb(10 132 255 / 0.5);
  outline-offset: 1px;
}

.sa-group {
  border: 0.5px solid var(--sa-hair);
  border-radius: 12px;
  background: var(--sa-fill);
  overflow: hidden;
}

.sa-grow {
  display: flex;
  min-height: 46px;
  align-items: center;
  gap: 10px;
  padding: 0 8px 0 14px;
}

.sa-grow + .sa-grow {
  box-shadow: inset 0 0.5px 0 var(--sa-hair);
}

.sa-grow__label {
  flex: none;
  min-width: 56px;
  color: rgb(245 245 247 / 0.92);
  font-size: 13px;
}

/* 路径框常显内嵌底色，一眼就能看出可以直接编辑 */
.sa-grow__field {
  min-width: 0;
  height: 28px;
  flex: 1;
  box-sizing: border-box;
  border: 0.5px solid rgb(255 255 255 / 0.1);
  border-radius: 7px;
  background: rgb(0 0 0 / 0.16);
  padding: 0 9px;
  color: var(--sa-text);
  font: inherit;
  font-size: 12.5px;
  outline: none;
  text-overflow: ellipsis;
  transition: background 0.15s ease, border-color 0.15s ease, box-shadow 0.15s ease;
}

.sa-grow__field.is-path {
  font-family: var(--font-mono);
  font-size: 12px;
}

.sa-grow__field:hover:not(:disabled) {
  border-color: rgb(255 255 255 / 0.16);
}

.sa-grow__field:focus {
  border-color: rgb(10 132 255 / 0.9);
  background: rgb(0 0 0 / 0.26);
  box-shadow: 0 0 0 3px rgb(10 132 255 / 0.4);
}

.sa-grow__field.is-port {
  width: 80px;
  flex: none;
  font-variant-numeric: tabular-nums;
  text-align: center;
}

.sa-grow__field:disabled {
  border-color: transparent;
  background: transparent;
  color: var(--sa-text-3);
  cursor: default;
}

.sa-grow.is-warn .sa-grow__field {
  border-color: rgb(255 179 64 / 0.6);
  color: var(--sa-warn);
}

.sa-grow__status {
  margin-left: auto;
  color: var(--sa-text-3);
  font-size: 12px;
}

.sa-grow__status.is-ok {
  color: var(--sa-ok);
}

.sa-grow__status.is-bad {
  color: var(--sa-warn);
}

.sa-grow__status.is-checking {
  display: inline-flex;
}

.sa-mbtn {
  height: 28px;
  flex: none;
  border: 0.5px solid rgb(255 255 255 / 0.1);
  border-radius: 7px;
  background: rgb(255 255 255 / 0.13);
  box-shadow: 0 0.5px 1px rgb(0 0 0 / 0.3), inset 0 0.5px 0 rgb(255 255 255 / 0.1);
  padding: 0 11px;
  color: var(--sa-text);
  font: inherit;
  font-size: 12.5px;
  cursor: pointer;
}

.sa-mbtn:hover {
  background: rgb(255 255 255 / 0.19);
}

.sa-mbtn:active {
  background: rgb(255 255 255 / 0.24);
}

.sa-mbtn:focus-visible {
  outline: 3px solid rgb(10 132 255 / 0.5);
  outline-offset: 1px;
}

.sa-group-foot {
  margin: 7px 12px 18px;
  color: var(--sa-text-3);
  font-size: 12px;
  line-height: 1.5;
}

.sa-group-foot:last-child {
  margin-bottom: 0;
}

.sa-group-foot.is-warn {
  color: var(--sa-warn);
}

/* ---------- 进度 ---------- */
.sa-progress {
  width: 260px;
  height: 6px;
  margin-top: 22px;
  border-radius: 3px;
  background: rgb(255 255 255 / 0.14);
  overflow: hidden;
}

.sa-progress i {
  display: block;
  height: 100%;
  border-radius: 3px;
  background: var(--sa-accent);
  transform-origin: left;
  transition: transform 0.6s ease;
}

.sa-spin {
  animation: sa-spin 0.9s linear infinite;
}

@keyframes sa-spin {
  to { transform: rotate(360deg); }
}

/* ---------- 底部按钮栏：返回（左）· 步骤指示（中）· 继续（右） ---------- */
.sa-window__bar {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  gap: 16px;
  padding: 14px 24px 22px;
}

.sa-bar__side {
  display: flex;
  gap: 10px;
}

.sa-bar__side--end {
  justify-content: flex-end;
}

.sa-dots {
  display: inline-flex;
  min-height: 6px;
  align-items: center;
  gap: 7px;
}

.sa-dots i {
  width: 6px;
  height: 6px;
  border-radius: 3px;
  background: rgb(255 255 255 / 0.22);
  transition: width 0.3s cubic-bezier(0.2, 0.8, 0.2, 1), background 0.3s ease;
}

.sa-dots i.is-done {
  background: rgb(255 255 255 / 0.5);
}

.sa-dots i.is-on {
  width: 18px;
  background: var(--sa-text);
}

.sa-sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}

.sa-btn {
  position: relative;
  min-width: 92px;
  height: 30px;
  border: 0;
  border-radius: 8px;
  background: rgb(255 255 255 / 0.14);
  padding: 0 20px;
  color: var(--sa-text);
  font: inherit;
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  box-shadow: inset 0 0.5px 0 rgb(255 255 255 / 0.18), 0 0.5px 1.5px rgb(0 0 0 / 0.3);
  transition: background 0.15s ease, filter 0.15s ease;
}

.sa-btn:hover {
  background: rgb(255 255 255 / 0.2);
}

.sa-btn:active {
  filter: brightness(0.9);
}

.sa-btn--primary {
  background: linear-gradient(180deg, #3a95ff, #0a7aff);
  color: #fff;
  box-shadow: inset 0 0.5px 0 rgb(255 255 255 / 0.35), 0 1px 2px rgb(0 0 0 / 0.35);
}

.sa-btn--primary:hover {
  background: linear-gradient(180deg, #4ea0ff, #1d85ff);
}

.sa-btn:disabled {
  opacity: 0.4;
  cursor: default;
}

.sa-btn:focus-visible {
  outline: 3px solid rgb(10 132 255 / 0.55);
  outline-offset: 2px;
}

/* ---------- 过渡 ---------- */
.sa-fade-enter-active,
.sa-fade-leave-active {
  transition: opacity 0.6s ease;
}

.sa-fade-enter-from,
.sa-fade-leave-to {
  opacity: 0;
}

.sa-greet-enter-active {
  transition: opacity 0.7s ease, filter 0.7s ease, transform 0.7s ease;
}

.sa-greet-leave-active {
  transition: opacity 0.45s ease, filter 0.45s ease;
}

.sa-greet-enter-from {
  opacity: 0;
  filter: blur(10px);
  transform: scale(0.96);
}

.sa-greet-leave-to {
  opacity: 0;
  filter: blur(8px);
}

.sa-window-enter-active {
  transition: opacity 0.5s ease 0.25s, transform 0.5s cubic-bezier(0.2, 0.8, 0.2, 1) 0.25s;
}

.sa-window-enter-from {
  opacity: 0;
  transform: translateY(18px) scale(0.98);
}

.sa-forward-enter-active,
.sa-forward-leave-active,
.sa-back-enter-active,
.sa-back-leave-active {
  transition: opacity 0.22s ease, transform 0.22s ease;
}

.sa-forward-enter-from,
.sa-back-leave-to {
  opacity: 0;
  transform: translateX(28px);
}

.sa-forward-leave-to,
.sa-back-enter-from {
  opacity: 0;
  transform: translateX(-28px);
}

.sa-fade-quick-enter-active,
.sa-fade-quick-leave-active {
  transition: opacity 0.18s ease, transform 0.18s ease;
}

.sa-fade-quick-enter-from,
.sa-fade-quick-leave-to {
  opacity: 0;
  transform: translateY(4px);
}

/* 列表与选项依次浮现 */
.sa-list li,
.sa-choice,
.sa-form > * {
  animation: sa-rise 0.42s cubic-bezier(0.2, 0.8, 0.2, 1) both;
}

.sa-list li:nth-child(2), .sa-choice:nth-child(2), .sa-form > :nth-child(2) { animation-delay: 0.04s; }
.sa-list li:nth-child(3), .sa-choice:nth-child(3), .sa-form > :nth-child(3) { animation-delay: 0.08s; }
.sa-list li:nth-child(4), .sa-choice:nth-child(4), .sa-form > :nth-child(4) { animation-delay: 0.12s; }
.sa-choice:nth-child(n + 5), .sa-form > :nth-child(n + 5) { animation-delay: 0.16s; }

.sa-pane h2,
.sa-pane .sa-lead {
  animation: sa-rise 0.42s cubic-bezier(0.2, 0.8, 0.2, 1) 0.06s both;
}

.sa-note {
  animation: sa-rise 0.3s ease both;
}

.sa-list strong {
  transition: color 0.25s ease;
}

@keyframes sa-rise {
  from { opacity: 0; transform: translateY(6px); }
}

@keyframes sa-pop {
  from { opacity: 0; transform: translateY(-50%) scale(0.4); }
}

/* ---------- 无障碍：减弱动态 / 降低透明度 / 增强对比度 ---------- */
@media (prefers-reduced-motion: reduce) {
  .sa-screen *,
  .sa-screen *::before {
    transition-duration: 0.01ms !important;
    animation-duration: 0.01ms !important;
  }
}

@media (prefers-reduced-transparency: reduce) {
  .sa-window {
    background: #232428;
    backdrop-filter: none;
    -webkit-backdrop-filter: none;
  }

  .sa-screen::before {
    background: rgb(0 0 0 / 0.6);
  }

  .sa-hello__go {
    background: #3a3a3e;
    backdrop-filter: none;
    -webkit-backdrop-filter: none;
  }
}

@media (prefers-contrast: more) {
  .sa-screen {
    --sa-text-2: rgb(235 235 245 / 0.86);
    --sa-text-3: rgb(235 235 245 / 0.78);
    --sa-hair: rgb(255 255 255 / 0.32);
  }

  .sa-window {
    border-color: rgb(255 255 255 / 0.45);
  }

  .sa-input,
  .sa-grow__field {
    border-color: rgb(255 255 255 / 0.45);
  }
}

/* ---------- 手机：全屏 iOS 引导页 ---------- */
@media (max-width: 640px) {
  .sa-screen {
    padding: 0;
    place-items: stretch;
  }

  .sa-window {
    width: 100%;
    height: 100vh;
    height: 100dvh;
    border: 0;
    border-radius: 0;
    background: rgb(24 25 29 / 0.86);
  }

  .sa-window__body {
    padding: calc(28px + env(safe-area-inset-top)) 20px 4px;
  }

  .sa-pane h2 {
    font-size: 26px;
  }

  .sa-lead {
    margin-bottom: 22px;
    font-size: 15px;
  }

  .sa-list li {
    min-height: 46px;
    font-size: 15px;
  }

  .sa-list strong.is-mono {
    font-size: 13px;
  }

  /* 表单：标签在上，输入框 44pt 高、16px 字号（iOS 聚焦时不会自动放大页面） */
  .sa-row {
    grid-template-columns: minmax(0, 1fr);
    gap: 6px;
    font-size: 15px;
  }

  .sa-row > span:first-child {
    text-align: left;
  }

  .sa-row--hint {
    margin-top: -2px;
    font-size: 13px;
  }

  .sa-row--hint > span:first-child {
    display: none;
  }

  .sa-input {
    height: 44px;
    border-radius: 10px;
    padding: 0 14px;
    font-size: 16px;
  }

  .sa-password .sa-input {
    padding-right: 48px;
  }

  .sa-eye {
    top: 2px;
    right: 2px;
    width: 40px;
    height: 40px;
  }

  .sa-field-check {
    right: 14px;
  }

  .sa-choice {
    padding: 14px 16px;
  }

  .sa-choice strong {
    font-size: 15px;
  }

  .sa-choice small,
  .sa-choice small.sa-cap,
  .sa-choice small.is-mono {
    font-size: 13px;
  }

  .sa-radio {
    width: 20px;
    height: 20px;
  }

  .sa-choice.is-on .sa-radio {
    border-width: 6px;
  }

  /* 路径行：标签一行，路径框 + 「选取…」一行 */
  .sa-grow {
    min-height: 50px;
    padding: 0 10px 0 14px;
    font-size: 15px;
  }

  .sa-grow--path {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 8px;
    padding: 12px 12px 12px 14px;
  }

  .sa-grow--path .sa-grow__label {
    grid-column: 1 / -1;
  }

  .sa-grow__label {
    font-size: 15px;
  }

  .sa-grow__field,
  .sa-grow__field.is-path {
    height: 40px;
    border-radius: 9px;
    font-size: 16px;
  }

  .sa-grow__field.is-port {
    width: 96px;
  }

  .sa-mbtn {
    height: 40px;
    border-radius: 9px;
    padding: 0 14px;
    font-size: 15px;
  }

  .sa-group-title,
  .sa-group-action,
  .sa-group-foot {
    font-size: 13px;
  }

  .sa-alert {
    font-size: 14px;
  }

  /* 底栏：步骤指示一行，下面「返回 | 继续」，继续占满剩余宽度 */
  .sa-window__bar {
    grid-template-areas:
      "dots dots"
      "back next";
    grid-template-columns: auto minmax(0, 1fr);
    gap: 12px 10px;
    padding: 10px 20px calc(16px + env(safe-area-inset-bottom));
  }

  .sa-bar__side {
    grid-area: back;
  }

  .sa-bar__side--end {
    grid-area: next;
  }

  .sa-bar__side:empty {
    display: none;
  }

  .sa-bar__side:empty ~ .sa-bar__side--end {
    grid-column: 1 / -1;
  }

  .sa-dots {
    grid-area: dots;
    justify-self: center;
  }

  .sa-dots:empty {
    display: none;
  }

  .sa-btn {
    height: 50px;
    border-radius: 12px;
    font-size: 16px;
  }

  .sa-bar__side--end .sa-btn {
    width: 100%;
    font-weight: 600;
  }
}
</style>
