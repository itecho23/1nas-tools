<script setup lang="ts">
/**
 * CustomAppModal —— 应用中心里的「新增自定义 Docker 应用（直接部署到系统）」。
 *
 * 产品心智（CasaOS / NAS OS）：应用中心只陈列内置 Docker 应用；用户在这里用
 * 镜像表单或 Docker Compose YAML 描述自己的容器，提交后**直接部署到系统**：
 * 后端生成合规 compose 模板 → 统一部署任务（pull / prepare / apply / health）
 * → 成功后作为实例出现在桌面与「启动台」，不会写入应用中心目录。
 *
 * 视觉沿用应用中心的 Apple 毛玻璃弹窗、分段控件、同心圆角与明暗双主题；
 * 键盘交互复用 useModalKeyboard（焦点进入弹窗、Tab 循环、Esc 关闭）。
 */
import { computed, reactive, ref, watch } from "vue";
import { NButton, NModal, useMessage } from "naive-ui";
import {
  AlertTriangle,
  Check,
  Container,
  FileCode2,
  Image as ImageIcon,
  KeyRound,
  Layers,
  Lock,
  Network,
  Plus,
  Rocket,
  ShieldAlert,
  Trash2,
  User,
  X,
} from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import TaskProgressPanel from "@/components/TaskProgressPanel.vue";
import { useModalKeyboard } from "@/composables/useFocusTrap";
import {
  ApiError,
  apiErrorMessage,
  createCustomDeployment,
  type CustomDeploymentRequest,
  type CustomEnvRow,
  type CustomHealthField,
  type CustomMountRow,
  type CustomPortRow,
  type CustomRiskRow,
  type CustomPortProtocol,
  type Task,
} from "@/api/client";
import { authState } from "@/stores/auth";
import { hostState } from "@/stores/host";

const props = defineProps<{
  show: boolean;
  /** 预填的部署参数（来自设置 / 上次部署）。 */
  defaults?: { dataRoot?: string; storageRoot?: string; puid?: number; pgid?: number; tz?: string; hostIp?: string };
  /** 由应用中心快捷入口打开时，直接聚焦镜像输入框。 */
  initialMode?: "form" | "compose";
}>();

const isDockerPanel = computed(
  () => (hostState.host?.install?.mode || hostState.host?.paths?.installMode) === "docker",
);

const emit = defineEmits<{
  "update:show": [value: boolean];
  /** 部署任务完成（成功或失败）。succeeded 时 instanceId 指向新实例。 */
  deployed: [payload: { status: string; instanceId: string; task: Task | null }];
}>();

const message = useMessage();

const ICON_PALETTE = ["#2f6fed", "#5b7cfa", "#8b5cf6", "#c060a1", "#e2574c", "#e8862e", "#2f9e6e", "#0f9fa8", "#596174"];

const CATEGORY_OPTIONS = [
  { id: "media", name: "影音" },
  { id: "downloads", name: "下载" },
  { id: "network", name: "网络" },
  { id: "storage", name: "存储" },
  { id: "productivity", name: "效率" },
  { id: "monitoring", name: "监控" },
  { id: "automation", name: "自动化" },
  { id: "home", name: "家庭" },
  { id: "security", name: "安全" },
  { id: "tools", name: "工具" },
];

type Mode = "form" | "compose";
type Phase = "form" | "running" | "success" | "failed";

const mode = ref<Mode>("form");
const phase = ref<Phase>("form");
const submitting = ref(false);
const submitError = ref("");
const submitDetails = ref<string[]>([]);
const taskId = ref("");
const instanceId = ref("");
const finalTask = ref<Task | null>(null);

let idempotencyKey = "";

function newIdempotencyKey(): string {
  if (globalThis.crypto && typeof globalThis.crypto.randomUUID === "function") {
    return globalThis.crypto.randomUUID();
  }
  return `custom-${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

function blankPort(index = 0): CustomPortRow {
  return {
    name: index === 0 ? "web" : `port-${index + 1}`,
    container: index === 0 ? 80 : 0,
    host: index === 0 ? 8080 : 0,
    protocol: "http",
    bind: "lan",
    show: index === 0,
  };
}

function blankMount(): CustomMountRow {
  return { name: "", target: "", default: "", mode: "rw", required: true, type: "bind" };
}

function blankEnv(): CustomEnvRow {
  return { key: "", default: "", type: "string", secret: false, required: false };
}

const form = reactive({
  name: "",
  version: "",
  category: "tools",
  description: "",
  tagsText: "",
  image: "",
  restart: "unless-stopped" as "unless-stopped" | "always" | "on-failure" | "no",
  arch: ["amd64", "arm64"] as string[],
  minMemoryMb: 128,
  iconColor: ICON_PALETTE[0],
  ports: [blankPort(0)] as CustomPortRow[],
  mounts: [] as CustomMountRow[],
  envs: [] as CustomEnvRow[],
  healthEnabled: false,
  health: { type: "http", port: "web", path: "/", timeout: "120s" } as CustomHealthField,
  risks: [] as CustomRiskRow[],
  composeText: "",
});

const deploy = reactive({
  name: "",
  dataRoot: props.defaults?.dataRoot ?? "",
  storageRoot: props.defaults?.storageRoot ?? "",
  puid: String(props.defaults?.puid && props.defaults.puid > 0 ? props.defaults.puid : 1000),
  pgid: String(props.defaults?.pgid && props.defaults.pgid > 0 ? props.defaults.pgid : 1000),
  tz: props.defaults?.tz ?? "Asia/Shanghai",
  hostIp: props.defaults?.hostIp ?? "127.0.0.1",
  allowAnyBind: false,
  mounts: {} as Record<string, string>,
});

const nameTouched = ref(false);

/** 实例名称默认取「应用名称的小写横线形式」，用户可改。 */
function defaultInstanceName(): string {
  const base = (form.name.trim() || imageRepository.value || "custom-app")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 40);
  return base || "custom-app";
}

const imageRepository = computed(() => {
  const raw = mode.value === "compose" ? composeImage.value : form.image.trim();
  const withoutTag = raw.split("@")[0];
  const lastSlash = withoutTag.lastIndexOf("/");
  const colon = withoutTag.lastIndexOf(":");
  const repo = colon > lastSlash ? withoutTag.slice(0, colon) : withoutTag;
  return repo.split("/").filter(Boolean).pop() ?? "";
});

const composeImage = computed(() => /^\s*image:\s*(\S+)/m.exec(form.composeText)?.[1] ?? "");

function versionFromImage(image: string): string {
  const match = /^[^\s@]+:([A-Za-z0-9][A-Za-z0-9._-]*)$/.exec(image.trim());
  return match && match[1] !== "latest" ? match[1] : "";
}

const previewName = computed(() => form.name.trim() || "自定义应用");

watch(
  () => [form.name, mode.value, form.image, composeImage.value] as const,
  () => {
    if (!nameTouched.value) deploy.name = defaultInstanceName();
  },
);

function resetForm() {
  mode.value = props.initialMode === "compose" ? "compose" : "form";
  phase.value = "form";
  submitting.value = false;
  submitError.value = "";
  submitDetails.value = [];
  taskId.value = "";
  instanceId.value = "";
  finalTask.value = null;
  idempotencyKey = newIdempotencyKey();
  nameTouched.value = false;
  form.name = "";
  form.version = "";
  form.category = "tools";
  form.description = "";
  form.tagsText = "";
  form.image = "";
  form.restart = "unless-stopped";
  form.arch = ["amd64", "arm64"];
  form.minMemoryMb = 128;
  form.iconColor = ICON_PALETTE[0];
  form.ports = [blankPort(0)];
  form.mounts = [];
  form.envs = [];
  form.healthEnabled = false;
  form.health = { type: "http", port: "web", path: "/", timeout: "120s" };
  form.risks = [];
  form.composeText = "";
  deploy.name = "";
  deploy.dataRoot = props.defaults?.dataRoot ?? "";
  deploy.storageRoot = props.defaults?.storageRoot ?? "";
  deploy.puid = String(props.defaults?.puid && props.defaults.puid > 0 ? props.defaults.puid : 1000);
  deploy.pgid = String(props.defaults?.pgid && props.defaults.pgid > 0 ? props.defaults.pgid : 1000);
  deploy.tz = props.defaults?.tz ?? "Asia/Shanghai";
  deploy.hostIp = props.defaults?.hostIp ?? "127.0.0.1";
  deploy.allowAnyBind = false;
  deploy.mounts = {};
}

watch(
  () => props.show,
  (show) => {
    if (show) resetForm();
  },
  { immediate: true },
);

const modalRef = ref<HTMLElement | null>(null);

useModalKeyboard(modalRef, () => setShow(false));

const busy = computed(() => submitting.value || phase.value === "running");

const title = computed(() => {
  if (phase.value === "running") return "正在部署到系统";
  if (phase.value === "success") return "自定义应用已部署";
  if (phase.value === "failed") return "自定义应用部署失败";
  return "新增自定义 Docker 应用";
});

const eyebrow = computed(() => {
  if (phase.value === "running") return "CUSTOM DEPLOY / RUNNING";
  if (phase.value === "success") return "CUSTOM DEPLOY / SUCCESS";
  if (phase.value === "failed") return "CUSTOM DEPLOY / FAILED";
  return "CUSTOM DEPLOY / DIRECT";
});

const portNames = computed(() => form.ports.map((row) => row.name).filter(Boolean));

const riskCatalog: { id: CustomRiskRow["id"]; label: string; hint: string }[] = [
  { id: "host_network", label: "host 网络", hint: "容器直接使用宿主机端口" },
  { id: "cap_add", label: "额外 Capabilities", hint: "提升容器权限" },
  { id: "docker_socket", label: "Docker socket", hint: "读写宿主机 Docker" },
  { id: "devices", label: "直通设备", hint: "访问宿主机硬件" },
  { id: "privileged", label: "特权模式", hint: "等同宿主机 root" },
];

function toggleRisk(id: CustomRiskRow["id"]) {
  const index = form.risks.findIndex((risk) => risk.id === id);
  if (index >= 0) {
    form.risks.splice(index, 1);
    return;
  }
  if (id === "host_network") {
    for (const row of form.ports) {
      if (row.container > 0) row.host = row.container;
      row.bind = "any";
    }
    deploy.allowAnyBind = true;
  }
  form.risks.push({
    id,
    level: id === "docker_socket" || id === "privileged" ? "danger" : "warning",
    message: "",
  });
}

function hasRisk(id: CustomRiskRow["id"]) {
  return form.risks.some((risk) => risk.id === id);
}

function addPort() {
  form.ports.push(blankPort(form.ports.length));
}

function removePort(index: number) {
  form.ports.splice(index, 1);
  if (!form.ports.length) form.ports.push(blankPort(0));
}

function addMount() {
  form.mounts.push(blankMount());
}

function removeMount(index: number) {
  form.mounts.splice(index, 1);
}

function addEnv() {
  form.envs.push(blankEnv());
}

function removeEnv(index: number) {
  form.envs.splice(index, 1);
}

function toggleSecret(row: CustomEnvRow) {
  row.secret = !row.secret;
  if (row.secret) {
    row.type = "password";
    row.default = "";
  } else if (row.type === "password") {
    row.type = "string";
  }
}

function toggleArch(arch: string) {
  const index = form.arch.indexOf(arch);
  if (index >= 0) {
    if (form.arch.length === 1) return;
    form.arch.splice(index, 1);
    return;
  }
  form.arch.push(arch);
}

const exampleCompose = `# 直接粘贴 Docker Compose：面板会统一下发端口绑定、容器名、管理标签并生成合规模板。
services:
  it-tools:
    image: corentinth/it-tools:2024.10.22
    restart: unless-stopped
    ports:
      - "8082:80"
    environment:
      - TZ=Asia/Shanghai
    volumes:
      - \${APPDATA}/it-tools:/data
`;

function fillExampleCompose() {
  form.composeText = exampleCompose;
  if (!form.name) form.name = "IT Tools";
  if (!form.description) form.description = "开发者在线工具箱（示例 Compose，可按需修改）";
  if (!form.version) form.version = "2024.10.22";
}

function parseTags(): string[] {
  return form.tagsText
    .split(/[,，\s]+/)
    .map((tag) => tag.trim())
    .filter(Boolean)
    .slice(0, 8);
}

/** 提交前的前端预检，错误信息与后端保持一致的字段口径。 */
function validate(): string | null {
  if (!form.name.trim()) return "请填写应用名称";
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/.test(deploy.name.trim())) {
    return "实例名称只能包含字母、数字、点、横线和下划线，并以字母或数字开头";
  }
  if (!form.category) return "请选择分类";
  if (!deploy.dataRoot.trim()) return "请填写数据根目录（宿主绝对路径）";
  if (mode.value === "form") {
    if (!form.image.trim()) return "请填写 Docker 镜像，例如 nginx:1.27-alpine";
    if (!form.ports.length) return "至少需要一个端口映射";
    for (const [index, row] of form.ports.entries()) {
      if (!row.name.trim()) return `第 ${index + 1} 行端口缺少名称`;
      if (!row.container) return `第 ${index + 1} 行端口缺少容器端口`;
      if (!row.host) return `第 ${index + 1} 行端口缺少宿主端口`;
    }
    for (const [index, row] of form.mounts.entries()) {
      if (!row.target.trim()) return `第 ${index + 1} 行挂载缺少容器路径`;
      if (row.type === "bind" && row.default && !row.default.startsWith("/") && !row.default.startsWith("${")) {
        return `第 ${index + 1} 行挂载的宿主路径必须以 / 或 \${APPDATA} 开头`;
      }
    }
    for (const [index, row] of form.envs.entries()) {
      if (row.key && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(row.key)) {
        return `第 ${index + 1} 个环境变量名不合法`;
      }
    }
    if (form.healthEnabled && form.health.port && !portNames.value.includes(form.health.port)) {
      return "健康检查引用了未声明的端口";
    }
  } else if (!form.composeText.trim()) {
    return "请在 Compose YAML 中粘贴配置";
  }
  return null;
}

function buildRequest(): CustomDeploymentRequest {
  const base = {
    mode: mode.value,
    name: form.name.trim(),
    category: form.category,
    description: form.description.trim(),
    tags: parseTags(),
    arch: form.arch,
    minMemoryMb: Number(form.minMemoryMb) || 0,
    version: form.version.trim(),
    iconColor: form.iconColor,
  };
  const deploymentBase = {
    name: deploy.name.trim(),
    dataRoot: deploy.dataRoot.trim(),
    storageRoot: deploy.storageRoot.trim(),
    puid: Number(deploy.puid) || 0,
    pgid: Number(deploy.pgid) || 0,
    tz: deploy.tz.trim() || "Asia/Shanghai",
    hostIp: deploy.hostIp.trim() || "127.0.0.1",
    allowAnyBind: deploy.allowAnyBind,
    mounts: Object.fromEntries(
      Object.entries(deploy.mounts).filter(([, value]) => value.trim()).map(([key, value]) => [key, value.trim()]),
    ),
  };
  if (mode.value === "compose") {
    return { app: { ...base, composeText: form.composeText }, ...deploymentBase };
  }
  const health: CustomHealthField = form.healthEnabled
    ? {
        type: form.health.type === "tcp" ? "tcp" : "http",
        port: form.health.port || portNames.value[0] || "web",
        path: form.health.path || "/",
        timeout: form.health.timeout || "120s",
      }
    : { type: "none", port: "", path: "", timeout: "" };
  return {
    app: {
      ...base,
      image: form.image.trim(),
      restart: form.restart,
      ports: form.ports.map((row) => ({
        name: row.name.trim().toLowerCase(),
        container: Number(row.container) || 0,
        host: Number(row.host) || 0,
        protocol: row.protocol,
        bind: row.bind,
        show: row.show,
      })),
      mounts: form.mounts.map((row) => ({
        name: row.name.trim().toLowerCase(),
        target: row.target.trim(),
        default: row.default.trim(),
        mode: row.mode,
        required: row.required,
        type: row.type,
      })),
      envs: form.envs
        .filter((row) => row.key.trim())
        .map((row) => ({
          key: row.key.trim(),
          default: row.default,
          type: row.secret ? ("password" as const) : row.type,
          secret: row.secret,
          required: row.required,
        })),
      risks: form.risks.map((risk) => ({ ...risk, message: risk.message.trim() })),
      health,
    },
    ...deploymentBase,
  };
}

function friendlyDetails(error: unknown): string[] {
  if (!(error instanceof ApiError)) return [];
  const details = error.details;
  const output: string[] = [];
  if (details) {
    if (typeof details.field === "string") output.push(`字段：${details.field}`);
    if (typeof details.port === "number") output.push(`端口：${String(details.port)}`);
    if (typeof details.path === "string") output.push(`路径：${String(details.path)}`);
  }
  return output;
}

async function submitDeployment() {
  if (busy.value) return;
  submitError.value = "";
  submitDetails.value = [];
  const invalid = validate();
  if (invalid) {
    submitError.value = invalid;
    return;
  }
  if (!authState.csrfToken) {
    submitError.value = "会话缺少 CSRF token，请重新登录后再部署。";
    return;
  }
  submitting.value = true;
  try {
    const response = await createCustomDeployment(buildRequest(), {
      csrfToken: authState.csrfToken,
      idempotencyKey,
    });
    taskId.value = response.taskId;
    instanceId.value = response.instanceId ?? "";
    phase.value = "running";
    message.success("部署任务已创建，正在拉取镜像并启动容器");
  } catch (error) {
    submitError.value = apiErrorMessage(error);
    submitDetails.value = friendlyDetails(error);
    // 幂等键只对同一次提交有效：失败后重试需要新的键。
    idempotencyKey = newIdempotencyKey();
  } finally {
    submitting.value = false;
  }
}

function handleTaskFinished(payload: { status: string; task: Task | null }) {
  finalTask.value = payload.task;
  if (payload.status === "succeeded") {
    phase.value = "success";
    message.success("部署成功，已加入系统应用");
  } else {
    phase.value = "failed";
  }
  emit("deployed", { status: payload.status, instanceId: instanceId.value, task: payload.task });
}

function retry() {
  phase.value = "form";
  submitError.value = "";
  submitDetails.value = [];
  idempotencyKey = newIdempotencyKey();
  void submitDeployment();
}

function setShow(value: boolean) {
  if (phase.value === "running") return;
  emit("update:show", value);
}

const restartOptions: { value: "unless-stopped" | "always" | "on-failure" | "no"; label: string }[] = [
  { value: "unless-stopped", label: "unless-stopped（推荐）" },
  { value: "always", label: "always" },
  { value: "on-failure", label: "on-failure" },
  { value: "no", label: "no" },
];

/** 父组件可读取最近一次部署的实例 ID 与阶段。 */
defineExpose({ instanceId, phase });
</script>

<template>
  <NModal :show="show" :mask-closable="false" :auto-focus="false" transform-origin="center" @update:show="setShow">
    <div v-if="show" ref="modalRef" class="wizard-modal cm-modal" role="dialog" aria-modal="true" :aria-label="title">
      <header class="wizard-head cm-head">
        <div class="cm-head__app">
          <span class="cm-head__icon">
            <AppIcon :id="deploy.name || 'custom-app'" :size="46" :alt="previewName" :catalog="false" :color="form.iconColor" />
          </span>
          <div class="wizard-head__copy">
            <span class="wizard-head__eyebrow">{{ eyebrow }}</span>
            <span class="wizard-head__title">{{ title }}</span>
            <span class="wizard-head__desc">
              通过镜像表单或 Docker Compose 直接部署到本机系统；成功后出现在桌面与「启动台」。
            </span>
          </div>
        </div>
        <button class="wizard-close" type="button" aria-label="关闭自定义应用弹窗" :disabled="phase === 'running'" @click="setShow(false)">
          <X :size="16" />
        </button>
      </header>

      <template v-if="phase === 'form'">
        <div class="cm-segmented" role="tablist" aria-label="创建方式">
          <span class="cm-segmented__thumb" :class="{ 'is-compose': mode === 'compose' }" aria-hidden="true" />
          <button
            class="cm-segmented__btn"
            :class="{ 'is-active': mode === 'form' }"
            type="button"
            role="tab"
            :aria-selected="mode === 'form'"
            @click="mode = 'form'"
          >
            <ImageIcon :size="14" />
            镜像配置
          </button>
          <button
            class="cm-segmented__btn"
            :class="{ 'is-active': mode === 'compose' }"
            type="button"
            role="tab"
            :aria-selected="mode === 'compose'"
            @click="mode = 'compose'"
          >
            <FileCode2 :size="14" />
            Compose YAML
          </button>
        </div>

        <div class="wizard-body cm-body">
          <section class="cm-block">
            <div class="cm-block__title">
              <Layers :size="14" />
              <strong>应用信息</strong>
            </div>
            <div class="cm-grid cm-grid--2">
              <label class="field">
                <span class="field__label">应用名称</span>
                <input v-model="form.name" class="cm-input" placeholder="例如：我的 Nginx" maxlength="48" />
              </label>
              <label class="field">
                <span class="field__label">分类</span>
                <select v-model="form.category" class="cm-input cm-select">
                  <option v-for="item in CATEGORY_OPTIONS" :key="item.id" :value="item.id">{{ item.name }}</option>
                </select>
              </label>
              <label class="field">
                <span class="field__label">版本</span>
                <input v-model="form.version" class="cm-input cm-input--mono" :placeholder="versionFromImage(form.image) || 'latest'" maxlength="64" />
              </label>
              <label class="field">
                <span class="field__label">最低内存（MB）</span>
                <input v-model.number="form.minMemoryMb" class="cm-input" type="number" min="0" max="65536" />
              </label>
            </div>
            <label class="field">
              <span class="field__label">简介</span>
              <textarea
                v-model="form.description"
                class="cm-input cm-textarea"
                rows="2"
                maxlength="200"
                placeholder="一句话说明这个应用的用途，会显示在桌面与「启动台」中"
              />
            </label>
            <div class="cm-grid cm-grid--2">
              <label class="field">
                <span class="field__label">标签</span>
                <input v-model="form.tagsText" class="cm-input" placeholder="用逗号分隔，例如：web, proxy" />
              </label>
              <div class="field">
                <span class="field__label">支持架构</span>
                <div class="cm-chips" role="group" aria-label="支持架构">
                  <button
                    v-for="arch in ['amd64', 'arm64', 'arm']"
                    :key="arch"
                    class="cm-chip"
                    :class="{ 'is-on': form.arch.includes(arch) }"
                    type="button"
                    :aria-pressed="form.arch.includes(arch)"
                    @click="toggleArch(arch)"
                  >
                    {{ arch }}
                  </button>
                </div>
              </div>
            </div>
            <div class="field">
              <span class="field__label">图标配色</span>
              <div class="cm-swatches" role="group" aria-label="图标配色">
                <button
                  v-for="color in ICON_PALETTE"
                  :key="color"
                  class="cm-swatch"
                  :class="{ 'is-on': form.iconColor === color }"
                  type="button"
                  :style="{ '--swatch': color }"
                  :aria-label="`图标配色 ${color}`"
                  :aria-pressed="form.iconColor === color"
                  @click="form.iconColor = color"
                >
                  <Check v-if="form.iconColor === color" :size="11" />
                </button>
              </div>
            </div>
          </section>

          <template v-if="mode === 'form'">
            <section class="cm-block">
              <div class="cm-block__title">
                <Container :size="14" />
                <strong>Docker 镜像</strong>
              </div>
              <div class="cm-grid cm-grid--image">
                <label class="field">
                  <span class="field__label">镜像引用</span>
                  <input
                    v-model="form.image"
                    class="cm-input cm-input--mono"
                    placeholder="nginx:1.27-alpine"
                    spellcheck="false"
                    autocomplete="off"
                  />
                  <span class="field__desc">仅支持预构建镜像 name[:tag] 或 name@sha256:…，不支持 build。</span>
                </label>
                <label class="field">
                  <span class="field__label">重启策略</span>
                  <select v-model="form.restart" class="cm-input cm-select">
                    <option v-for="item in restartOptions" :key="item.value" :value="item.value">{{ item.label }}</option>
                  </select>
                </label>
              </div>
            </section>

            <section class="cm-block">
              <div class="cm-block__title">
                <Layers :size="14" />
                <strong>端口映射</strong>
                <button class="cm-add" type="button" @click="addPort"><Plus :size="13" /> 添加端口</button>
              </div>
              <div class="cm-rows">
                <div class="cm-rows__head cm-rows__head--port">
                  <span>名称</span><span>容器端口</span><span>宿主端口</span><span>协议</span><span>绑定</span><span>展示</span><span />
                </div>
                <div v-for="(row, index) in form.ports" :key="`port-${index}`" class="cm-row cm-rows__row--port">
                  <input v-model="row.name" class="cm-input cm-input--cell" placeholder="web" />
                  <input v-model.number="row.container" class="cm-input cm-input--cell" type="number" min="1" max="65535" placeholder="80" />
                  <input v-model.number="row.host" class="cm-input cm-input--cell" type="number" min="1" max="65535" placeholder="8080" />
                  <select v-model="row.protocol" class="cm-input cm-input--cell cm-select">
                    <option value="http">HTTP</option>
                    <option value="https">HTTPS</option>
                    <option value="tcp">TCP</option>
                    <option value="udp">UDP</option>
                  </select>
                  <select v-model="row.bind" class="cm-input cm-input--cell cm-select">
                    <option value="lan">局域网</option>
                    <option value="any">所有网卡</option>
                  </select>
                  <button
                    class="cm-toggle"
                    type="button"
                    :class="{ 'is-on': row.show }"
                    :aria-pressed="row.show"
                    :aria-label="`端口 ${row.name || index + 1} 是否展示入口`"
                    @click="row.show = !row.show"
                  >
                    <Check :size="12" />
                  </button>
                  <button class="cm-row__remove" type="button" aria-label="删除该端口" @click="removePort(index)">
                    <Trash2 :size="13" />
                  </button>
                </div>
              </div>
              <p v-if="hasRisk('host_network')" class="cm-tip cm-tip--warn">
                <AlertTriangle :size="13" /> host 网络模式下容器直接占用宿主端口，宿主端口建议与容器端口一致。
              </p>
            </section>

            <section class="cm-block">
              <div class="cm-block__title">
                <Layers :size="14" />
                <strong>目录挂载</strong>
                <button class="cm-add" type="button" @click="addMount"><Plus :size="13" /> 添加挂载</button>
              </div>
              <div v-if="!form.mounts.length" class="cm-empty">无需持久化数据的轻量容器可以不添加挂载。</div>
              <div v-else class="cm-rows">
                <div class="cm-rows__head cm-rows__head--mount">
                  <span>名称</span><span>容器路径</span><span>宿主路径</span><span>模式</span><span />
                </div>
                <div v-for="(row, index) in form.mounts" :key="`mount-${index}`" class="cm-row cm-rows__row--mount">
                  <input v-model="row.name" class="cm-input cm-input--cell" placeholder="config" />
                  <input v-model="row.target" class="cm-input cm-input--cell cm-input--mono" placeholder="/config" />
                  <input
                    v-model="row.default"
                    class="cm-input cm-input--cell cm-input--mono"
                    :disabled="row.type === 'volume'"
                    placeholder="${APPDATA}/自定义"
                  />
                  <select v-model="row.mode" class="cm-input cm-input--cell cm-select" :aria-label="`挂载 ${row.name || index + 1} 模式`">
                    <option value="rw">读写</option>
                    <option value="ro">只读</option>
                  </select>
                  <button class="cm-row__remove" type="button" aria-label="删除该挂载" @click="removeMount(index)">
                    <Trash2 :size="13" />
                  </button>
                </div>
              </div>
              <p class="cm-tip">宿主路径留空时默认使用 <code>${APPDATA}/&lt;实例名&gt;/&lt;挂载名&gt;</code>，可在下方部署参数中改选。</p>
            </section>

            <section class="cm-block">
              <div class="cm-block__title">
                <KeyRound :size="14" />
                <strong>环境变量</strong>
                <button class="cm-add" type="button" @click="addEnv"><Plus :size="13" /> 添加变量</button>
              </div>
              <div v-if="!form.envs.length" class="cm-empty">时区 TZ 会自动注入；敏感值可勾选「密钥」由后端随机生成。</div>
              <div v-else class="cm-rows">
                <div class="cm-rows__head cm-rows__head--env">
                  <span>变量名</span><span>默认值</span><span>类型</span><span>密钥</span><span />
                </div>
                <div v-for="(row, index) in form.envs" :key="`env-${index}`" class="cm-row cm-rows__row--env">
                  <input v-model="row.key" class="cm-input cm-input--cell cm-input--mono" placeholder="SERVER_NAME" />
                  <input
                    v-model="row.default"
                    class="cm-input cm-input--cell"
                    :disabled="row.secret"
                    :placeholder="row.secret ? '部署时自动生成' : '默认值（可留空）'"
                  />
                  <select v-model="row.type" class="cm-input cm-input--cell cm-select" :disabled="row.secret">
                    <option value="string">文本</option>
                    <option value="int">整数</option>
                    <option value="bool">布尔</option>
                    <option value="password">密码</option>
                  </select>
                  <button
                    class="cm-toggle"
                    type="button"
                    :class="{ 'is-on': row.secret, 'is-danger': row.secret }"
                    :aria-pressed="row.secret"
                    :aria-label="`变量 ${row.key || index + 1} 是否为密钥`"
                    @click="toggleSecret(row)"
                  >
                    <Lock v-if="row.secret" :size="12" />
                    <KeyRound v-else :size="12" />
                  </button>
                  <button class="cm-row__remove" type="button" aria-label="删除该环境变量" @click="removeEnv(index)">
                    <Trash2 :size="13" />
                  </button>
                </div>
              </div>
            </section>

            <section class="cm-block">
              <div class="cm-block__title">
                <ShieldAlert :size="14" />
                <strong>风险声明与健康检查</strong>
              </div>
              <div class="cm-chips cm-chips--wrap">
                <button
                  v-for="risk in riskCatalog"
                  :key="risk.id"
                  class="cm-chip cm-chip--risk"
                  :class="{ 'is-on': hasRisk(risk.id), 'is-danger': risk.id === 'docker_socket' || risk.id === 'privileged' }"
                  type="button"
                  :aria-pressed="hasRisk(risk.id)"
                  :title="risk.hint"
                  @click="toggleRisk(risk.id)"
                >
                  {{ risk.label }}
                </button>
              </div>
              <div class="cm-health">
                <button
                  class="cm-toggle cm-toggle--wide"
                  type="button"
                  :class="{ 'is-on': form.healthEnabled }"
                  :aria-pressed="form.healthEnabled"
                  @click="form.healthEnabled = !form.healthEnabled"
                >
                  <Check :size="12" />
                  启用 HTTP / TCP 健康检查
                </button>
                <div v-if="form.healthEnabled" class="cm-grid cm-grid--health">
                  <label class="field">
                    <span class="field__label">类型</span>
                    <select v-model="form.health.type" class="cm-input cm-select">
                      <option value="http">HTTP</option>
                      <option value="tcp">TCP</option>
                    </select>
                  </label>
                  <label class="field">
                    <span class="field__label">端口</span>
                    <select v-model="form.health.port" class="cm-input cm-select">
                      <option v-for="name in portNames" :key="name" :value="name">{{ name }}</option>
                    </select>
                  </label>
                  <label v-if="form.health.type === 'http'" class="field">
                    <span class="field__label">路径</span>
                    <input v-model="form.health.path" class="cm-input cm-input--mono" placeholder="/" />
                  </label>
                  <label class="field">
                    <span class="field__label">超时</span>
                    <input v-model="form.health.timeout" class="cm-input cm-input--mono" placeholder="120s" />
                  </label>
                </div>
              </div>
            </section>
          </template>

          <template v-else>
            <section class="cm-block">
              <div class="cm-block__title">
                <FileCode2 :size="14" />
                <strong>Docker Compose YAML</strong>
                <button class="cm-add" type="button" @click="fillExampleCompose"><Plus :size="13" /> 填入示例</button>
              </div>
              <textarea
                v-model="form.composeText"
                class="cm-code"
                rows="16"
                spellcheck="false"
                autocomplete="off"
                placeholder="services:&#10;  my-app:&#10;    image: nginx:1.27-alpine&#10;    ports:&#10;      - &quot;8080:80&quot;"
              />
              <ul class="cm-tips">
                <li>只支持单容器应用；容器名称、端口绑定 IP 与管理标签由面板在部署时统一下发。</li>
                <li>卷请使用宿主绝对路径或 <code>${APPDATA}/…</code>；系统目录、<code>./</code> 相对路径与命名卷会被拒绝。</li>
                <li>粘贴后后端会解析镜像 / 端口 / 挂载 / 环境变量，并执行完整的试渲染校验后再部署。</li>
              </ul>
            </section>
          </template>

          <section class="cm-block">
            <div class="cm-block__title">
              <Network :size="14" />
              <strong>部署参数</strong>
            </div>
            <div class="cm-grid cm-grid--3">
              <label class="field">
                <span class="field__label">实例名称</span>
                <input
                  v-model="deploy.name"
                  class="cm-input cm-input--mono"
                  placeholder="my-nginx"
                  maxlength="64"
                  @input="nameTouched = true"
                />
                <span class="field__desc">显示在桌面与「启动台」中，需全局唯一。</span>
              </label>
              <label class="field">
                <span class="field__label">数据根目录</span>
                <input v-model="deploy.dataRoot" class="cm-input cm-input--mono" placeholder="/volume1/app-panel" />
                <span class="field__desc">默认挂载与数据目录的宿主根路径。</span>
              </label>
              <label class="field">
                <span class="field__label">存储根目录（可选）</span>
                <input v-model="deploy.storageRoot" class="cm-input cm-input--mono" placeholder="/volume1/media" />
              </label>
              <label class="field">
                <span class="field__label"><User :size="11" /> PUID</span>
                <input v-model="deploy.puid" class="cm-input" inputmode="numeric" />
              </label>
              <label class="field">
                <span class="field__label"><User :size="11" /> PGID</span>
                <input v-model="deploy.pgid" class="cm-input" inputmode="numeric" />
              </label>
              <label class="field">
                <span class="field__label">时区 TZ</span>
                <input v-model="deploy.tz" class="cm-input" placeholder="Asia/Shanghai" />
              </label>
            </div>
            <div class="cm-grid cm-grid--2">
              <label class="field">
                <span class="field__label">绑定地址</span>
                <input v-model="deploy.hostIp" class="cm-input cm-input--mono" placeholder="127.0.0.1" />
              </label>
              <div class="field">
                <span class="field__label">端口暴露范围</span>
                <button
                  class="cm-toggle cm-toggle--wide"
                  type="button"
                  :class="{ 'is-on': deploy.allowAnyBind, 'is-danger': deploy.allowAnyBind }"
                  :aria-pressed="deploy.allowAnyBind"
                  @click="deploy.allowAnyBind = !deploy.allowAnyBind"
                >
                  <Check :size="12" />
                  {{ deploy.allowAnyBind ? "允许绑定 0.0.0.0（暴露到所有网卡）" : "仅绑定指定地址（默认更安全）" }}
                </button>
              </div>
            </div>
            <p class="cm-tip">
              <Lock :size="12" />
              <template v-if="isDockerPanel">
                当前面板运行在 Docker 中，应用会通过宿主机 Docker 引擎部署为宿主机同级容器；填写的挂载路径均对应宿主机真实路径。
              </template>
              <template v-else>
                容器以普通权限运行，端口与挂载由后端统一分配与校验；PUID/PGID 用于让容器写入与宿主用户一致的目录。
              </template>
            </p>
          </section>

          <div v-if="submitError" class="cm-alert" role="alert">
            <ShieldAlert :size="16" />
            <div>
              <strong>{{ submitError }}</strong>
              <p v-for="detail in submitDetails" :key="detail">{{ detail }}</p>
            </div>
          </div>
        </div>

        <footer class="wizard-foot cm-foot">
          <div class="wizard-foot__note">
            <Container :size="13" />
            {{ isDockerPanel ? "通过宿主机 Docker 引擎直接部署为宿主机同级容器，成功后可在桌面与「启动台」管理" : "全部为 Docker Compose 部署，成功后可在桌面与「启动台」管理" }}
          </div>
          <div class="wizard-foot__actions">
            <NButton @click="setShow(false)">取消</NButton>
            <NButton type="primary" :loading="submitting" :disabled="submitting" @click="submitDeployment">
              立即部署到系统
              <template #icon><Rocket :size="14" /></template>
            </NButton>
          </div>
        </footer>
      </template>

      <template v-else>
        <div class="wizard-body cm-body">
          <div v-if="phase === 'success'" class="deploy-success">
            <div class="success-seal"><Check :size="24" /></div>
            <div class="success-copy">
              <h3>{{ previewName }} 已部署到系统</h3>
              <p>实例「{{ deploy.name }}」已在桌面与「启动台」中可用，可直接打开 Web 入口或进行启停 / 重启 / 卸载管理。</p>
            </div>
            <div class="success-facts">
              <div class="success-fact"><span>实例</span><strong>{{ deploy.name }}</strong></div>
              <div class="success-fact"><span>状态</span><strong>运行中</strong></div>
              <div class="success-fact"><span>任务</span><strong>{{ taskId }}</strong></div>
            </div>
          </div>
          <TaskProgressPanel
            v-else
            :task-id="taskId"
            :title="`部署 ${previewName}`"
            @finished="handleTaskFinished"
          />
        </div>
        <footer class="wizard-foot cm-foot">
          <template v-if="phase === 'running'">
            <div class="wizard-foot__note"><Lock :size="13" /> 正在实时接收 /tasks/:id/events，请保持窗口打开</div>
          </template>
          <template v-else-if="phase === 'success'">
            <div class="wizard-foot__note"><Check :size="13" /> 任务 {{ taskId }}</div>
            <div class="wizard-foot__actions">
              <NButton @click="setShow(false)">关闭</NButton>
            </div>
          </template>
          <template v-else>
            <div class="wizard-foot__note"><ShieldAlert :size="13" /> 失败任务可在「启动台」查看实例记录与日志</div>
            <div class="wizard-foot__actions">
              <NButton @click="setShow(false)">关闭</NButton>
              <NButton type="primary" @click="retry">重新尝试</NButton>
            </div>
          </template>
        </footer>
      </template>
    </div>
  </NModal>
</template>
