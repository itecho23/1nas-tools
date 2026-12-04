/**
 * 「立即更新」的状态机与轮询（Requirement 12.3、12.7）。
 *
 *   idle → starting → running → reconnecting → finishing → done / timeout
 *
 * - 每次 POST /system/update/apply 成功（202）后每 2 秒 GET /system/update。
 * - 请求失败（面板重启中）改为每 3 秒探测 /healthz；恢复 200 后进入 finishing。
 * - 超过 5 分钟仍未恢复进入 timeout，界面给出手动排查命令。
 * - 401 时调用 onUnauthorized（跳转登录）；/healthz 的 version 变化时刷新页面。
 *
 * 依赖全部可注入，便于用假 fetch / 假定时器单测（不使用全局 router）。
 */
import { computed, ref } from "vue";
import {
  ApiError,
  apiErrorMessage,
  applyUpdate as defaultApplyUpdate,
  getPanelUpdate as defaultGetPanelUpdate,
  getUpdateHistory as defaultGetUpdateHistory,
  healthURL as defaultHealthURL,
  type ApplyUpdateResponse,
  type PanelStatus,
  type UpdateHistoryResponse,
  type UpdateRecord,
  type UpdateState,
} from "@/api/client";
import { isTerminalPhase } from "@/lib/updateText";

export type SelfUpdatePhase = "idle" | "starting" | "running" | "reconnecting" | "finishing" | "done" | "timeout";

export interface HealthSnapshot {
  ok: boolean;
  status: string;
  version: string;
}

export interface SelfUpdateOptions {
  /** 页面加载时的面板版本；/healthz 返回不同版本时刷新页面。 */
  initialVersion?: string;
  csrfToken?: () => string | null;
  /** 轮询 /system/update 的间隔，默认 2000ms。 */
  pollIntervalMs?: number;
  /** 面板重启期间探测 /healthz 的间隔，默认 3000ms。 */
  healthIntervalMs?: number;
  /** 更新总超时，默认 5 分钟。 */
  timeoutMs?: number;
  healthUrl?: () => string;
  apply?: (version: string, csrfToken: string | null) => Promise<ApplyUpdateResponse>;
  getStatus?: () => Promise<PanelStatus>;
  getHistory?: (limit: number) => Promise<UpdateHistoryResponse>;
  probeHealth?: (url: string) => Promise<HealthSnapshot>;
  reload?: () => void;
  onUnauthorized?: () => void;
  now?: () => number;
}

const TERMINAL_STATE: SelfUpdatePhase[] = ["done", "timeout"];

export async function defaultProbeHealth(url: string): Promise<HealthSnapshot> {
  const response = await fetch(url, {
    method: "GET",
    headers: { Accept: "application/json" },
    credentials: "include",
    cache: "no-store",
  });
  if (!response.ok) return { ok: false, status: "unavailable", version: "" };
  let payload: { status?: unknown; version?: unknown } = {};
  try {
    payload = (await response.json()) as { status?: unknown; version?: unknown };
  } catch {
    // 200 但响应体不可读：视为面板已恢复，但版本未知。
  }
  return {
    ok: true,
    status: typeof payload.status === "string" ? payload.status : "ok",
    version: typeof payload.version === "string" ? payload.version : "",
  };
}

function browserReload(): void {
  if (typeof window !== "undefined" && window.location) window.location.reload();
}

function browserLogin(): void {
  if (typeof window === "undefined" || !window.location) return;
  const redirect = window.location.pathname + window.location.search;
  window.location.assign(redirect && redirect !== "/login" ? `/login?redirect=${encodeURIComponent(redirect)}` : "/login");
}

export function useSelfUpdate(options: SelfUpdateOptions = {}) {
  const pollIntervalMs = options.pollIntervalMs ?? 2000;
  const healthIntervalMs = options.healthIntervalMs ?? 3000;
  const timeoutMs = options.timeoutMs ?? 5 * 60_000;
  const now = options.now ?? (() => Date.now());
  const apply = options.apply ?? ((version, csrfToken) => defaultApplyUpdate(version, csrfToken ?? ""));
  const getStatus = options.getStatus ?? defaultGetPanelUpdate;
  const getHistory = options.getHistory ?? ((limit: number) => defaultGetUpdateHistory(limit));
  const probeHealth = options.probeHealth ?? defaultProbeHealth;
  const healthUrl = options.healthUrl ?? defaultHealthURL;
  const reload = options.reload ?? browserReload;
  const onUnauthorized = options.onUnauthorized ?? browserLogin;

  const phase = ref<SelfUpdatePhase>("idle");
  const current = ref<UpdateState | null>(null);
  const record = ref<UpdateRecord | null>(null);
  const error = ref("");
  const updateId = ref("");
  const target = ref("");
  const startedAt = ref(0);
  const deadline = ref(0);

  let timer: ReturnType<typeof setTimeout> | undefined;
  let stopped = true;

  const starting = computed(() => phase.value === "starting");
  const running = computed(() => phase.value === "running");
  const reconnecting = computed(() => phase.value === "reconnecting");
  const finishing = computed(() => phase.value === "finishing");
  const busy = computed(() =>
    phase.value === "starting" || phase.value === "running" || phase.value === "reconnecting" || phase.value === "finishing",
  );
  const finished = computed(() => TERMINAL_STATE.includes(phase.value));

  function clearTimer(): void {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  }

  function stop(): void {
    stopped = true;
    clearTimer();
  }

  function reset(): void {
    stop();
    phase.value = "idle";
    current.value = null;
    record.value = null;
    error.value = "";
    updateId.value = "";
    target.value = "";
    startedAt.value = 0;
    deadline.value = 0;
  }

  function expired(): boolean {
    return deadline.value > 0 && now() >= deadline.value;
  }

  function timedOut(): void {
    stop();
    phase.value = "timeout";
    error.value = "面板未在 5 分钟内恢复";
  }

  function handleUnauthorized(cause: unknown): boolean {
    if (cause instanceof ApiError && cause.status === 401) {
      stop();
      phase.value = "idle";
      error.value = "登录状态已失效，请重新登录后查看更新结果";
      onUnauthorized();
      return true;
    }
    return false;
  }

  function pickState(status: PanelStatus | null | undefined): UpdateState | null {
    const state = status?.current ?? null;
    if (!state) return null;
    if (updateId.value && state.id && state.id !== updateId.value) return null;
    return state;
  }

  async function loadRecord(): Promise<void> {
    try {
      const history = await getHistory(50);
      const records = Array.isArray(history?.records) ? history.records : [];
      record.value =
        records.find((item) => item.id === updateId.value) ??
        records.find((item) => item.to === target.value && item.result === current.value?.phase) ??
        null;
    } catch {
      // 历史读取失败不影响最终状态：current 里已经有结果与错误原因。
    }
  }

  async function pollOnce(): Promise<void> {
    if (stopped) return;
    if (expired()) {
      timedOut();
      return;
    }
    try {
      const status = await getStatus();
      if (stopped) return;
      const state = pickState(status);
      if (state) {
        current.value = state;
        target.value = state.to || target.value;
      }
      if (state && isTerminalPhase(state.phase)) {
        phase.value = "finishing";
        await finish();
        return;
      }
      schedulePoll();
    } catch (cause) {
      if (stopped) return;
      if (handleUnauthorized(cause)) return;
      // 面板重启时请求会失败；改为探测 /healthz。
      phase.value = "reconnecting";
      if (!deadline.value) deadline.value = now() + timeoutMs;
      scheduleHealth();
    }
  }

  async function healthOnce(): Promise<void> {
    if (stopped) return;
    if (expired()) {
      timedOut();
      return;
    }
    let healthy: HealthSnapshot | null = null;
    try {
      healthy = await probeHealth(healthUrl());
    } catch {
      healthy = null;
    }
    if (stopped) return;
    if (healthy?.ok) {
      phase.value = "finishing";
      await finish(healthy.version);
      return;
    }
    if (expired()) {
      timedOut();
      return;
    }
    scheduleHealth();
  }

  async function finish(healthVersion?: string): Promise<void> {
    clearTimer();
    let version = healthVersion ?? "";
    if (!version) {
      try {
        const health = await probeHealth(healthUrl());
        if (health.ok) version = health.version;
      } catch {
        // 健康检查失败时仍然读取历史展示结果。
      }
    }
    // 新面板已提供新前端：刷新后再展示结果（Requirement 12.7）。
    try {
      const status = await getStatus();
      const state = pickState(status);
      if (state) current.value = state;
    } catch (cause) {
      if (handleUnauthorized(cause)) return;
    }
    await loadRecord();
    stopped = true;
    phase.value = "done";
    const initial = (options.initialVersion ?? "").trim();
    if (initial && version && version !== initial) {
      reload();
    }
  }

  function schedulePoll(delay = pollIntervalMs): void {
    clearTimer();
    if (stopped) return;
    timer = setTimeout(() => void pollOnce(), delay);
  }

  function scheduleHealth(delay = healthIntervalMs): void {
    clearTimer();
    if (stopped) return;
    timer = setTimeout(() => void healthOnce(), delay);
  }

  /** 页面加载时接管一个已经在进行的更新，继续轮询它的进度。 */
  function attach(state: UpdateState | null | undefined): void {
    if (!state || busy.value || finished.value) return;
    reset();
    stopped = false;
    updateId.value = state.id;
    current.value = state;
    target.value = state.to;
    startedAt.value = now();
    if (isTerminalPhase(state.phase)) {
      phase.value = "finishing";
      void finish();
      return;
    }
    phase.value = "running";
    schedulePoll();
  }

  async function start(version: string): Promise<void> {
    if (busy.value) return;
    reset();
    stopped = false;
    phase.value = "starting";
    target.value = version;
    startedAt.value = now();
    deadline.value = 0;
    try {
      const response = await apply(version, options.csrfToken?.() ?? null);
      if (stopped) return;
      updateId.value = response?.updateId ?? "";
      current.value = response?.state ?? null;
      if (current.value && isTerminalPhase(current.value.phase)) {
        phase.value = "finishing";
        await finish();
        return;
      }
      phase.value = "running";
      schedulePoll(0);
    } catch (cause) {
      if (stopped) return;
      if (handleUnauthorized(cause)) return;
      // 409 E_UPDATE_IN_PROGRESS 附带当前更新：直接接管进度而不是报错。
      if (cause instanceof ApiError && cause.code === "E_UPDATE_IN_PROGRESS") {
        const state = cause.details?.state as UpdateState | undefined;
        if (state) {
          attach(state);
          return;
        }
      }
      error.value = apiErrorMessage(cause);
      phase.value = "idle";
    }
  }

  /**
   * 接管外部触发（例如离线安装包上传 POST /system/update/upload）返回的 202 更新任务。
   * 与 attach 不同：如果上一次更新已结束（如在线下载失败），adopt 会清理旧结果并开始轮询新任务。
   */
  function adopt(response: ApplyUpdateResponse | null | undefined): void {
    const state = response?.state ?? null;
    if (!state || busy.value) return;
    reset();
    stopped = false;
    updateId.value = response?.updateId || state.id || "";
    current.value = state;
    target.value = state.to || "";
    startedAt.value = now();
    deadline.value = 0;
    if (isTerminalPhase(state.phase)) {
      phase.value = "finishing";
      void finish();
      return;
    }
    phase.value = "running";
    schedulePoll(0);
  }

  return {
    phase,
    current,
    record,
    error,
    updateId,
    target,
    starting,
    running,
    reconnecting,
    finishing,
    busy,
    finished,
    attach,
    adopt,
    start,
    reset,
    stop,
  };
}
