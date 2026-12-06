<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NButton, NInput, NModal, NStep, NSteps, useMessage } from "naive-ui";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  ExternalLink,
  HardDrive,
  Lock,
  PackagePlus,
  Rocket,
  ShieldAlert,
  ShieldCheck,
  User,
  X,
} from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import TaskProgressPanel from "@/components/TaskProgressPanel.vue";
import { useModalKeyboard } from "@/composables/useFocusTrap";
import {
  ApiError,
  apiErrorMessage,
  createDeployment,
  type CatalogApp,
  type CatalogEnvVar,
  type Compatibility,
  type DeploymentPortOverride,
  type Task,
} from "@/api/client";
import { authState } from "@/stores/auth";
import { hostState } from "@/stores/host";

const props = defineProps<{
  show: boolean;
  app: CatalogApp | null;
  /** 后端在创建自定义应用时返回的兼容性结果（应用列表可能尚未刷新）。 */
  compatibility?: Compatibility | null;
  /** 应用中心内同名自定义实例数量：Step 1 展示轻量提示并可跳到「启动台」。 */
  customInstanceCount?: number;
}>();

const emit = defineEmits<{
  "update:show": [value: boolean];
  deployed: [taskId: string];
  /** 请求跳转到「启动台」（应用中心内打开向导时使用）。 */
  viewInstances: [];
}>();

const route = useRoute();
const router = useRouter();
const message = useMessage();

const step = ref(1);
const submitting = ref(false);
const submitError = ref("");
const submitDetails = ref<string[]>([]);
const phase = ref<"form" | "running" | "success" | "failed">("form");
const taskId = ref("");
const finalTask = ref<Task | null>(null);

const form = reactive({
  name: "",
  dataRoot: "",
  storageRoot: "",
  puid: "1000",
  pgid: "1000",
  tz: "Asia/Shanghai",
  hostIp: "127.0.0.1",
  ports: {} as Record<string, string>,
  mounts: {} as Record<string, string>,
  env: {} as Record<string, string>,
  envDefaults: {} as Record<string, string>,
});

const bodyRef = ref<HTMLElement | null>(null);
const isDockerPanel = computed(
  () => (hostState.host?.install?.mode || hostState.host?.paths?.installMode) === "docker",
);

let idempotencyKey = "";

function newIdempotencyKey(): string {
  if (globalThis.crypto && typeof globalThis.crypto.randomUUID === "function") {
    return globalThis.crypto.randomUUID();
  }
  return `deploy-${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

function resetForm(app: CatalogApp) {
  step.value = 1;
  submitting.value = false;
  submitError.value = "";
  submitDetails.value = [];
  phase.value = "form";
  taskId.value = "";
  finalTask.value = null;
  idempotencyKey = newIdempotencyKey();
  form.name = app.id;
  form.dataRoot = authState.dataRoot || "";
  form.storageRoot = "";
  form.puid = "1000";
  form.pgid = "1000";
  form.tz = "Asia/Shanghai";
  form.hostIp = "127.0.0.1";
  form.ports = {};
  form.mounts = {};
  form.env = {};
  form.envDefaults = {};
  for (const [name, port] of Object.entries(app.ports ?? {})) {
    form.ports[name] = String(port.prefer || port.container);
  }
  for (const name of Object.keys(app.mounts ?? {})) {
    form.mounts[name] = "";
  }
  for (const [name, spec] of Object.entries(app.env ?? {})) {
    if (spec.secret || name === "PUID" || name === "PGID" || name === "TZ") continue;
    const def = spec.default === undefined || spec.default === null ? "" : String(spec.default);
    form.env[name] = def;
    form.envDefaults[name] = def;
  }
}

watch(
  () => [props.show, props.app?.id] as const,
  ([show]) => {
    if (show && props.app) resetForm(props.app);
    // 切换应用时把内容区滚回顶部，避免停在上一段信息中。
    bodyRef.value?.scrollTo({ top: 0 });
  },
  { immediate: true },
);

const modalRef = ref<HTMLElement | null>(null);

useModalKeyboard(modalRef, () => setShow(false));

const app = computed(() => props.app);
const isLastStep = computed(() => step.value === 5);

const compatibility = computed(() => props.compatibility ?? app.value?.compatibility ?? null);
const sourceLabel = computed(() => (app.value?.origin === "custom" ? "自定义应用" : "内置目录"));
const incompatible = computed(() => compatibility.value?.status === "incompatible");

const headerEyebrow = computed(() => {
  if (phase.value === "success") return "DEPLOY / SUCCESS";
  if (phase.value === "failed") return "DEPLOY / FAILED";
  if (phase.value === "running") return "DEPLOY / RUNNING";
  return `DEPLOY / STEP ${step.value} OF 5`;
});

const headerTitle = computed(() => {
  if (!app.value) return "部署应用";
  if (phase.value === "success") return `${app.value.name} 已提交部署`;
  if (phase.value === "failed") return `${app.value.name} 部署失败`;
  return `部署 ${app.value.name}`;
});

const headerDesc = computed(() => {
  if (phase.value === "running") return "任务已进入队列，正在通过 SSE 接收步骤与日志。";
  if (phase.value === "success") return "实例已写入启动台，可在实例详情中查看端口与挂载。";
  if (phase.value === "failed") return "任务未完成，错误码与日志已保留。";
  return "所有参数会在提交前审查；后端使用白名单渲染 compose 并写入任务队列。";
});

function setShow(value: boolean) {
  if (phase.value === "running") return;
  emit("update:show", value);
}

function closeWizard() {
  setShow(false);
}

function scrollBodyTop() {
  bodyRef.value?.scrollTo({ top: 0, behavior: "smooth" });
}

function nextStep() {
  submitError.value = "";
  step.value = Math.min(5, step.value + 1);
  scrollBodyTop();
}

function prevStep() {
  step.value = Math.max(1, step.value - 1);
  scrollBodyTop();
}

function parseNumber(value: string): number {
  const parsed = Number.parseInt(value.trim(), 10);
  return Number.isFinite(parsed) ? parsed : 0;
}

function buildPorts(): Record<string, DeploymentPortOverride> {
  const ports: Record<string, DeploymentPortOverride> = {};
  for (const [name, port] of Object.entries(app.value?.ports ?? {})) {
    const hostPort = parseNumber(form.ports[name] ?? "");
    if (hostPort > 0) ports[name] = { hostPort };
  }
  return ports;
}

function buildMounts(): Record<string, string> {
  const mounts: Record<string, string> = {};
  for (const [name, value] of Object.entries(form.mounts)) {
    const trimmed = value.trim();
    if (trimmed) mounts[name] = trimmed;
  }
  return mounts;
}

function buildEnv(): Record<string, string> | undefined {
  const env: Record<string, string> = {};
  for (const [name, spec] of editableEnvEntries.value) {
    const current = form.env[name] ?? "";
    const initial = form.envDefaults[name] ?? "";
    if (spec.required || current !== initial) {
      env[name] = current;
    }
  }
  return Object.keys(env).length > 0 ? env : undefined;
}

function errorDetails(error: unknown): string[] {
  if (!(error instanceof ApiError)) return [];
  const details = error.details;
  if (!details) return [];
  const reasons = details.reasons;
  if (Array.isArray(reasons)) {
    return reasons.map((reason) => {
      if (typeof reason === "string") return reason;
      const entry = reason as { code?: string; message?: string };
      return [entry.code, entry.message].filter(Boolean).join("：");
    });
  }
  const output: string[] = [];
  if (typeof details.blockingReason === "string") output.push(details.blockingReason);
  if (typeof details.field === "string") output.push(`字段：${details.field}`);
  return output;
}

async function submitDeployment() {
  if (!app.value || submitting.value) return;
  submitError.value = "";
  submitDetails.value = [];
  if (!authState.csrfToken) {
    submitError.value = "会话缺少 CSRF token，请重新登录后再部署。";
    return;
  }
  submitting.value = true;
  try {
    const response = await createDeployment(
      {
        appId: app.value.id,
        name: form.name.trim() || app.value.id,
        dataRoot: form.dataRoot.trim(),
        storageRoot: form.storageRoot.trim(),
        puid: parseNumber(form.puid),
        pgid: parseNumber(form.pgid),
        tz: form.tz.trim() || "Asia/Shanghai",
        hostIp: form.hostIp.trim() || "127.0.0.1",
        ports: buildPorts(),
        mounts: buildMounts(),
        env: buildEnv(),
      },
      { csrfToken: authState.csrfToken, idempotencyKey },
    );
    taskId.value = response.taskId;
    phase.value = "running";
    message.success("部署任务已创建，正在接收实时进度");
  } catch (error) {
    submitError.value = apiErrorMessage(error);
    submitDetails.value = errorDetails(error);
  } finally {
    submitting.value = false;
  }
}

function handleTaskFinished(payload: { status: string; task: Task | null }) {
  finalTask.value = payload.task;
  if (payload.status === "succeeded") {
    phase.value = "success";
    emit("deployed", taskId.value);
    message.success("部署成功，实例已写入");
  } else {
    phase.value = "failed";
  }
}

function retryDeployment() {
  idempotencyKey = newIdempotencyKey();
  phase.value = "form";
  step.value = 5;
  submitError.value = "";
  submitDetails.value = [];
  void submitDeployment();
}

async function openInstances() {
  emit("update:show", false);
  // 应用中心内复用向导时，由页面负责跳转（避免与关闭动画竞争路由）。
  if (route.name === "store") {
    emit("viewInstances");
    return;
  }
  await router.push("/apps");
}

const portEntries = computed(() => Object.entries(app.value?.ports ?? {}));
const mountEntries = computed(() => Object.entries(app.value?.mounts ?? {}));
const envEntries = computed(() => Object.entries(app.value?.env ?? {}));
const usesStorageRoot = computed(
  () =>
    mountEntries.value.some(([, mount]) => (mount.default ?? "").includes("${STORAGE}")) ||
    envEntries.value.some(([, env]) => !env.secret && String(env.default ?? "").includes("${STORAGE}")),
);
const editableEnvEntries = computed(() =>
  envEntries.value
    .filter(([name, spec]) => !spec.secret && name !== "PUID" && name !== "PGID" && name !== "TZ")
    .sort(([, a], [, b]) => Number(Boolean(b.required)) - Number(Boolean(a.required))),
);
const missingRequiredEnv = computed(() =>
  editableEnvEntries.value
    .filter(([name, spec]) => spec.required && !(form.env[name] ?? "").trim())
    .map(([name]) => name),
);
const risks = computed(() => app.value?.risks ?? []);
const usesDockerSocket = computed(() => risks.value.some((risk) => risk.id === "docker_socket"));

/** 分类中文名：与后端 /catalog/categories 的中文名保持一致，避免显示 raw "media"。 */
const categoryLabels: Record<string, string> = {
  media: "影音",
  downloads: "下载",
  network: "网络",
  storage: "存储",
  productivity: "效率",
  monitoring: "监控",
  automation: "自动化",
  home: "家庭",
  security: "安全",
  tools: "工具",
};

const categoryLabel = computed(() => {
  const value = app.value?.category ?? "";
  return categoryLabels[value] ?? value ?? "—";
});

const statusLabel = computed(() => {
  const status = compatibility.value?.status;
  if (status === "compatible") return "可部署";
  if (status === "compatible_with_warnings") return "有警告";
  if (status === "incompatible") return "不兼容";
  return "未知";
});

/** 兼容性原因（警告项 / 阻塞原因）。 */
const compatReasons = computed(() => compatibility.value?.reasons ?? []);
/** 兼容性检查摘要缺失时（例如自定义应用）不回退到 0，避免误导。 */
const compatSummary = computed(() => compatibility.value?.summary ?? null);

/** Step 1 兼容性卡片：状态文案与说明。 */
const compatNote = computed(() => {
  const status = compatibility.value?.status;
  if (status === "incompatible") {
    return compatibility.value?.blockingReason || "兼容性检查未通过";
  }
  if (!compatReasons.value.length && !risks.value.length) {
    return "后端会在创建任务前再次校验主机、路径与端口。";
  }
  if (status === "compatible_with_warnings" || compatReasons.value.length) {
    return "以下提示不影响继续部署，请确认后再进入下一步。";
  }
  return "以下风险项来自应用目录声明，请确认后再进入下一步。";
});

/** 开源项目主页：仅接受 http(s)，避免渲染伪协议链接。 */
const sourceUrl = computed(() => {
  const value = app.value?.source?.trim() ?? "";
  return /^https?:\/\//i.test(value) ? value : "";
});

function sourceHost(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, "");
  } catch {
    return url;
  }
}

function riskLevel(level: string): "danger" | "warning" | "info" {
  if (level === "danger" || level === "critical") return "danger";
  if (level === "warning") return "warning";
  return "info";
}

function riskLevelLabel(level: string): string {
  return { danger: "高风险", critical: "高风险", warning: "注意", info: "提示" }[level] ?? "提示";
}

/** 端口协议：http/https 在宿主侧实际走 tcp。 */
function hostProtocol(protocol: string): string {
  return protocol === "http" || protocol === "https" ? "tcp" : protocol;
}

function envValue(env: CatalogEnvVar): string {
  if (env.secret) return "由后端自动生成";
  const value = env.default;
  if (value === undefined || value === null || value === "") return "—";
  return String(value);
}

const portProtocol = (protocol: string) => (protocol === "http" ? "tcp" : protocol);
</script>

<template>
  <NModal :show="show" :mask-closable="false" :auto-focus="false" @update:show="setShow">
    <div v-if="app" ref="modalRef" class="wizard-modal" role="dialog" aria-modal="true" :aria-label="headerTitle">
      <header class="wizard-head">
        <div class="wizard-head__copy">
          <span class="wizard-head__eyebrow">{{ headerEyebrow }}</span>
          <span class="wizard-head__title">{{ headerTitle }}</span>
          <span class="wizard-head__desc">{{ headerDesc }}</span>
        </div>
        <button class="wizard-close" type="button" aria-label="关闭部署向导" :disabled="phase === 'running'" @click="closeWizard">
          <X :size="16" />
        </button>
      </header>

      <div ref="bodyRef" class="wizard-body">
        <template v-if="phase === 'form'">
          <div class="wizard-steps">
            <NSteps :current="step" size="small">
              <NStep title="确认" description="应用与兼容性" />
              <NStep title="存储" description="数据与媒体目录" />
              <NStep title="网络" description="绑定与端口" />
              <NStep title="身份" description="PUID / PGID / TZ" />
              <NStep title="审查" description="提交部署任务" />
            </NSteps>
          </div>

          <div v-if="step === 1" key="step-1" class="wizard-step-panel wizard-step-panel--confirm">
            <div class="wizard-app">
              <span class="wizard-app__icon"><AppIcon :id="app.id" :size="52" :alt="app.name" /></span>
              <div class="wizard-app__copy">
                <span class="wizard-app__name">{{ app.name }}</span>
                <span class="wizard-app__meta">
                  v{{ app.version }} · {{ categoryLabel }} · {{ app.license || sourceLabel }}
                  <template v-if="sourceUrl">
                    ·
                    <a class="wizard-app__link" :href="sourceUrl" target="_blank" rel="noopener noreferrer" @click.stop>
                      开源项目 {{ sourceHost(sourceUrl) }}<ExternalLink :size="10" />
                    </a>
                  </template>
                </span>
                <span v-if="app.description" class="wizard-app__desc">{{ app.description }}</span>
              </div>
              <span class="status-pill" :class="{
                'status-pill--success': compatibility?.status === 'compatible',
                'status-pill--warning': compatibility?.status === 'compatible_with_warnings',
                'status-pill--danger': compatibility?.status === 'incompatible',
              }"><i />{{ statusLabel }}</span>
            </div>

            <div class="wizard-fact-grid">
              <div class="wizard-fact"><span>版本</span><strong>v{{ app.version }}</strong></div>
              <div class="wizard-fact"><span>分类</span><strong>{{ categoryLabel }}</strong></div>
              <div class="wizard-fact"><span>架构</span><strong>{{ app.arch.join(" / ") || "—" }}</strong></div>
              <div class="wizard-fact"><span>内存建议</span><strong>{{ app.minMemoryMb }} MB</strong></div>
              <div class="wizard-fact"><span>来源</span><strong>{{ sourceLabel }}</strong></div>
              <div class="wizard-fact"><span>Compose 模板</span><strong>{{ app.compose || "内置" }}</strong></div>
            </div>

            <div class="wizard-compat" :class="`is-${compatibility?.status ?? 'unknown'}`">
              <div class="wizard-compat__head">
                <ShieldAlert v-if="compatibility?.status === 'incompatible' || risks.length" :size="15" />
                <ShieldCheck v-else :size="15" />
                <strong>{{ incompatible ? "当前主机不满足部署条件" : compatibility?.status === "compatible_with_warnings" ? "可部署，但存在需要注意的项" : "兼容性检查通过" }}</strong>
                <span v-if="compatSummary" class="wizard-compat__summary">
                  {{ compatSummary.passed }} 通过 · {{ compatSummary.warnings }} 警告 · {{ compatSummary.failed }} 失败
                </span>
              </div>
              <p class="wizard-compat__note">
                {{ compatNote }}<template v-if="incompatible">，提交会被后端以 409 E_APP_INCOMPATIBLE 拒绝。</template>
              </p>
              <ul v-if="compatReasons.length" class="wizard-compat__list">
                <li v-for="reason in compatReasons" :key="reason.code">
                  <code>{{ reason.code }}</code>
                  <span>{{ reason.message }}</span>
                </li>
              </ul>
            </div>

            <div v-if="risks.length" class="wizard-risks">
              <div class="wizard-risks__title"><ShieldAlert :size="13" /> 风险提示</div>
              <ul class="wizard-risks__list">
                <li v-for="risk in risks" :key="risk.id" :class="`is-${riskLevel(risk.level)}`">
                  <span class="wizard-risks__badge">{{ riskLevelLabel(risk.level) }}</span>
                  <span>{{ risk.message }}</span>
                </li>
              </ul>
            </div>

            <div v-if="portEntries.length" class="wizard-inspector">
              <div class="wizard-inspector__title">端口</div>
              <div class="wizard-inspector__list">
                <div v-for="[name, port] in portEntries" :key="name" class="wizard-inspector__row">
                  <strong>{{ name }}</strong>
                  <span class="wizard-inspector__flow">
                    <code>{{ port.prefer }}/{{ hostProtocol(port.protocol) }}</code>
                    <ArrowRight :size="11" />
                    <code>{{ port.container }}/{{ hostProtocol(port.protocol) }}</code>
                  </span>
                </div>
              </div>
            </div>

            <div v-if="mountEntries.length" class="wizard-inspector">
              <div class="wizard-inspector__title">挂载</div>
              <div class="wizard-inspector__list">
                <div v-for="[name, mount] in mountEntries" :key="name" class="wizard-inspector__row wizard-inspector__row--stack">
                  <strong>{{ name }}</strong>
                  <code>{{ mount.target }}</code>
                  <span>{{ mount.mode }} · {{ mount.default || "无默认路径" }}</span>
                </div>
              </div>
            </div>

            <div v-if="envEntries.length" class="wizard-inspector">
              <div class="wizard-inspector__title">环境变量</div>
              <div class="wizard-inspector__list">
                <div v-for="[name, env] in envEntries" :key="name" class="wizard-inspector__row">
                  <code>{{ name }}</code>
                  <span class="wizard-inspector__value">{{ envValue(env) }}</span>
                </div>
              </div>
            </div>

            <div v-if="props.customInstanceCount" class="wizard-custom-note">
              <PackagePlus :size="15" />
              <div>
                <strong>已有 {{ props.customInstanceCount }} 个同名自定义实例</strong>
                <p>同名自定义 Docker 应用已直接部署在系统中，可在桌面与「启动台」中管理。</p>
              </div>
              <button class="wizard-custom-note__link" type="button" @click="openInstances">
                查看 <ArrowRight :size="11" />
              </button>
            </div>

            <p class="wizard-compose-note">
              <Lock :size="12" />
              内置应用由面板白名单渲染 <code>compose.yaml</code> 后部署：端口、挂载、环境变量与风险项均来自
              <code>app.yaml</code> 声明。
            </p>
          </div>

          <div v-else-if="step === 2" key="step-2" class="wizard-step-panel">
            <div class="wizard-section-title">
              <div>
                <h3>持久化目录</h3>
                <p>留空时使用初始化时保存的管理器默认目录。</p>
              </div>
            </div>
            <div class="wizard-fields">
              <label class="field">
                <span class="field__label">应用数据根目录 dataRoot</span>
                <span class="field__desc">实例配置与 appdata 的宿主绝对路径</span>
                <NInput v-model:value="form.dataRoot" class="mono-input" placeholder="留空使用初始化时设置的数据目录" />
              </label>
              <label class="field">
                <span class="field__label">存储根目录 storageRoot</span>
                <span class="field__desc">
                  {{
                    usesStorageRoot
                      ? "该应用包含共享数据挂载；留空将默认存放在应用数据目录的 storage 子目录下，也可指定独立宿主目录"
                      : "媒体、下载等共享目录的宿主绝对路径；可留空"
                  }}
                </span>
                <NInput v-model:value="form.storageRoot" class="mono-input" placeholder="留空使用默认目录，或填写如 /mnt/media" />
              </label>
            </div>
            <div class="wizard-note wizard-note--plain">
              <HardDrive :size="16" />
              <div v-if="isDockerPanel">
                <strong>将直接部署到宿主机 Docker（同级容器）</strong>
                <p>面板通过宿主机 Docker 引擎创建应用容器，所有路径均对应宿主机真实路径；默认应用数据目录可直接读写与备份，其他宿主机目录也可直接挂载给应用。</p>
              </div>
              <div v-else>
                <strong>路径由后端 HostFS 校验</strong>
                <p>必须为绝对路径；系统目录、管理器内部目录与符号链接逃逸会被拒绝，默认应用数据目录可直接使用。</p>
              </div>
            </div>
          </div>

          <div v-else-if="step === 3" key="step-3" class="wizard-step-panel">
            <div class="wizard-section-title">
              <div>
                <h3>网络与端口</h3>
                <p>默认只绑定本机 127.0.0.1；端口冲突会由后端检测。</p>
              </div>
            </div>
            <label class="field">
              <span class="field__label">绑定地址 hostIp</span>
              <span class="field__desc">127.0.0.1（仅本机）或局域网地址</span>
              <NInput v-model:value="form.hostIp" class="mono-input" placeholder="127.0.0.1" />
            </label>
            <div class="wizard-port-list">
              <div v-for="[name, port] in portEntries" :key="name" class="wizard-port-row">
                <div>
                  <strong>{{ name }}</strong>
                  <span>容器 {{ port.container }}/{{ portProtocol(port.protocol) }} · 建议 {{ port.prefer }}</span>
                </div>
                <NInput v-model:value="form.ports[name]" inputmode="numeric" placeholder="宿主端口" />
              </div>
            </div>
          </div>

          <div v-else-if="step === 4" key="step-4" class="wizard-step-panel">
            <div class="wizard-section-title">
              <div>
                <h3>运行身份与环境变量</h3>
                <p>PUID/PGID 用于让容器写入与宿主用户一致的目录；应用配置变量可在此调整。</p>
              </div>
            </div>
            <div class="wizard-fields wizard-fields--3">
              <label class="field">
                <span class="field__label">PUID</span>
                <NInput v-model:value="form.puid" inputmode="numeric" />
              </label>
              <label class="field">
                <span class="field__label">PGID</span>
                <NInput v-model:value="form.pgid" inputmode="numeric" />
              </label>
              <label class="field">
                <span class="field__label">时区 TZ</span>
                <NInput v-model:value="form.tz" placeholder="Asia/Shanghai" />
              </label>
            </div>
            <div v-if="editableEnvEntries.length" class="wizard-env-list">
              <div
                v-for="[name, spec] in editableEnvEntries"
                :key="name"
                class="wizard-env-row"
                :class="{ 'is-missing': spec.required && !(form.env[name] ?? '').trim() }"
              >
                <div>
                  <strong>
                    {{ name }}
                    <span v-if="spec.required" class="wizard-required-badge">必填</span>
                  </strong>
                  <span v-if="spec.description">{{ spec.description }}</span>
                  <span v-else-if="spec.type">{{ spec.type }}</span>
                </div>
                <NInput
                  v-model:value="form.env[name]"
                  class="mono-input"
                  :type="spec.type === 'password' ? 'password' : 'text'"
                  :placeholder="spec.required ? '必填项' : '留空使用默认'"
                />
              </div>
            </div>
            <div class="wizard-note wizard-note--plain">
              <User :size="16" />
              <div>
                <strong>{{ usesDockerSocket ? "该应用已声明 Docker socket 风险" : "不会获得 Docker socket 权限" }}</strong>
                <p>{{ usesDockerSocket ? "仅此应用按模板声明挂载宿主 Docker socket，请确认你信任该镜像。" : "应用以普通容器运行，挂载路径由 deployment 渲染器限制为白名单。" }}</p>
              </div>
            </div>
          </div>

          <div v-else key="step-5" class="wizard-step-panel">
            <div class="wizard-section-title">
              <div>
                <h3>执行前审查</h3>
                <p>提交后后端创建异步任务，前端通过 SSE 展示步骤与日志。</p>
              </div>
              <span class="status-pill" :class="incompatible ? 'status-pill--danger' : 'status-pill--info'">
                <i />{{ incompatible ? "预计被拒绝" : "待执行" }}
              </span>
            </div>
            <div class="review-grid">
              <div class="review-item"><span>应用</span><strong>{{ app.name }} v{{ app.version }}</strong></div>
              <div class="review-item"><span>实例名称</span><strong>{{ form.name || app.id }}</strong></div>
              <div class="review-item"><span>数据目录</span><strong>{{ form.dataRoot || "使用默认" }}</strong></div>
              <div class="review-item">
                <span>存储目录</span>
                <strong>{{ form.storageRoot || (usesStorageRoot ? "默认（应用数据目录/storage）" : "未指定") }}</strong>
              </div>
              <div class="review-item"><span>身份</span><strong>{{ form.puid }}:{{ form.pgid }} · {{ form.tz }}</strong></div>
              <div class="review-item"><span>端口</span><strong>{{ Object.entries(buildPorts()).map(([key, value]) => `${key}:${value.hostPort}`).join(" · ") || "自动" }}</strong></div>
            </div>
            <div v-if="mountEntries.length" class="wizard-mount-list">
              <div v-for="[name, mount] in mountEntries" :key="name" class="wizard-mount-row">
                <div>
                  <strong>{{ name }}</strong>
                  <span>{{ mount.target }} · {{ mount.mode }}<template v-if="mount.create"> · 自动创建</template></span>
                </div>
                <NInput v-model:value="form.mounts[name]" class="mono-input" :placeholder="mount.default || '使用模板默认路径'" />
              </div>
            </div>
            <div v-if="app.risks.length" class="risk-list">
              <span v-for="risk in app.risks" :key="risk.id" class="risk-tag">{{ risk.message }}</span>
            </div>
            <div v-if="submitError" class="wizard-alert wizard-alert--danger">
              <ShieldAlert :size="16" />
              <div>
                <strong>{{ submitError }}</strong>
                <p v-for="detail in submitDetails" :key="detail">{{ detail }}</p>
              </div>
            </div>
          </div>
        </template>

        <template v-else-if="phase === 'running'">
          <TaskProgressPanel :task-id="taskId" :title="`部署 ${app.name}`" @finished="handleTaskFinished" />
        </template>

        <template v-else-if="phase === 'success'">
          <div class="deploy-success">
            <div class="success-seal"><Check :size="24" /></div>
            <div class="success-copy">
              <h3>{{ app.name }} 部署任务已成功</h3>
              <p>实例已写入“启动台”。可在实例详情查看端口、挂载与后续启停操作。</p>
            </div>
            <div class="success-facts">
              <div class="success-fact"><span>任务 ID</span><strong>{{ taskId }}</strong></div>
              <div class="success-fact"><span>实例名称</span><strong>{{ form.name || app.id }}</strong></div>
              <div class="success-fact"><span>数据目录</span><strong>{{ form.dataRoot || "默认" }}</strong></div>
            </div>
          </div>
        </template>

        <template v-else>
          <TaskProgressPanel v-if="taskId" :task-id="taskId" :title="`部署 ${app.name}`" @finished="handleTaskFinished" />
        </template>
      </div>

      <footer class="wizard-foot">
        <template v-if="phase === 'form'">
          <div class="wizard-foot__note">
            <Lock :size="14" />
            <span v-if="step === 1 && incompatible">当前主机不兼容，无法进入下一步</span>
            <span v-else-if="step === 4 && missingRequiredEnv.length">请填写必填环境变量：{{ missingRequiredEnv.join("、") }}</span>
            <span v-else>提交后任务由后端执行，失败会保留日志</span>
          </div>
          <div class="wizard-foot__actions">
            <NButton v-if="step > 1" @click="prevStep">
              <template #icon><ArrowLeft :size="14" /></template>
              上一步
            </NButton>
            <NButton
              v-if="!isLastStep"
              type="primary"
              :disabled="(step === 1 && incompatible) || (step === 4 && missingRequiredEnv.length > 0)"
              @click="nextStep"
            >
              下一步
              <template #icon><ArrowRight :size="14" /></template>
            </NButton>
            <NButton v-else type="primary" :loading="submitting" :disabled="missingRequiredEnv.length > 0" @click="submitDeployment">
              <template #icon><Rocket :size="14" /></template>
              确认提交部署
            </NButton>
          </div>
        </template>
        <template v-else-if="phase === 'running'">
          <div class="wizard-foot__note"><Lock :size="14" /> 正在接收 /tasks/:id/events 实时事件，请保持页面打开</div>
        </template>
        <template v-else-if="phase === 'success'">
          <div class="wizard-foot__note"><Check :size="14" /> 任务 {{ taskId }}</div>
          <div class="wizard-foot__actions">
            <NButton @click="closeWizard">关闭</NButton>
            <NButton type="primary" @click="openInstances">
              查看启动台
              <template #icon><ArrowRight :size="14" /></template>
            </NButton>
          </div>
        </template>
        <template v-else>
          <div class="wizard-foot__note"><ShieldAlert :size="14" /> 失败任务可在“启动台”里查看实例记录与日志</div>
          <div class="wizard-foot__actions">
            <NButton @click="closeWizard">关闭</NButton>
            <NButton type="primary" @click="retryDeployment">重新尝试</NButton>
          </div>
        </template>
      </footer>
    </div>
  </NModal>
</template>