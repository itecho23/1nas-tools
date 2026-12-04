/**
 * 「软件更新」的中文文案映射（Requirement 12.1、13.4、13.5）。
 *
 * 后端返回 phase / reason / result 等等级枚举值，页面只通过这里转换，
 * 避免同一状态在不同位置出现不同说法。
 */

/** 界面上统一使用的三个操作名称（Requirement 12.1）。 */
export const UPDATE_ACTIONS = {
  check: "检查更新",
  apply: "立即更新",
  auto: "自动更新",
} as const;

export type UpdateAction = (typeof UPDATE_ACTIONS)[keyof typeof UPDATE_ACTIONS];

/** 更新状态机的全部阶段（idle 仅前端使用）。 */
export const UPDATE_PHASES = [
  "starting",
  "downloading",
  "verifying",
  "pulling",
  "installing",
  "restarting",
  "recreating",
  "health",
  "rolling_back",
  "succeeded",
  "rolled_back",
  "failed",
] as const;

export type UpdatePhase = (typeof UPDATE_PHASES)[number];

const TERMINAL_PHASES: ReadonlySet<string> = new Set(["succeeded", "rolled_back", "failed"]);

/** current.phase 是否已经结束（succeeded / rolled_back / failed）。 */
export function isTerminalPhase(phase?: string): boolean {
  return typeof phase === "string" && TERMINAL_PHASES.has(phase);
}

const PHASE_TEXT: Record<string, string> = {
  starting: "正在准备更新",
  downloading: "正在下载安装包",
  verifying: "正在校验安装包",
  pulling: "正在拉取新镜像",
  installing: "正在安装新版本",
  restarting: "正在重启面板",
  recreating: "正在重建面板容器",
  health: "正在检查面板状态",
  rolling_back: "正在回滚到原版本",
  succeeded: "更新成功",
  rolled_back: "更新失败，已回滚",
  failed: "更新失败",
};

/** 进度步骤条：下载 → 校验 → 安装/拉取 → 重启 → 健康检查。 */
export const UPDATE_STEPS = [
  { id: "download", label: "下载" },
  { id: "verify", label: "校验" },
  { id: "install", label: "安装" },
  { id: "restart", label: "重启" },
  { id: "health", label: "健康检查" },
] as const;

/** 把后端 phase 映射到步骤条位置（0 起）；终结或回滚时返回步骤总数。 */
export function phaseStepIndex(phase?: string): number {
  switch (phase) {
    case "starting":
    case "downloading":
      return 0;
    case "verifying":
      return 1;
    case "pulling":
    case "installing":
    case "recreating":
      return 2;
    case "restarting":
      return 3;
    case "health":
      return 4;
    case "succeeded":
      return UPDATE_STEPS.length;
    default:
      return 0;
  }
}

export function phaseText(phase?: string): string {
  if (!phase) return "更新中";
  return PHASE_TEXT[phase] ?? phase;
}

const REASON_TEXT: Record<string, string> = {
  outside_window: "当前不在维护时段内",
  disabled: "自动更新未开启",
  no_update: "已是最新版本",
  prerelease: "只自动更新正式版，跳过预发布版本",
  major_change: "主版本更新需要手动确认，请点击「立即更新」",
  paused_after_failure: "该版本的自动更新在上次失败后已暂停，请手动重试",
  unavailable: "当前环境不支持立即更新",
  in_progress: "已有更新正在进行",
};

/** 自动更新判定原因（PanelStatus.autoUpdate.reason）→ 中文；未知值原样返回。 */
export function reasonText(reason?: string): string {
  if (!reason) return "";
  return REASON_TEXT[reason] ?? reason;
}

/**
 * 自动更新判定结果的一句话说明。暂停于上次失败时附上失败原因
 * （PanelStatus.autoUpdate.failedError，Requirement 13.5）。
 */
export function autoUpdateReasonText(reason?: string, failedError?: string): string {
  const text = reasonText(reason);
  const detail = (failedError ?? "").trim();
  if (reason === "paused_after_failure" && detail) return `${text}：${detail}`;
  return text;
}

const RESULT_TEXT: Record<string, string> = {
  succeeded: "成功",
  rolled_back: "已回滚",
  failed: "失败",
};

/** 更新记录结果 → 中文；未知值原样返回。 */
export function resultText(result?: string): string {
  if (!result) return "—";
  return RESULT_TEXT[result] ?? result;
}

const TRIGGER_TEXT: Record<string, string> = {
  manual: "手动",
  auto: "自动",
};

/** 触发方式 → 中文。 */
export function triggerText(trigger?: string): string {
  if (!trigger) return "—";
  return TRIGGER_TEXT[trigger] ?? trigger;
}

const MODE_TEXT: Record<string, string> = {
  docker: "Docker 安装",
  native: "直接安装",
};

/** 部署方式 → 中文。 */
export function installModeText(mode?: string): string {
  if (!mode) return "—";
  return MODE_TEXT[mode] ?? mode;
}

/** 更新结果的一句话结论。 */
export function updateResultText(result?: string, to?: string): string {
  switch (result) {
    case "succeeded":
      return to ? `已更新到 ${to}` : "更新成功";
    case "rolled_back":
      return "更新失败，已恢复到原版本";
    case "failed":
      return "更新失败，当前版本保持不变";
    default:
      return "更新已结束";
  }
}
