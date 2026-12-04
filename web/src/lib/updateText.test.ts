import { describe, expect, it } from "vitest";
import {
  UPDATE_ACTIONS,
  autoUpdateReasonText,
  installModeText,
  isTerminalPhase,
  phaseStepIndex,
  phaseText,
  reasonText,
  resultText,
  triggerText,
  updateResultText,
} from "./updateText";

describe("updateText", () => {
  it("uses the agreed action names", () => {
    expect(UPDATE_ACTIONS).toEqual({ check: "检查更新", apply: "立即更新", auto: "自动更新" });
  });

  it("maps every phase to Chinese text", () => {
    expect(phaseText("unknown_phase")).toBe("unknown_phase");
    expect(phaseText("downloading")).toBe("正在下载安装包");
    expect(phaseText("pulling")).toBe("正在拉取新镜像");
    expect(phaseText("recreating")).toBe("正在重建面板容器");
    expect(phaseText("rolling_back")).toBe("正在回滚到原版本");
    expect(phaseText()).toBe("更新中");
  });

  it("maps auto-update skip reasons", () => {
    expect(reasonText("outside_window")).toBe("当前不在维护时段内");
    expect(reasonText("major_change")).toContain("立即更新");
    expect(reasonText("paused_after_failure")).toContain("暂停");
    expect(reasonText("custom_backend_text")).toBe("custom_backend_text");
    expect(reasonText()).toBe("");
  });

  it("shows the failure reason when auto update is paused (Requirement 13.5)", () => {
    expect(autoUpdateReasonText("paused_after_failure", "健康检查 60 秒内未通过")).toBe(
      "该版本的自动更新在上次失败后已暂停，请手动重试：健康检查 60 秒内未通过",
    );
    expect(autoUpdateReasonText("paused_after_failure")).toContain("暂停");
    expect(autoUpdateReasonText("outside_window", "ignored")).toBe("当前不在维护时段内");
    expect(autoUpdateReasonText()).toBe("");
  });

  it("maps results, triggers and install modes", () => {
    expect(resultText("succeeded")).toBe("成功");
    expect(resultText("rolled_back")).toBe("已回滚");
    expect(resultText("failed")).toBe("失败");
    expect(resultText()).toBe("—");
    expect(triggerText("manual")).toBe("手动");
    expect(triggerText("auto")).toBe("自动");
    expect(installModeText("docker")).toBe("Docker 安装");
    expect(installModeText("native")).toBe("直接安装");
  });

  it("classifies terminal phases and step progress", () => {
    expect(isTerminalPhase("succeeded")).toBe(true);
    expect(isTerminalPhase("rolled_back")).toBe(true);
    expect(isTerminalPhase("failed")).toBe(true);
    expect(isTerminalPhase("pulling")).toBe(false);
    expect(phaseStepIndex("downloading")).toBe(0);
    expect(phaseStepIndex("verifying")).toBe(1);
    expect(phaseStepIndex("pulling")).toBe(2);
    expect(phaseStepIndex("restarting")).toBe(3);
    expect(phaseStepIndex("health")).toBe(4);
    expect(phaseStepIndex("succeeded")).toBe(5);
  });

  it("summarises update results", () => {
    expect(updateResultText("succeeded", "0.4.1")).toBe("已更新到 0.4.1");
    expect(updateResultText("rolled_back")).toBe("更新失败，已恢复到原版本");
    expect(updateResultText("failed")).toBe("更新失败，当前版本保持不变");
  });
});
