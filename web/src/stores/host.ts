import { reactive } from "vue";
import {
  ApiError,
  apiErrorMessage,
  apiRequest,
  listInstances,
  listTasks,
  type DoctorReport,
  type HostCapabilities,
  type InstanceDetail,
  type InstanceListResponse,
  type Task,
} from "@/api/client";

export interface NetworkPoint {
  rx: number;
  tx: number;
  /** 采样时间（ms）；未知时省略，UI 按均匀间隔绘制。 */
  at?: number;
}

export const NETWORK_HISTORY_LIMIT = 20;

/** 实例列表的读取状态：区分「尚未读取 / 读取成功 / 读取失败 / 面板不支持」，避免把未知当成「没有应用」。 */
export type InstancesStatus = "idle" | "ready" | "error" | "unsupported";

export const hostState = reactive({
  host: null as HostCapabilities | null,
  instances: [] as InstanceDetail[],
  hiddenExternalCount: 0,
  doctor: null as DoctorReport | null,
  doctorLoading: false,
  doctorError: "",
  recentTasks: [] as Task[],
  tasksLoaded: false,
  tasksError: "",
  networkHistory: [] as NetworkPoint[],
  networkHistoryLimit: NETWORK_HISTORY_LIMIT,
  loading: false,
  error: "",
  errorCode: "",
  errorStatus: 0,
  instancesAvailable: true,
  instancesStatus: "idle" as InstancesStatus,
  lastUpdated: "",
});

function pushNetworkSample(host: HostCapabilities | null) {
  const net = host?.network;
  if (!net || !net.available) return;
  const rx = Number.isFinite(net.rxBytesPerSec) && net.rxBytesPerSec > 0 ? net.rxBytesPerSec : 0;
  const tx = Number.isFinite(net.txBytesPerSec) && net.txBytesPerSec > 0 ? net.txBytesPerSec : 0;
  hostState.networkHistory.push({ rx, tx, at: Date.now() });
  if (hostState.networkHistory.length > NETWORK_HISTORY_LIMIT) {
    hostState.networkHistory.splice(0, hostState.networkHistory.length - NETWORK_HISTORY_LIMIT);
  }
}

let metricsInFlight = false;
let tasksInFlight = false;
let doctorInFlight = false;

/** 按需重新执行后端系统体检（/doctor/checks）。 */
export async function refreshDoctorReport(): Promise<DoctorReport | null> {
  if (doctorInFlight) return hostState.doctor;
  doctorInFlight = true;
  hostState.doctorLoading = true;
  hostState.doctorError = "";
  try {
    const report = await apiRequest<DoctorReport>("/doctor/checks");
    hostState.doctor = report;
    return report;
  } catch (error) {
    hostState.doctorError = apiErrorMessage(error);
    return null;
  } finally {
    hostState.doctorLoading = false;
    doctorInFlight = false;
  }
}

/** 按需拉取最近任务列表（仅在任务小组件开启或手动刷新时调用）。 */
export async function refreshRecentTasks(limit = 6): Promise<void> {
  if (tasksInFlight) return;
  tasksInFlight = true;
  try {
    const response = await listTasks({ limit });
    hostState.recentTasks = response.tasks ?? [];
    hostState.tasksLoaded = true;
    hostState.tasksError = "";
  } catch (error) {
    hostState.tasksLoaded = true;
    hostState.tasksError = apiErrorMessage(error);
  } finally {
    tasksInFlight = false;
  }
}

/** 轻量实时轮询：只刷新 /host 获取最新 CPU%、内存、Docker 状态与实时网速。 */
export async function refreshHostMetrics(): Promise<void> {
  if (metricsInFlight || hostState.loading) return;
  metricsInFlight = true;
  try {
    const snapshot = await apiRequest<HostCapabilities>("/host");
    hostState.host = snapshot;
    hostState.error = "";
    hostState.errorCode = "";
    hostState.errorStatus = 0;
    pushNetworkSample(snapshot);
    hostState.lastUpdated = new Date().toISOString();
  } catch (error) {
    // 会话失效（401）立即提示重新登录，其余临时抖动等待完整刷新处理。
    if (error instanceof ApiError && error.status === 401) {
      hostState.error = apiErrorMessage(error);
      hostState.errorCode = error.code;
      hostState.errorStatus = error.status;
    }
  } finally {
    metricsInFlight = false;
  }
}

export async function refreshInstances(options: { includeHidden?: boolean } = {}): Promise<void> {
  try {
    const response = await listInstances(options);
    hostState.instances = response.instances ?? [];
    hostState.hiddenExternalCount = response.hiddenExternalCount ?? 0;
    hostState.instancesAvailable = true;
    hostState.instancesStatus = "ready";
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) {
      hostState.instances = [];
      hostState.hiddenExternalCount = 0;
      hostState.instancesAvailable = false;
      hostState.instancesStatus = "unsupported";
      return;
    }
    hostState.instancesStatus = "error";
    throw error;
  }
}

export async function refreshHostData(): Promise<void> {
  if (hostState.loading) return;
  hostState.loading = true;
  hostState.error = "";
  hostState.errorCode = "";
  hostState.errorStatus = 0;
  const [hostResult, instancesResult, doctorResult] = await Promise.allSettled([
    apiRequest<HostCapabilities>("/host"),
    apiRequest<InstanceListResponse>("/instances"),
    apiRequest<DoctorReport>("/doctor/checks"),
  ]);
  if (hostResult.status === "fulfilled") {
    hostState.host = hostResult.value;
    pushNetworkSample(hostResult.value);
  } else {
    hostState.error = apiErrorMessage(hostResult.reason);
    if (hostResult.reason instanceof ApiError) {
      hostState.errorCode = hostResult.reason.code;
      hostState.errorStatus = hostResult.reason.status;
    }
  }
  if (instancesResult.status === "fulfilled") {
    hostState.instances = instancesResult.value.instances ?? [];
    hostState.hiddenExternalCount = instancesResult.value.hiddenExternalCount ?? 0;
    hostState.instancesAvailable = true;
    hostState.instancesStatus = "ready";
  } else if (instancesResult.reason instanceof ApiError && instancesResult.reason.status === 404) {
    // Older panel builds may not expose the instances API yet; keep the empty
    // state honest instead of surfacing a scary runtime error.
    hostState.instances = [];
    hostState.hiddenExternalCount = 0;
    hostState.instancesAvailable = false;
    hostState.instancesStatus = "unsupported";
  } else {
    hostState.instancesStatus = "error";
    if (!hostState.error) {
      hostState.error = apiErrorMessage(instancesResult.reason);
      if (instancesResult.reason instanceof ApiError) {
        hostState.errorCode = instancesResult.reason.code;
        hostState.errorStatus = instancesResult.reason.status;
      }
    }
  }
  if (doctorResult.status === "fulfilled") {
    hostState.doctor = doctorResult.value;
    hostState.doctorError = "";
  } else {
    hostState.doctorError = apiErrorMessage(doctorResult.reason);
  }
  hostState.lastUpdated = new Date().toISOString();
  hostState.loading = false;
}

export function resetHostState(): void {
  hostState.host = null;
  hostState.instances = [];
  hostState.hiddenExternalCount = 0;
  hostState.doctor = null;
  hostState.doctorLoading = false;
  hostState.doctorError = "";
  hostState.recentTasks = [];
  hostState.tasksLoaded = false;
  hostState.tasksError = "";
  hostState.networkHistory = [];
  hostState.error = "";
  hostState.errorCode = "";
  hostState.errorStatus = 0;
  hostState.instancesAvailable = true;
  hostState.instancesStatus = "idle";
  hostState.lastUpdated = "";
}