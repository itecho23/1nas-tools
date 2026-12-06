/**
 * 1NAS-TOOLS API client.
 *
 * Base URL resolution:
 *  1. VITE_API_BASE when provided (build time) — always wins.
 *  2. Otherwise same origin /api/v1: the panel serves the bundle itself, and the
 *     Vite dev server proxies /api to VITE_PANEL_PROXY (default http://127.0.0.1:19081).
 *
 * Every request uses credentials: "include" so the HttpOnly panel_session cookie travels.
 */
export const DEFAULT_API_BASE = "/api/v1";

function resolveApiBase(): string {
  const configured = (import.meta.env.VITE_API_BASE || "").trim();
  if (configured) return configured.replace(/\/+$/, "");
  return DEFAULT_API_BASE;
}

export const API_BASE = resolveApiBase();

export interface ApiErrorBody {
  code?: string;
  message?: string;
  details?: Record<string, unknown>;
}

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details?: Record<string, unknown>;

  constructor(status: number, code: string, message: string, details?: Record<string, unknown>) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export interface RequestOptions {
  method?: "GET" | "POST" | "PATCH" | "DELETE" | "PUT";
  body?: unknown;
  csrfToken?: string | null;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

export async function apiRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json", ...(options.headers || {}) };
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  if (options.csrfToken) headers["X-CSRF-Token"] = options.csrfToken;

  let response: Response;
  try {
    response = await fetch(`${API_BASE}${path}`, {
      method: options.method || "GET",
      headers,
      credentials: "include",
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
      signal: options.signal,
    });
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") throw error;
    throw new ApiError(0, "E_NETWORK", "无法连接 1NAS-TOOLS 管理器，请确认服务已启动");
  }

  if (response.status === 204) return undefined as T;

  const text = await response.text();
  let payload: unknown = null;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      payload = text;
    }
  }

  if (!response.ok) {
    const envelope = (payload as { error?: ApiErrorBody } | null)?.error;
    throw new ApiError(
      response.status,
      envelope?.code || `E_HTTP_${response.status}`,
      envelope?.message || `请求失败（HTTP ${response.status}）`,
      envelope?.details,
    );
  }

  return payload as T;
}

export function apiErrorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.code === "E_RATE_LIMITED") {
      const retry = error.details?.retryAfterSeconds;
      return typeof retry === "number" ? `登录尝试过于频繁，请在 ${retry} 秒后重试` : error.message;
    }
    return error.message;
  }
  if (error instanceof Error) return error.message;
  return "发生未知错误";
}

// ---------- API payload types ----------

export interface SetupStatus {
  initialized: boolean;
  setupRequired: boolean;
  version: string;
  dataRoot?: string;
}

/** GET /api/v1/setup/environment：设置助理在选择存储位置前读取的设备信息（仅未初始化时可用）。 */
export interface SetupStorageVolume {
  path: string;
  source?: string;
  fstype: string;
  totalBytes: number;
  freeBytes: number;
  writable: boolean;
  preferred: boolean;
  suggestedDataRoot: string;
  suggestedBackupDir: string;
  usable: boolean;
  reason?: string;
}

export interface SetupEnvironment {
  mode: "docker" | "native" | string;
  platform: { id: string; name: string; osName?: string; osVersion?: string; arch: string };
  docker: { available: boolean; version?: string; error?: string };
  default: { dataRoot: string; backupDir: string; totalBytes: number; freeBytes: number; volume?: string };
  volumes: SetupStorageVolume[];
  /** "default" 或推荐存储卷的 path */
  recommended: string;
  /** 访问端口；Docker 部署不可在此修改 */
  port: { current: number; editable: boolean; reason?: string };
}

export function fetchSetupEnvironment(): Promise<SetupEnvironment> {
  return apiRequest<SetupEnvironment>("/setup/environment");
}

/** GET /api/v1/setup/browse：列出宿主目录下的子目录（只读，仅未初始化时可用）。 */
export interface SetupBrowse {
  path: string;
  parent?: string;
  writable: boolean;
  entries: { name: string; path: string }[];
  truncated?: boolean;
}

export interface SetupPortCheck {
  port: number;
  available: boolean;
  reason?: string;
}

export function checkSetupPort(port: number, signal?: AbortSignal): Promise<SetupPortCheck> {
  return apiRequest<SetupPortCheck>(`/setup/port-check?port=${port}`, { signal });
}

/** GET /api/v1/host/browse：登录后浏览宿主目录（挂载目录选择器用）。 */
export function browseHostDir(path: string, signal?: AbortSignal): Promise<SetupBrowse> {
  return apiRequest<SetupBrowse>(`/host/browse?path=${encodeURIComponent(path)}`, { signal });
}

export function browseSetupDir(path: string, signal?: AbortSignal): Promise<SetupBrowse> {
  return apiRequest<SetupBrowse>(`/setup/browse?path=${encodeURIComponent(path)}`, { signal });
}

export interface User {
  id: number;
  username: string;
}

export interface AuthPayload {
  user: User;
  csrfToken: string;
  expiresAt: string;
}

export interface SetupRequest {
  username: string;
  password: string;
  dataRoot: string;
  backupDir: string;
  /** 0 表示不修改 */
  port?: number;
}

export interface SetupResponse {
  initialized: boolean;
  user: User;
  dataRoot: string;
  backupDir: string;
  port: number;
  portChanged: boolean;
}

export interface PlatformInfo {
  id: string;
  name: string;
  tier: number;
  osName?: string;
  osVersion?: string;
  kernel?: string;
  arch: string;
  detectedBy: string;
}

export interface DockerStatus {
  available: boolean;
  version?: string;
  apiVersion?: string;
  storageDriver?: string;
  rootDir?: string;
  containersRunning: number;
  containersStopped: number;
  containersAbnormal?: number;
  error?: string;
}

export interface CPUInfo {
  available: boolean;
  usedPercent: number;
  cores?: number;
}

export interface LoadAvgInfo {
  available: boolean;
  load1: number;
  load5: number;
  load15: number;
}

export interface ThermalInfo {
  available: boolean;
  temperatureC: number;
  source?: string;
}

export interface NetworkInfo {
  available: boolean;
  interface?: string;
  /** Primary non-loopback IPv4 of the host uplink; absent when unknown. */
  ip?: string;
  status?: string;
  rxBytes: number;
  txBytes: number;
  rxBytesPerSec: number;
  txBytesPerSec: number;
}

export interface MemoryInfo {
  totalBytes: number;
  availableBytes: number;
}

export interface MountInfo {
  source: string;
  target: string;
  fstype: string;
  options?: string;
}

export interface DiskInfo {
  path: string;
  fstype?: string;
  totalBytes: number;
  freeBytes: number;
  usedPercent: number;
}

export interface PortInfo {
  protocol: string;
  address: string;
  port: number;
  state: string;
}

export interface HostWarning {
  code: string;
  message: string;
}

export interface HostPortBinding {
  hostIp: string;
  hostPort: string;
}

export interface HostSelfMount {
  type: string;
  source: string;
  destination: string;
  rw: boolean;
}

/** 面板自身容器的识别结果；不可用时 ok=false 且 reason 说明原因。 */
export interface HostInstallSelf {
  ok: boolean;
  id?: string;
  name?: string;
  image?: string;
  imageId?: string;
  composeProject?: string;
  composeWorkingDir?: string;
  composeConfigFiles?: string;
  composeService?: string;
  restartPolicy?: string;
  networks?: string[];
  mounts?: HostSelfMount[];
  portBindings?: Record<string, HostPortBinding[]>;
  reason?: string;
}

export type HostInstallLayout = "same-path" | "legacy" | "unknown";

/** 部署方式变更后，一条记录的路径在当前宿主机上已不存在。 */
export interface HostModeChangeInstance {
  id: string;
  name: string;
  paths: string[];
}

/** panel.db 记录的部署方式与本次启动检测到的不一致时的提示。 */
export interface HostModeChangeInfo {
  previous: "docker" | "native" | string;
  current: "docker" | "native" | string;
  missingInstances?: HostModeChangeInstance[];
}

/** 部署方式与数据目录布局；legacy 时 legacyNotice 给出迁移步骤。 */
export interface HostInstallInfo {
  mode: "docker" | "native" | string;
  modeSource: string;
  self: HostInstallSelf;
  layout: HostInstallLayout | string;
  legacyNotice?: string;
  modeChange?: HostModeChangeInfo;
}

/** 「关于本机」展示的宿主机路径，均为 Host_Path。 */
export interface HostPaths {
  installMode: "docker" | "native" | string;
  dataDir: string;
  installDir?: string;
  configDir?: string;
  composeDir: string;
  backupDir: string;
}

export interface HostCapabilities {
  platform: PlatformInfo;
  docker: DockerStatus;
  cpu?: CPUInfo;
  memory: MemoryInfo;
  network?: NetworkInfo;
  uptimeSeconds?: number;
  load?: LoadAvgInfo;
  thermal?: ThermalInfo;
  mounts: MountInfo[];
  disks: DiskInfo[];
  ports: PortInfo[];
  warnings: HostWarning[];
  generatedAt: string;
  install: HostInstallInfo;
  paths: HostPaths;
}

export interface InstancePort {
  instanceId: string;
  name: string;
  hostPort: number;
  containerPort: number;
  protocol: string;
  bindIp?: string;
}

export interface InstanceMount {
  instanceId: string;
  role: string;
  hostPath?: string;
  target: string;
  mode: string;
}

/** 自定义部署实例的元信息（持久化在实例 compose 目录的 custom.json）。 */
export interface InstanceCustomMeta {
  source: "custom";
  appId: string;
  name: string;
  image?: string;
  mode: "form" | "compose";
  iconColor?: string;
  createdAt: string;
  definition?: string;
}

/** 应用实例来源：内置应用、自定义部署应用、或宿主机无感发现的外部 Docker 容器。 */
export type InstanceSource = "builtin" | "custom" | "external";

export interface InstanceCapabilities {
  startStop: boolean;
  logs: boolean;
  editConfig: boolean;
  update: boolean;
  backup: boolean;
  remove: boolean;
}

export interface ExternalContainerRef {
  id: string;
  name: string;
  service: string;
  image: string;
  state: string;
  status: string;
}

export interface InstanceExternalMeta {
  kind: "compose" | "container";
  groupKey: string;
  defaultName: string;
  image: string;
  containerCount: number;
  containers: ExternalContainerRef[];
  composeProject?: string;
  composeWorkingDir?: string;
  composeFiles?: string[];
  webUrl?: string;
  iconColor?: string;
  showDesktopMode: number;
  showOnDesktop: boolean;
  hidden: boolean;
}

export interface ExternalEnvItem {
  key: string;
  value: string;
  masked?: boolean;
  container?: string;
}

export interface ExternalContainerInspect {
  id: string;
  name: string;
  service: string;
  image: string;
  state: string;
  status: string;
  networkMode?: string;
  restartPolicy?: string;
}

export interface ExternalInstancePatch {
  displayName?: string;
  webUrl?: string;
  iconColor?: string;
  showDesktop?: number;
  hidden?: boolean;
}

export interface InstanceDetail {
  id: string;
  appId: string;
  templateVersion: string;
  name: string;
  suiteId?: string;
  status: string;
  composeDir?: string;
  createdAt: string;
  ports: InstancePort[];
  mounts: InstanceMount[];
  secretKeys: string[];
  /** builtin（内置应用）、custom（自定义部署）或 external（无感发现的本机外部 Docker）。 */
  source?: InstanceSource;
  custom?: InstanceCustomMeta;
  external?: InstanceExternalMeta;
  capabilities?: InstanceCapabilities;
  /** 实例图标地址（外部容器命中内置目录时返回目录图标，未命中为空走字母徽章）。 */
  iconUrl?: string;
}

export interface InstanceListResponse {
  instances: InstanceDetail[];
  count: number;
  hiddenExternalCount?: number;
}

export type DoctorStatus = "pass" | "warn" | "fail";

export interface DoctorCheck {
  id: string;
  category: string;
  title: string;
  status: DoctorStatus;
  message: string;
  remediation?: string;
  evidence?: Record<string, unknown>;
  durationMs?: number;
}

export interface DoctorReport {
  status: DoctorStatus;
  checkedAt: string;
  durationMs: number;
  summary: { status: DoctorStatus; passed: number; warnings: number; failed: number };
  checks: DoctorCheck[];
}
// ---------- Catalog ----------

export interface CatalogPort {
  container: number;
  prefer: number;
  protocol: string;
  bind: string;
  show: boolean;
  fixed?: boolean;
}

export interface CatalogMount {
  target: string;
  type: string;
  default?: string;
  mode: string;
  required: boolean;
  create?: boolean;
  hardlinkGroup?: string;
}

export interface CatalogEnvVar {
  type: string;
  default?: unknown;
  required?: boolean;
  secret?: boolean;
  generator?: string;
  description?: string;
}

export interface CatalogRisk {
  id: string;
  level: string;
  message: string;
}

export interface CatalogHealth {
  type: string;
  port?: string;
  path?: string;
  timeout?: string;
}

export interface CatalogBackup {
  paths: string[];
}

export interface CompatibilitySummary {
  passed: number;
  warnings: number;
  failed: number;
  skipped: number;
}

export interface CompatibilityReason {
  code: string;
  message: string;
}

export interface CompatibilityCheck {
  id: string;
  category: string;
  title: string;
  status: string;
  code?: string;
  message: string;
  evidence?: Record<string, unknown>;
  remediation?: string;
}

export interface Compatibility {
  status: "compatible" | "compatible_with_warnings" | "incompatible";
  summary: CompatibilitySummary;
  blockingReason?: string;
  reasons: CompatibilityReason[];
  checks: CompatibilityCheck[];
  checkedAt: string;
}

/** 应用来源：内置目录应用，或从应用中心直接部署到系统的自定义 Docker 应用。 */
export type CatalogOrigin = "builtin" | "custom";

export interface CatalogApp {
  id: string;
  name: string;
  version: string;
  category: string;
  description: string;
  tags: string[];
  /** 产品主页（内置应用）。 */
  source?: string;
  /** 包来源：应用中心目录中的内置应用恒为 "builtin"。 */
  origin?: CatalogOrigin;
  license?: string;
  icon: string;
  arch: string[];
  minMemoryMb: number;
  requires: {
    dockerApi?: string;
    mounts?: string[];
    platforms?: string[];
    devices?: string[];
  };
  ports: Record<string, CatalogPort>;
  mounts: Record<string, CatalogMount>;
  env: Record<string, CatalogEnvVar>;
  risks: CatalogRisk[];
  health: CatalogHealth;
  backup: CatalogBackup;
  compose: string;
  compatibility: Compatibility;
}

export interface CatalogSignature {
  status: string;
  verified: boolean;
  keyId?: string;
  algorithm?: string;
  signedAt?: string;
  message?: string;
}

/** 目录诊断：内置应用目录为空或加载失败时，后端会说明原因与探测过的路径。 */
export interface CatalogDiagnostics {
  dir?: string;
  searchPaths?: string[];
  error?: string;
}

export interface CatalogListResponse {
  catalogVersion: string;
  signature: CatalogSignature;
  generatedAt: string;
  count: number;
  diagnostics: CatalogDiagnostics;
  apps: CatalogApp[];
}

export interface CatalogCategory {
  id: string;
  name: string;
  count: number;
}

export interface CatalogAppDetailResponse extends CatalogApp {
  catalogVersion: string;
  signature: CatalogSignature;
}

// ---------- Custom Docker apps（直接部署到系统） ----------

export type CustomPortProtocol = "tcp" | "udp" | "http" | "https";

export interface CustomPortRow {
  name: string;
  container: number;
  host: number;
  protocol: CustomPortProtocol;
  bind: "lan" | "any";
  show: boolean;
}

export interface CustomMountRow {
  name: string;
  target: string;
  default: string;
  mode: "rw" | "ro";
  required: boolean;
  type: "bind" | "volume";
}

export interface CustomEnvRow {
  key: string;
  default: string;
  type: "string" | "int" | "bool" | "password";
  secret: boolean;
  required: boolean;
}

export interface CustomRiskRow {
  id: "host_network" | "cap_add" | "docker_socket" | "devices" | "privileged";
  level: string;
  message: string;
}

export interface CustomHealthField {
  type: "none" | "http" | "tcp";
  port: string;
  path: string;
  timeout: string;
}

/**
 * 自定义 Docker 应用定义。mode=form 时由后端根据结构化字段生成 app.yaml 与
 * compose 模板；mode=compose 时解析 composeText。内容不会进入应用中心目录。
 */
export interface CustomAppSpec {
  mode: "form" | "compose";
  id?: string;
  name: string;
  version?: string;
  category: string;
  description?: string;
  tags?: string[];
  arch?: string[];
  minMemoryMb?: number;
  image?: string;
  restart?: "unless-stopped" | "always" | "on-failure" | "no";
  ports?: CustomPortRow[];
  mounts?: CustomMountRow[];
  envs?: CustomEnvRow[];
  risks?: CustomRiskRow[];
  health?: CustomHealthField;
  iconColor?: string;
  iconSvg?: string;
  composeText?: string;
}

/** POST /api/v1/deployments/custom：应用定义 + 部署参数。 */
export interface CustomDeploymentRequest {
  app: CustomAppSpec;
  name: string;
  dataRoot?: string;
  storageRoot?: string;
  puid?: number;
  pgid?: number;
  tz?: string;
  hostIp?: string;
  allowAnyBind?: boolean;
  ports?: Record<string, DeploymentPortOverride>;
  mounts?: Record<string, string>;
  env?: Record<string, string>;
}

// ---------- Deployment & tasks ----------

export interface DeploymentPortOverride {
  hostPort: number;
  bindIp?: string;
}

export interface DeploymentRequest {
  appId: string;
  name?: string;
  dataRoot: string;
  storageRoot: string;
  puid: number;
  pgid: number;
  tz: string;
  hostIp: string;
  allowAnyBind?: boolean;
  ports?: Record<string, DeploymentPortOverride>;
  mounts?: Record<string, string>;
  env?: Record<string, string>;
}

export interface DeploymentResponse {
  taskId: string;
  status: string;
  /** 自定义部署时立即返回预分配的实例 ID。 */
  instanceId?: string;
  idempotent?: boolean;
  warnings?: CompatibilityReason[];
}

export type TaskStatus = "queued" | "running" | "succeeded" | "failed" | "canceled" | "interrupted";

export interface TaskStep {
  step: string;
  state: string;
  startedAt?: string;
  finishedAt?: string;
  detail?: string;
}

export interface TaskLog {
  seq: number;
  ts: string;
  level: string;
  line: string;
}

export interface Task {
  id: string;
  type: string;
  targetType?: string;
  targetId?: string;
  status: TaskStatus;
  step?: string;
  progress: number;
  errorCode?: string;
  errorMessage?: string;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  steps?: TaskStep[];
}

export interface TaskDetail extends Task {
  logs: TaskLog[];
}

export interface TaskActionResponse {
  taskId: string;
  status: string;
}

export interface TaskListResponse {
  tasks: Task[];
  count: number;
}

export function listCatalog(
  params: { category?: string; status?: string } = {},
): Promise<CatalogListResponse> {
  const search = new URLSearchParams();
  if (params.category) search.set("category", params.category);
  if (params.status) search.set("status", params.status);
  const query = search.toString();
  return apiRequest<CatalogListResponse>(`/catalog/apps${query ? `?${query}` : ""}`);
}

export function getCatalogApp(id: string): Promise<CatalogAppDetailResponse> {
  return apiRequest<CatalogAppDetailResponse>(`/catalog/apps/${encodeURIComponent(id)}`);
}

/** 内置应用图标：GET /catalog/apps/{id}/icon（带缓存头）。 */
export function catalogIconUrl(id: string): string {
  return `${API_BASE}/catalog/apps/${encodeURIComponent(id)}/icon`;
}

/** 实例图标：自定义实例返回生成的徽章，内置实例由后端代理目录图标。 */
export function instanceIconUrl(id: string): string {
  return `${API_BASE}/instances/${encodeURIComponent(id)}/icon`;
}

export async function listCatalogCategories(): Promise<CatalogCategory[]> {
  const payload = await apiRequest<{ categories?: CatalogCategory[] }>("/catalog/categories");
  return Array.isArray(payload?.categories) ? payload.categories : [];
}

/**
 * 新增自定义 Docker 应用并直接部署到系统：后端生成合规 compose 模板，
 * 走统一部署任务流水线，成功后作为实例出现（不进入应用中心目录）。
 */
export function createCustomDeployment(
  body: CustomDeploymentRequest,
  options: { csrfToken: string; idempotencyKey: string },
): Promise<DeploymentResponse> {
  return apiRequest<DeploymentResponse>("/deployments/custom", {
    method: "POST",
    body,
    csrfToken: options.csrfToken,
    headers: { "Idempotency-Key": options.idempotencyKey },
  });
}

/** 卸载实例（异步任务）：先 compose down 停止并移除容器，成功后标记已卸载并清理自定义元信息。 */
export function uninstallInstance(id: string, csrfToken: string): Promise<TaskActionResponse> {
  return apiRequest<TaskActionResponse>(`/instances/${encodeURIComponent(id)}`, {
    method: "DELETE",
    csrfToken,
  });
}

export function listInstances(options: { includeHidden?: boolean } = {}): Promise<InstanceListResponse> {
  const qs = options.includeHidden ? "?includeHidden=1" : "";
  return apiRequest<InstanceListResponse>(`/instances${qs}`);
}

export function getInstance(id: string): Promise<InstanceDetail> {
  return apiRequest<InstanceDetail>(`/instances/${encodeURIComponent(id)}`);
}

/** 更新外部 Docker 容器在面板中的显示偏好（显示名称 / 访问地址 / 桌面显隐 / 面板隐藏）。 */
export function updateExternalInstance(
  id: string,
  body: ExternalInstancePatch,
  csrfToken: string,
): Promise<InstanceDetail> {
  return apiRequest<InstanceDetail>(`/instances/${encodeURIComponent(id)}/external`, {
    method: "PATCH",
    body,
    csrfToken,
  });
}

export function createDeployment(
  body: DeploymentRequest,
  options: { csrfToken: string; idempotencyKey: string },
): Promise<DeploymentResponse> {
  return apiRequest<DeploymentResponse>("/deployments", {
    method: "POST",
    body,
    csrfToken: options.csrfToken,
    headers: { "Idempotency-Key": options.idempotencyKey },
  });
}

/** GET/PUT /api/v1/instances/{id}/config 里的一条端口映射。 */
export interface InstanceConfigPort {
  name: string;
  hostPort: number;
  containerPort: number;
  protocol: string;
  bindIp?: string;
  loopbackOnly?: boolean;
  extra?: boolean;
}

export interface InstanceConfigMount {
  role: string;
  hostPath?: string;
  target: string;
  mode: string;
  type: string;
  extra?: boolean;
}

export interface InstanceConfig {
  instanceId: string;
  status: string;
  source?: InstanceSource;
  readOnly?: boolean;
  image?: string;
  hostIp: string;
  dataRoot?: string;
  storageRoot?: string;
  ports: InstanceConfigPort[];
  mounts: InstanceConfigMount[];
  externalEnv?: ExternalEnvItem[];
  containers?: ExternalContainerInspect[];
  composeProject?: string;
  composeWorkingDir?: string;
  composeFiles?: string[];
}

export function getInstanceConfig(id: string): Promise<InstanceConfig> {
  return apiRequest<InstanceConfig>(`/instances/${encodeURIComponent(id)}/config`);
}

/** 提交端口与挂载目录；运行中的应用也可直接保存，后端写入新的 compose 文件并重建容器。 */
export function updateInstanceConfig(
  id: string,
  body: { ports?: InstanceConfigPort[]; mounts?: InstanceConfigMount[] },
  options: { csrfToken: string; idempotencyKey?: string },
): Promise<TaskActionResponse> {
  const headers: Record<string, string> = {};
  if (options.idempotencyKey) headers["Idempotency-Key"] = options.idempotencyKey;
  return apiRequest<TaskActionResponse>(`/instances/${encodeURIComponent(id)}/config`, {
    method: "PUT",
    body,
    csrfToken: options.csrfToken,
    headers,
  });
}

/** POST /api/v1/instances/{id}/secrets/reveal：显式解密查看已自动生成并加密保存的实例密钥。 */
export function revealInstanceSecrets(
  id: string,
  options: { csrfToken: string },
): Promise<{ instanceId: string; secrets: Record<string, string> }> {
  return apiRequest<{ instanceId: string; secrets: Record<string, string> }>(
    `/instances/${encodeURIComponent(id)}/secrets/reveal`,
    {
      method: "POST",
      csrfToken: options.csrfToken,
    },
  );
}

/** GET /api/v1/instances/{id}/logs：容器日志（docker compose logs --timestamps）。 */
export interface InstanceLogLine {
  container?: string;
  time?: string;
  text: string;
}

export interface InstanceLogs {
  instanceId: string;
  services: string[];
  service?: string;
  tail: number;
  lines: InstanceLogLine[];
  fetchedAt: string;
}

export function getInstanceLogs(
  id: string,
  options: { service?: string; tail?: number; since?: string; signal?: AbortSignal } = {},
): Promise<InstanceLogs> {
  const query = new URLSearchParams();
  if (options.service) query.set("service", options.service);
  if (options.tail) query.set("tail", String(options.tail));
  if (options.since) query.set("since", options.since);
  const qs = query.toString();
  return apiRequest<InstanceLogs>(`/instances/${encodeURIComponent(id)}/logs${qs ? `?${qs}` : ""}`, { signal: options.signal });
}

export function createInstanceAction(
  instanceId: string,
  action: "start" | "stop" | "restart",
  options: { csrfToken: string; idempotencyKey?: string },
): Promise<TaskActionResponse> {
  const headers: Record<string, string> = {};
  if (options.idempotencyKey) headers["Idempotency-Key"] = options.idempotencyKey;
  return apiRequest<TaskActionResponse>(`/instances/${encodeURIComponent(instanceId)}/actions`, {
    method: "POST",
    body: { action },
    csrfToken: options.csrfToken,
    headers,
  });
}

// ---------- 应用更新 ----------

export interface InstanceUpdateItem {
  instanceId: string;
  name: string;
  appId: string;
  currentVersion: string;
  latestVersion: string;
}

export interface InstanceUpdatePreview {
  instanceId: string;
  name: string;
  appId: string;
  currentVersion: string;
  latestVersion: string;
  catalogVersion: string;
  available: boolean;
  images: { service: string; from?: string; to?: string }[];
  newRisks: { id: string; level: string; message: string }[];
  newEnv: string[];
  addedPorts: string[];
  removedPorts: string[];
  addedMounts: string[];
  removedMounts: string[];
  autoBackup: boolean;
  backupPaths: string[];
  blocked?: string;
}

export async function listInstanceUpdates(): Promise<InstanceUpdateItem[]> {
  const payload = await apiRequest<{ updates?: InstanceUpdateItem[] }>("/instances/updates");
  return Array.isArray(payload?.updates) ? payload.updates : [];
}

export function getInstanceUpdatePreview(id: string): Promise<InstanceUpdatePreview> {
  return apiRequest<InstanceUpdatePreview>(`/instances/${encodeURIComponent(id)}/update/preview`);
}

export function startInstanceUpdate(
  id: string,
  body: { targetVersion: string; acceptRisks: boolean },
  options: { csrfToken: string; idempotencyKey: string },
): Promise<TaskActionResponse> {
  return apiRequest<TaskActionResponse>(`/instances/${encodeURIComponent(id)}/update`, {
    method: "POST",
    body,
    csrfToken: options.csrfToken,
    headers: { "Idempotency-Key": options.idempotencyKey },
  });
}

export function listTasks(params: { limit?: number; status?: string } = {}): Promise<TaskListResponse> {
  const search = new URLSearchParams();
  if (typeof params.limit === "number" && params.limit > 0) search.set("limit", String(params.limit));
  if (params.status) search.set("status", params.status);
  const query = search.toString();
  return apiRequest<TaskListResponse>(`/tasks${query ? `?${query}` : ""}`);
}

export function getTaskDetail(id: string): Promise<TaskDetail> {
  return apiRequest<TaskDetail>(`/tasks/${encodeURIComponent(id)}`);
}

export function taskEventsUrl(id: string): string {
  return `${API_BASE}/tasks/${encodeURIComponent(id)}/events`;
}


// ---------- Settings (task-14 contract) ----------

export interface SettingsRoot {
  id?: string;
  label: string;
  path: string;
  mode: "rw" | "ro";
}

export interface PanelSettings {
  version: string;
  bindAddress: string;
  port: number;
  dataDir: string;
  backupDir: string;
}

export interface SecuritySettings {
  autoLockMinutes: number;
  requireAuth: boolean;
}

export type BackupSchedule = "off" | "daily" | "weekly";

export interface BackupSettings {
  retentionCount: number;
  autoBackup: boolean;
  /** 定时备份：off / daily / weekly，在 scheduleTime（HH:MM，面板本地时间）备份所有已安装应用。 */
  schedule: BackupSchedule;
  scheduleTime: string;
  /** 每周备份的星期（0 = 周日 … 6 = 周六）。 */
  scheduleWeekday: number;
}

export interface AuditSettings {
  retentionDays: number;
}

export interface FilesSettings {
  roots: SettingsRoot[];
}

/** 自动更新的偏好（Requirement 13.1）。WindowEnd 早于 WindowStart 表示跨午夜。 */
export interface AutoUpdate {
  enabled: boolean;
  windowStart: string;
  windowEnd: string;
  /** 预留的发布通道，当前恒为 stable。 */
  channel: string;
}

export interface UpdateSettings {
  enabled: boolean;
  checkIntervalHours: number;
  /** 用户添加的镜像地址（发布根目录，例如 https://mirror.example/1nas/）。 */
  mirrors: string[];
  /** 用户添加的安装包下载加速镜像前缀（例如 https://ghfast.top/），下载安装包时优先尝试。 */
  downloadMirrors: string[];
  /** 官方构建内置的更新源（GitHub Pages、jsDelivr），只读。 */
  defaultSources: string[];
  autoUpdate: AutoUpdate;
}

export interface EffectiveSettings {
  panel: PanelSettings;
  security: SecuritySettings;
  backup: BackupSettings;
  audit: AuditSettings;
  files: FilesSettings;
  updates: UpdateSettings;
}

export interface SettingsResult {
  settings: EffectiveSettings;
  updated: boolean;
  restartRequired: boolean;
}

export interface SettingsUpdateRequest {
  security?: Partial<SecuritySettings>;
  backup?: Partial<BackupSettings>;
  audit?: Partial<AuditSettings>;
  files?: { roots: SettingsRoot[] };
  updates?: Partial<Pick<UpdateSettings, "enabled" | "checkIntervalHours" | "mirrors" | "downloadMirrors">> & {
    autoUpdate?: Partial<Pick<AutoUpdate, "enabled" | "windowStart" | "windowEnd">>;
  };
}

type JsonRecord = Record<string, unknown>;

function asRecord(value: unknown): JsonRecord {
  return value && typeof value === "object" && !Array.isArray(value) ? (value as JsonRecord) : {};
}

function firstString(...values: unknown[]): string {
  for (const value of values) {
    if (typeof value === "string" && value.length > 0) return value;
  }
  return "";
}

function firstNumber(...values: unknown[]): number {
  for (const value of values) {
    if (typeof value === "number" && Number.isFinite(value)) return value;
    if (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))) return Number(value);
  }
  return 0;
}

function firstBool(fallback: boolean, ...values: unknown[]): boolean {
  for (const value of values) {
    if (typeof value === "boolean") return value;
  }
  return fallback;
}

export function normalizeSettingsRoots(value: unknown): SettingsRoot[] {
  if (!Array.isArray(value)) return [];
  return value
    .map((item, index): SettingsRoot | null => {
      if (typeof item === "string") {
        const path = item;
        const label = path.split("/").filter(Boolean).pop() || path || `root-${index + 1}`;
        return { label, path, mode: "rw" };
      }
      const record = asRecord(item);
      const path = firstString(record.path, record.root, record.dir);
      if (!path) return null;
      const label = firstString(record.label, record.name, path.split("/").filter(Boolean).pop()) || `root-${index + 1}`;
      const mode = firstString(record.mode).toLowerCase() === "ro" ? "ro" : "rw";
      const id = firstString(record.id);
      return { ...(id ? { id } : {}), label, path, mode };
    })
    .filter((item): item is SettingsRoot => Boolean(item));
}

export function normalizeSettingsPayload(payload: unknown): SettingsResult {
  const root = asRecord(payload);
  const settings = asRecord(root.settings ?? payload);
  const panel = asRecord(settings.panel);
  const security = asRecord(settings.security);
  const backup = asRecord(settings.backup);
  const audit = asRecord(settings.audit);
  const files = asRecord(settings.files);
  const updates = asRecord(settings.updates);
  const autoUpdate = asRecord(updates.autoUpdate);
  const strings = (value: unknown) => (Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : []);
  const clock = (value: unknown, fallback: string) =>
    typeof value === "string" && /^([01]\d|2[0-3]):[0-5]\d$/.test(value.trim()) ? value.trim() : fallback;
  return {
    settings: {
      panel: {
        version: firstString(panel.version, settings.version),
        bindAddress: firstString(panel.bindAddress, panel.bind, panel.address),
        port: firstNumber(panel.port),
        dataDir: firstString(panel.dataDir, panel.dataRoot, panel.dataDirectory, settings.dataRoot),
        backupDir: firstString(panel.backupDir, panel.backupDirectory, settings.backupDir),
      },
      security: {
        autoLockMinutes: firstNumber(security.autoLockMinutes, security.autoLock, 15),
        requireAuth: firstBool(true, security.requireAuth),
      },
      backup: {
        retentionCount: firstNumber(backup.retentionCount, backup.retention, 3),
        autoBackup: firstBool(true, backup.autoBackup),
        schedule: backup.schedule === "daily" || backup.schedule === "weekly" ? backup.schedule : "off",
        scheduleTime: clock(backup.scheduleTime, "03:30"),
        scheduleWeekday: Math.min(6, Math.max(0, Math.round(firstNumber(backup.scheduleWeekday, 0)))),
      },
      audit: {
        retentionDays: firstNumber(audit.retentionDays, audit.retention, 90),
      },
      files: {
        roots: normalizeSettingsRoots(files.roots ?? settings.roots),
      },
      updates: {
        enabled: firstBool(true, updates.enabled),
        checkIntervalHours: firstNumber(updates.checkIntervalHours, 6),
        mirrors: strings(updates.mirrors),
        downloadMirrors: strings(updates.downloadMirrors),
        defaultSources: strings(updates.defaultSources),
        autoUpdate: {
          enabled: firstBool(false, autoUpdate.enabled),
          windowStart: clock(autoUpdate.windowStart, "03:00"),
          windowEnd: clock(autoUpdate.windowEnd, "05:00"),
          channel: firstString(autoUpdate.channel, "stable"),
        },
      },
    },
    updated: firstBool(false, root.updated),
    restartRequired: firstBool(false, root.restartRequired, root.restart_required),
  };
}

export async function getSettings(): Promise<SettingsResult> {
  const payload = await apiRequest<unknown>("/settings");
  return normalizeSettingsPayload(payload);
}

export async function updateSettings(body: SettingsUpdateRequest, csrfToken: string): Promise<SettingsResult> {
  const payload = await apiRequest<unknown>("/settings", { method: "PATCH", body, csrfToken });
  return normalizeSettingsPayload(payload);
}

// ---------- Updates: remote catalog and panel releases ----------

export interface SourceAttempt {
  source: string;
  error: string;
}

export interface CatalogSourceStatus {
  source: "builtin" | "remote";
  version: string;
  builtinVersion: string;
  appCount: number;
  keyId?: string;
  signedAt?: string;
  loadedFrom?: string;
  enabled: boolean;
  sources: string[];
  trustedKeys: string[];
  checking: boolean;
  lastCheckAt?: string;
  lastSuccessAt?: string;
  lastResult?: "updated" | "current" | "failed";
  lastError?: string;
  attempts?: SourceAttempt[];
}

export interface PanelAsset {
  name: string;
  url: string;
  sha256: string;
  size: number;
}

export interface PanelChecksums {
  url: string;
  signatureUrl: string;
}

export interface PanelRelease {
  version: string;
  publishedAt?: string;
  notesUrl?: string;
  image?: string;
  upgradeCommand: string;
  assets?: Record<string, PanelAsset>;
  checksums?: PanelChecksums;
}

/** 自动更新的判定结果（internal/selfupdate.Decide 写入 PanelStatus.autoUpdate）。 */
export interface AutoUpdateStatus {
  enabled: boolean;
  /** apply | skip */
  action?: string;
  /** outside_window / disabled / no_update / prerelease / major_change / paused_after_failure / unavailable / in_progress */
  reason?: string;
  target?: string;
  nextWindowAt?: string;
  /** 暂停于失败（paused_after_failure）时的失败原因（Requirement 13.5）。 */
  failedError?: string;
}

/** 进行中的更新（updates/current.json，internal/selfupdate.UpdateState）。 */
export interface UpdateState {
  id: string;
  /** docker | native */
  mode: string;
  /** manual | auto */
  trigger: string;
  from: string;
  to: string;
  /** starting downloading verifying pulling installing restarting recreating health rolling_back succeeded rolled_back failed */
  phase: string;
  /** native | compose | raw */
  method?: string;
  startedAt: string;
  heartbeatAt: string;
  finishedAt?: string;
  error?: string;
  log?: string;
  image?: string;
}

/** 一条更新记录（updates/history.json，internal/selfupdate.UpdateRecord）。 */
export interface UpdateRecord {
  id: string;
  mode: string;
  trigger: string;
  from: string;
  to: string;
  /** succeeded | rolled_back | failed */
  result: string;
  error?: string;
  startedAt: string;
  finishedAt: string;
  /** 仅自动更新记录使用，管理员查看提示后写入。 */
  seenAt?: string;
}

export interface UpdateHistoryResponse {
  records: UpdateRecord[];
  total?: number;
}

export interface ApplyUpdateResponse {
  updateId: string;
  state: UpdateState;
}

/** GET /api/v1/system/update 的完整响应（Requirement 12.1、15）。 */
export interface PanelStatus {
  currentVersion: string;
  development: boolean;
  available: boolean;
  latest?: PanelRelease;
  enabled: boolean;
  checking: boolean;
  lastCheckAt?: string;
  lastError?: string;
  attempts?: SourceAttempt[];
  /** 当前 Install_Mode。 */
  installMode?: string;
  /** 面板运行架构（如 amd64、arm64）。 */
  arch?: string;
  /** 按 Install_Mode 选取的手动更新命令。 */
  upgradeCommand?: string;
  canApply?: boolean;
  applyBlockedReason?: string;
  /** 目标版本相对当前版本是否为主版本更新。 */
  majorChange?: boolean;
  autoUpdate?: AutoUpdateStatus;
  /** 进行中的更新状态，无则省略。 */
  current?: UpdateState;
}

/** 兼容旧名称：页面先前使用 PanelUpdateStatus。 */
export type PanelUpdateStatus = PanelStatus;

/** 失败的检查也返回状态（details.status），界面据此显示每个更新源的错误。 */
function statusFromError<T>(error: unknown): T | null {
  if (error instanceof ApiError) {
    const status = asRecord(error.details).status;
    if (status && typeof status === "object") return status as T;
  }
  return null;
}

export function getCatalogSource(): Promise<CatalogSourceStatus> {
  return apiRequest<CatalogSourceStatus>("/catalog/source");
}

export async function refreshCatalog(csrfToken: string): Promise<{ status: CatalogSourceStatus; error?: string }> {
  try {
    return { status: await apiRequest<CatalogSourceStatus>("/catalog/refresh", { method: "POST", csrfToken }) };
  } catch (error) {
    const status = statusFromError<CatalogSourceStatus>(error);
    if (!status) throw error;
    return { status, error: apiErrorMessage(error) };
  }
}

export function getPanelUpdate(): Promise<PanelUpdateStatus> {
  return apiRequest<PanelUpdateStatus>("/system/update");
}

export async function checkPanelUpdate(csrfToken: string): Promise<{ status: PanelUpdateStatus; error?: string }> {
  try {
    return { status: await apiRequest<PanelUpdateStatus>("/system/update/check", { method: "POST", csrfToken }) };
  } catch (error) {
    const status = statusFromError<PanelUpdateStatus>(error);
    if (!status) throw error;
    return { status, error: apiErrorMessage(error) };
  }
}

/** 「立即更新」：只接受最近一次检查得到的版本（POST /system/update/apply）。 */
export function applyUpdate(version: string, csrfToken: string | null): Promise<ApplyUpdateResponse> {
  return apiRequest<ApplyUpdateResponse>("/system/update/apply", {
    method: "POST",
    body: { version },
    csrfToken,
  });
}

/**
 * 离线 / 手动上传安装包更新（POST /system/update/upload）。
 * 使用 XHR 上报真实上传进度；服务端完成 Ed25519 签名与 SHA-256 校验后返回 202 ApplyUpdateResponse。
 */
export function uploadUpdatePackage(
  options: {
    archive: File;
    sums?: File | null;
    signature?: File | null;
    csrfToken: string | null;
  },
  onProgress?: (percent: number) => void,
): Promise<ApplyUpdateResponse> {
  return new Promise((resolve, reject) => {
    const form = new FormData();
    form.append("archive", options.archive, options.archive.name);
    if (options.sums) form.append("sums", options.sums, options.sums.name);
    if (options.signature) form.append("signature", options.signature, options.signature.name);

    const xhr = new XMLHttpRequest();
    xhr.open("POST", `${API_BASE}/system/update/upload`);
    xhr.withCredentials = true;
    xhr.setRequestHeader("Accept", "application/json");
    if (options.csrfToken) xhr.setRequestHeader("X-CSRF-Token", options.csrfToken);
    xhr.upload.onprogress = (event) => {
      if (!event.lengthComputable || !onProgress) return;
      onProgress(Math.max(1, Math.min(100, Math.round((event.loaded / event.total) * 100))));
    };
    xhr.onerror = () => reject(new ApiError(0, "E_NETWORK", "无法连接 1NAS-TOOLS 管理器，安装包上传失败"));
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        try {
          resolve(JSON.parse(xhr.responseText) as ApplyUpdateResponse);
        } catch {
          reject(new ApiError(xhr.status, "E_INVALID_RESPONSE", "服务端返回了无效的更新状态"));
        }
        return;
      }
      reject(parseUploadError(xhr));
    };
    xhr.send(form);
  });
}

/** 更新记录，按 startedAt 倒序；limit 取 1–50，默认 10。 */
export async function getUpdateHistory(limit = 10): Promise<UpdateHistoryResponse> {
  const payload = await apiRequest<UpdateHistoryResponse>(`/system/update/history?limit=${encodeURIComponent(limit)}`);
  return { records: Array.isArray(payload?.records) ? payload.records : [], total: payload?.total };
}

/** 把自动更新的结果提示标记为已查看（POST /system/update/history/seen）。 */
export function markUpdatesSeen(ids: string[], csrfToken: string | null): Promise<void> {
  return apiRequest<void>("/system/update/history/seen", { method: "POST", body: { ids }, csrfToken });
}

/** 确认部署方式变更提示（POST /system/install/ack-mode-change）。 */
export function ackModeChange(csrfToken: string | null): Promise<void> {
  return apiRequest<void>("/system/install/ack-mode-change", { method: "POST", csrfToken });
}

/** 健康检查地址：与 API 同源；开发服务器下走同源 /healthz。 */
export function healthURL(): string {
  if (/^https?:\/\//i.test(API_BASE)) {
    try {
      return new URL("/healthz", API_BASE).toString();
    } catch {
      return `${API_BASE.replace(/\/api\/v1\/?$/, "")}/healthz`;
    }
  }
  return "/healthz";
}

// ---------- Files (task-14 contract) ----------

export interface FileRoot {
  id: string;
  label: string;
  path: string;
  mode: "rw" | "ro";
}

export interface FileRootsResult {
  roots: FileRoot[];
  maxUploadBytes: number;
  maxEditBytes: number;
}

export type FileEntryType = "dir" | "file" | "symlink" | "other";

export interface FileEntry {
  name: string;
  path: string;
  type: FileEntryType;
  isDir: boolean;
  editable?: boolean;
  size: number;
  mode?: number | string;
  modifiedAt?: string;
}

export interface FileContentResult {
  root: FileRoot;
  entry: FileEntry;
  content: string;
  version: string;
  encoding: string;
  readOnly: boolean;
  maxBytes: number;
}

export interface FileSaveResult {
  saved: boolean;
  entry: FileEntry;
  version: string;
}

export interface FileCompressResult {
  compressed: boolean;
  entry: FileEntry;
  fileCount: number;
  totalBytes: number;
}

export interface FileExtractResult {
  extracted: boolean;
  targetDir: string;
  fileCount: number;
  totalBytes: number;
}

export interface FileListResult {
  root: FileRoot;
  path: string;
  entries: FileEntry[];
  total: number;
}

export interface FileTrashEntry {
  trashId: string;
  path: string;
  name: string;
  isDir: boolean;
  size: number;
  modifiedAt?: string;
}

function normalizeFileRoot(item: unknown, fallbackId = ""): FileRoot | null {
  const record = asRecord(item);
  const path = firstString(record.path);
  if (!path) return null;
  const id = firstString(record.id, fallbackId, record.label, path);
  const label = firstString(record.label, record.name, path.split("/").filter(Boolean).pop(), id);
  return {
    id,
    label,
    path,
    mode: firstString(record.mode).toLowerCase() === "ro" ? "ro" : "rw",
  };
}

function normalizeFileEntry(item: unknown, parentPath = ""): FileEntry | null {
  const record = asRecord(item);
  const name = firstString(record.name, record.filename, record.base);
  if (!name) return null;
  const path = firstString(record.path, record.relPath, record.rel_path) || (parentPath ? `${parentPath}/${name}` : name);
  const rawType = firstString(record.type, record.kind).toLowerCase();
  const isDir = firstBool(rawType === "dir" || rawType === "directory", record.isDir, record.is_dir, record.directory);
  const type: FileEntryType =
    rawType === "symlink" || rawType === "other"
      ? (rawType as FileEntryType)
      : isDir
        ? "dir"
        : "file";
  return {
    name,
    path,
    type,
    isDir,
    editable: typeof record.editable === "boolean" ? record.editable : undefined,
    size: firstNumber(record.size, record.sizeBytes, record.size_bytes),
    mode: typeof record.mode === "number" || typeof record.mode === "string" ? record.mode : undefined,
    modifiedAt:
      firstString(record.modifiedAt, record.modified, record.modTime, record.mtime) || undefined,
  };
}

export async function getFileRoots(): Promise<FileRootsResult> {
  const payload = await apiRequest<unknown>("/files/roots");
  const record = asRecord(payload);
  const rawRoots = Array.isArray(payload) ? payload : record.roots ?? record.items;
  const roots = Array.isArray(rawRoots)
    ? rawRoots.map((item) => normalizeFileRoot(item)).filter((item): item is FileRoot => Boolean(item))
    : [];
  return {
    roots,
    maxUploadBytes: firstNumber(record.maxUploadBytes, record.max_upload_bytes, 2 * 1024 ** 3),
    maxEditBytes: firstNumber(record.maxEditBytes, record.max_edit_bytes, 2 * 1024 ** 2),
  };
}

export async function listFiles(rootId: string, path: string): Promise<FileListResult> {
  const query = new URLSearchParams({ root: rootId, path });
  const payload = await apiRequest<unknown>(`/files?${query.toString()}`);
  const record = asRecord(payload);
  const rootRecord = asRecord(record.root);
  const root =
    normalizeFileRoot(rootRecord, rootId) ?? { id: rootId, label: rootId, path: "", mode: "rw" };
  const parentPath = firstString(record.path, path);
  const rawEntries = Array.isArray(payload)
    ? payload
    : record.entries ?? record.items ?? record.files ?? record.children;
  const entries = Array.isArray(rawEntries)
    ? rawEntries.map((item) => normalizeFileEntry(item, parentPath)).filter((item): item is FileEntry => Boolean(item))
    : [];
  return {
    root,
    path: parentPath,
    entries,
    total: firstNumber(record.total, record.count, entries.length),
  };
}

/* ---------- 备份 ---------- */

export interface BackupSource {
  /** "compose"（应用配置）或 "mount:<role>"（数据目录）。 */
  name: string;
  hostPath?: string;
}

export interface BackupSummary {
  id: string;
  instanceId: string;
  appId: string;
  appVersion: string;
  /** update（更新前自动）/ manual / scheduled / pre-restore（恢复前自动）。 */
  reason: string;
  createdAt: string;
  sources: BackupSource[];
  fileCount: number;
  archiveSize: number;
}

export interface BackupOverviewItem {
  instanceId: string;
  name: string;
  appId: string;
  templateVersion: string;
  status: string;
  /** builtin / custom。 */
  source: string;
  /** 新备份会包含的内容（已卸载的应用为空）。 */
  scope: BackupSource[];
  scopeError?: string;
  backups: BackupSummary[];
  totalSize: number;
}

export interface BackupOverview {
  instances: BackupOverviewItem[];
  totalSize: number;
}

/** GET /api/v1/backups：每个应用的备份列表与备份范围（含仍有备份的已卸载应用）。 */
export async function listBackups(): Promise<BackupOverview> {
  const payload = await apiRequest<Partial<BackupOverview>>("/backups");
  return { instances: Array.isArray(payload?.instances) ? payload.instances : [], totalSize: payload?.totalSize ?? 0 };
}

/** 立即备份（异步任务）。stopApp 默认 true：备份期间暂停运行中的应用，数据更一致。 */
export function createBackup(instanceId: string, options: { stopApp: boolean; csrfToken: string }): Promise<TaskActionResponse> {
  return apiRequest<TaskActionResponse>(`/instances/${encodeURIComponent(instanceId)}/backups`, {
    method: "POST",
    body: { stopApp: options.stopApp },
    csrfToken: options.csrfToken,
  });
}

/** 从备份恢复数据目录（异步任务）：停止应用 → 备份当前数据 → 覆盖数据目录 → 启动应用。 */
export function restoreBackup(instanceId: string, backupId: string, csrfToken: string): Promise<TaskActionResponse> {
  return apiRequest<TaskActionResponse>(`/instances/${encodeURIComponent(instanceId)}/backups/${encodeURIComponent(backupId)}/restore`, {
    method: "POST",
    csrfToken,
  });
}

export function deleteBackup(instanceId: string, backupId: string, csrfToken: string): Promise<{ deleted: boolean; id: string }> {
  return apiRequest<{ deleted: boolean; id: string }>(`/instances/${encodeURIComponent(instanceId)}/backups/${encodeURIComponent(backupId)}`, {
    method: "DELETE",
    csrfToken,
  });
}

export function backupDownloadUrl(instanceId: string, backupId: string): string {
  return `${API_BASE}/instances/${encodeURIComponent(instanceId)}/backups/${encodeURIComponent(backupId)}/download`;
}

export function fileDownloadUrl(rootId: string, path: string): string {
  const query = new URLSearchParams({ root: rootId, path });
  return `${API_BASE}/files/download?${query.toString()}`;
}

export function filesDownloadZipUrl(rootId: string, paths: string[], name?: string): string {
  const query = new URLSearchParams({ root: rootId });
  for (const item of paths) {
    query.append("path", item);
  }
  if (name && name.trim()) {
    query.set("name", name.trim());
  }
  return `${API_BASE}/files/download-zip?${query.toString()}`;
}

export async function getFileContent(
  rootId: string,
  path: string,
  signal?: AbortSignal,
): Promise<FileContentResult> {
  const query = new URLSearchParams({ root: rootId, path });
  const payload = await apiRequest<unknown>(`/files/content?${query.toString()}`, { signal });
  const record = asRecord(payload);
  const root =
    normalizeFileRoot(record.root, rootId) ?? { id: rootId, label: rootId, path: "", mode: "rw" };
  const entry =
    normalizeFileEntry(record.entry) ?? {
      name: path.split("/").filter(Boolean).pop() || path,
      path,
      type: "file",
      isDir: false,
      editable: true,
      size: 0,
    };
  return {
    root,
    entry,
    content: typeof record.content === "string" ? record.content : "",
    version: firstString(record.version),
    encoding: firstString(record.encoding, "utf-8"),
    readOnly: firstBool(root.mode === "ro", record.readOnly, record.read_only),
    maxBytes: firstNumber(record.maxBytes, record.max_bytes, 2 * 1024 ** 2),
  };
}

export async function saveFileContent(options: {
  rootId: string;
  path: string;
  content: string;
  csrfToken: string;
  expectedVersion?: string;
}): Promise<FileSaveResult> {
  const payload = await apiRequest<unknown>("/files/content", {
    method: "PUT",
    body: {
      root: options.rootId,
      path: options.path,
      content: options.content,
      ...(options.expectedVersion ? { expectedVersion: options.expectedVersion } : {}),
    },
    csrfToken: options.csrfToken,
  });
  const record = asRecord(payload);
  const entry =
    normalizeFileEntry(record.entry) ?? {
      name: options.path.split("/").filter(Boolean).pop() || options.path,
      path: options.path,
      type: "file",
      isDir: false,
      editable: true,
      size: 0,
    };
  return {
    saved: firstBool(true, record.saved),
    entry,
    version: firstString(record.version),
  };
}

function parseUploadError(xhr: XMLHttpRequest): ApiError {
  let envelope: ApiErrorBody | undefined;
  try {
    const payload = JSON.parse(xhr.responseText) as { error?: ApiErrorBody };
    envelope = payload?.error;
  } catch {
    envelope = undefined;
  }
  return new ApiError(
    xhr.status,
    envelope?.code || `E_HTTP_${xhr.status}`,
    envelope?.message || `上传失败（HTTP ${xhr.status}）`,
    envelope?.details,
  );
}

/** Multipart upload with real progress events (fetch cannot report upload progress). */
export function uploadFile(
  options: { rootId: string; path: string; file: File; csrfToken: string; overwrite?: boolean },
  onProgress?: (percent: number) => void,
): Promise<unknown> {
  return new Promise((resolve, reject) => {
    const query = new URLSearchParams({ root: options.rootId, path: options.path });
    if (options.overwrite) query.set("overwrite", "true");
    const form = new FormData();
    form.append("file", options.file, options.file.name);
    const xhr = new XMLHttpRequest();
    xhr.open("POST", `${API_BASE}/files/upload?${query.toString()}`);
    xhr.withCredentials = true;
    xhr.setRequestHeader("Accept", "application/json");
    if (options.csrfToken) xhr.setRequestHeader("X-CSRF-Token", options.csrfToken);
    xhr.upload.onprogress = (event) => {
      if (!event.lengthComputable || !onProgress) return;
      onProgress(Math.max(1, Math.min(100, Math.round((event.loaded / event.total) * 100))));
    };
    xhr.onerror = () => reject(new ApiError(0, "E_NETWORK", "无法连接 1NAS-TOOLS API，上传未开始"));
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        try {
          resolve(xhr.responseText ? JSON.parse(xhr.responseText) : undefined);
        } catch {
          resolve(undefined);
        }
        return;
      }
      reject(parseUploadError(xhr));
    };
    xhr.send(form);
  });
}

export async function createFolder(rootId: string, path: string, csrfToken: string): Promise<void> {
  await apiRequest<void>("/files/mkdir", { method: "POST", body: { root: rootId, path }, csrfToken });
}

export async function createFile(
  rootId: string,
  path: string,
  csrfToken: string,
  content = "",
): Promise<FileEntry> {
  const payload = await apiRequest<unknown>("/files/create", {
    method: "POST",
    body: { root: rootId, path, ...(content ? { content } : {}) },
    csrfToken,
  });
  const record = asRecord(payload);
  return (
    normalizeFileEntry(record.entry) ?? {
      name: path.split("/").filter(Boolean).pop() || path,
      path,
      type: "file",
      isDir: false,
      size: 0,
    }
  );
}

export async function compressFiles(options: {
  rootId: string;
  paths: string[];
  target: string;
  overwrite?: boolean;
  csrfToken: string;
}): Promise<FileCompressResult> {
  const payload = await apiRequest<unknown>("/files/compress", {
    method: "POST",
    body: {
      root: options.rootId,
      paths: options.paths,
      target: options.target,
      overwrite: options.overwrite === true,
    },
    csrfToken: options.csrfToken,
  });
  const record = asRecord(payload);
  const entry =
    normalizeFileEntry(record.entry) ?? {
      name: options.target.split("/").filter(Boolean).pop() || options.target,
      path: options.target,
      type: "file",
      isDir: false,
      size: 0,
    };
  return {
    compressed: firstBool(true, record.compressed),
    entry,
    fileCount: firstNumber(record.fileCount, record.file_count),
    totalBytes: firstNumber(record.totalBytes, record.total_bytes),
  };
}

export async function extractZip(options: {
  rootId: string;
  path: string;
  targetDir?: string;
  overwrite?: boolean;
  csrfToken: string;
}): Promise<FileExtractResult> {
  const payload = await apiRequest<unknown>("/files/extract", {
    method: "POST",
    body: {
      root: options.rootId,
      path: options.path,
      targetDir: options.targetDir ?? "",
      overwrite: options.overwrite === true,
    },
    csrfToken: options.csrfToken,
  });
  const record = asRecord(payload);
  return {
    extracted: firstBool(true, record.extracted),
    targetDir: firstString(record.targetDir, record.target_dir),
    fileCount: firstNumber(record.fileCount, record.file_count),
    totalBytes: firstNumber(record.totalBytes, record.total_bytes),
  };
}

export async function renameFile(rootId: string, path: string, newName: string, csrfToken: string): Promise<void> {
  await apiRequest<void>("/files/rename", { method: "PATCH", body: { root: rootId, path, newName }, csrfToken });
}

export interface FileTransferOptions {
  fromRoot?: string;
  toRoot?: string;
  overwrite?: boolean;
}

export async function moveFile(
  rootId: string,
  from: string,
  to: string,
  csrfToken: string,
  options: FileTransferOptions = {},
): Promise<void> {
  await apiRequest<void>("/files/move", {
    method: "POST",
    body: {
      root: rootId,
      from,
      to,
      overwrite: options.overwrite === true,
      ...(options.fromRoot ? { fromRoot: options.fromRoot } : {}),
      ...(options.toRoot ? { toRoot: options.toRoot } : {}),
    },
    csrfToken,
  });
}

export async function copyFile(
  rootId: string,
  from: string,
  to: string,
  csrfToken: string,
  options: FileTransferOptions = {},
): Promise<void> {
  await apiRequest<void>("/files/copy", {
    method: "POST",
    body: {
      root: rootId,
      from,
      to,
      overwrite: options.overwrite === true,
      ...(options.fromRoot ? { fromRoot: options.fromRoot } : {}),
      ...(options.toRoot ? { toRoot: options.toRoot } : {}),
    },
    csrfToken,
  });
}

export async function deleteFile(rootId: string, path: string, csrfToken: string): Promise<{ trashId?: string; path?: string }> {
  const query = new URLSearchParams({ root: rootId, path });
  return apiRequest<{ trashId?: string; path?: string }>(`/files?${query.toString()}`, {
    method: "DELETE",
    csrfToken,
  });
}

export async function listTrash(rootId: string): Promise<FileTrashEntry[]> {
  const query = new URLSearchParams({ root: rootId });
  const payload = await apiRequest<unknown>(`/files/trash?${query.toString()}`);
  const record = asRecord(payload);
  const rawEntries = Array.isArray(payload) ? payload : record.entries ?? record.items;
  if (!Array.isArray(rawEntries)) return [];
  return rawEntries
    .map((item): FileTrashEntry | null => {
      const entry = asRecord(item);
      const path = firstString(entry.path, entry.originalPath, entry.original_path);
      const name = firstString(entry.name, path.split("/").filter(Boolean).pop());
      if (!path && !name) return null;
      return {
        trashId: firstString(entry.trashId, entry.trash_id, entry.id),
        path,
        name,
        isDir: firstBool(false, entry.isDir, entry.is_dir),
        size: firstNumber(entry.size),
        modifiedAt: firstString(entry.modifiedAt, entry.modTime, entry.deletedAt) || undefined,
      };
    })
    .filter((item): item is FileTrashEntry => Boolean(item));
}

export async function restoreTrash(
  rootId: string,
  path: string,
  csrfToken: string,
  trashId?: string,
): Promise<void> {
  await apiRequest<void>("/files/trash/restore", {
    method: "POST",
    body: { root: rootId, path, ...(trashId ? { trashId } : {}) },
    csrfToken,
  });
}

export async function emptyTrash(rootId: string, csrfToken: string): Promise<{ removed?: number }> {
  return apiRequest<{ removed?: number }>("/files/trash/empty", {
    method: "POST",
    body: { root: rootId, confirm: true },
    csrfToken,
  });
}

export function fileErrorText(error: unknown): string {
  if (error instanceof ApiError) {
    return error.code && error.code !== `E_HTTP_${error.status}` ? `[${error.code}] ${error.message}` : error.message;
  }
  return error instanceof Error ? error.message : "发生未知错误";
}
