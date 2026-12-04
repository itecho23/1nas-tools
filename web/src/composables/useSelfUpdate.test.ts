import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useSelfUpdate } from "./useSelfUpdate";

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function state(phase: string, id = "u1", to = "0.5.0") {
  return {
    id,
    mode: "native",
    trigger: "manual",
    from: "0.4.0",
    to,
    phase,
    startedAt: "2026-12-01T10:00:00Z",
    heartbeatAt: "2026-12-01T10:00:02Z",
  };
}

function record(result: string, id = "u1", to = "0.5.0") {
  return {
    id,
    mode: "native",
    trigger: "manual",
    from: "0.4.0",
    to,
    result,
    startedAt: "2026-12-01T10:00:00Z",
    finishedAt: "2026-12-01T10:01:00Z",
  };
}

describe("useSelfUpdate", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("follows 202 → poll → connection failure → /healthz recovery → result", async () => {
    let statusCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/system/update/apply")) {
        return json({ updateId: "u1", state: state("starting") }, 202);
      }
      if (url.includes("/system/update/history")) {
        return json({ records: [record("succeeded")], total: 1 });
      }
      if (url.endsWith("/system/update")) {
        statusCalls += 1;
        if (statusCalls === 1) return json({ current: state("pulling") });
        if (statusCalls === 2) throw new TypeError("Failed to fetch");
        return json({ current: state("succeeded") });
      }
      if (url.endsWith("/healthz")) {
        return json({ status: "ok", version: "0.5.0" });
      }
      throw new Error(`unexpected fetch: ${url}`);
    });
    vi.stubGlobal("fetch", fetchMock);

    const reload = vi.fn();
    const onUnauthorized = vi.fn();
    const update = useSelfUpdate({ initialVersion: "0.4.0", reload, onUnauthorized });

    await update.start("0.5.0");
    expect(update.phase.value).toBe("running");
    expect(update.updateId.value).toBe("u1");

    await vi.advanceTimersByTimeAsync(0);
    expect(update.current.value?.phase).toBe("pulling");
    expect(update.phase.value).toBe("running");

    // 下一次轮询失败 → reconnecting，改为探测 /healthz。
    await vi.advanceTimersByTimeAsync(2000);
    expect(update.phase.value).toBe("reconnecting");

    // /healthz 200 → finishing → 读取状态与历史 → done。
    await vi.advanceTimersByTimeAsync(3000);
    expect(update.phase.value).toBe("done");
    expect(update.record.value?.result).toBe("succeeded");
    expect(update.current.value?.phase).toBe("succeeded");
    expect(reload).toHaveBeenCalledTimes(1);
    expect(onUnauthorized).not.toHaveBeenCalled();
  });

  it("stops and redirects to login on 401", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ error: { code: "E_UNAUTHORIZED", message: "未登录" } }, 401)),
    );
    const onUnauthorized = vi.fn();
    const update = useSelfUpdate({ initialVersion: "0.4.0", onUnauthorized });

    await update.start("0.5.0");

    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(update.phase.value).toBe("idle");
    expect(update.error.value).toContain("登录状态已失效");
  });

  it("enters timeout when the panel never recovers within 5 minutes", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith("/system/update/apply")) {
          return json({ updateId: "u1", state: state("starting") }, 202);
        }
        // 面板重启中：/system/update 与 /healthz 都连接失败。
        throw new TypeError("Failed to fetch");
      }),
    );
    const update = useSelfUpdate({ initialVersion: "0.4.0", onUnauthorized: vi.fn() });

    await update.start("0.5.0");
    await vi.advanceTimersByTimeAsync(0);
    expect(update.phase.value).toBe("reconnecting");

    // 3 秒一次的 /healthz 探测持续 5 分钟；之后任一探测命中超时。
    await vi.advanceTimersByTimeAsync(5 * 60_000 + 10_000);

    expect(update.phase.value).toBe("timeout");
    expect(update.error.value).toContain("5 分钟");
  });

  it("finishes directly when a poll already reports a terminal phase", async () => {
    let statusCalls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith("/system/update/apply")) {
          return json({ updateId: "u1", state: state("starting") }, 202);
        }
        if (url.includes("/system/update/history")) {
          return json({ records: [record("rolled_back")] });
        }
        if (url.endsWith("/system/update")) {
          statusCalls += 1;
          return json({ current: statusCalls === 1 ? state("rolling_back") : state("rolled_back") });
        }
        if (url.endsWith("/healthz")) return json({ status: "ok", version: "0.4.0" });
        throw new Error(`unexpected fetch: ${url}`);
      }),
    );
    const reload = vi.fn();
    const update = useSelfUpdate({ initialVersion: "0.4.0", reload, onUnauthorized: vi.fn() });

    await update.start("0.5.0");
    await vi.advanceTimersByTimeAsync(0);
    expect(update.phase.value).toBe("running");

    await vi.advanceTimersByTimeAsync(2000);
    expect(update.phase.value).toBe("done");
    expect(update.record.value?.result).toBe("rolled_back");
    // 版本没有变化（回滚）时不刷新页面。
    expect(reload).not.toHaveBeenCalled();
  });

  it("adopts a fallback upload response even after a previous update failed", async () => {
    let stage: "failed" | "upload-verifying" | "upload-done" = "failed";
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith("/system/update/apply")) {
          return json({ updateId: "u-fail", state: state("starting", "u-fail", "0.5.0") }, 202);
        }
        if (url.includes("/system/update/history")) {
          if (stage === "failed") return json({ records: [record("failed", "u-fail", "0.5.0")] });
          return json({ records: [record("succeeded", "u-upload", "0.5.0")] });
        }
        if (url.endsWith("/system/update")) {
          if (stage === "failed") return json({ current: state("failed", "u-fail", "0.5.0") });
          if (stage === "upload-verifying") {
            stage = "upload-done";
            return json({ current: state("verifying", "u-upload", "0.5.0") });
          }
          return json({ current: state("succeeded", "u-upload", "0.5.0") });
        }
        if (url.endsWith("/healthz")) {
          return json({ status: "ok", version: stage === "failed" ? "0.4.0" : "0.5.0" });
        }
        throw new Error(`unexpected fetch: ${url}`);
      }),
    );

    const reload = vi.fn();
    const update = useSelfUpdate({ initialVersion: "0.4.0", reload, onUnauthorized: vi.fn() });

    // 先触发一次在线更新并失败结束（phase === "done"）。
    await update.start("0.5.0");
    await vi.advanceTimersByTimeAsync(0);
    expect(update.phase.value).toBe("done");
    expect(update.current.value?.phase).toBe("failed");
    expect(reload).not.toHaveBeenCalled();

    // 紧接着通过离线上传获得 202 响应，adopt 应清空失败结果并轮询新更新直到成功刷新。
    stage = "upload-verifying";
    update.adopt({ updateId: "u-upload", state: state("starting", "u-upload", "0.5.0") });
    expect(update.phase.value).toBe("running");
    expect(update.updateId.value).toBe("u-upload");

    await vi.advanceTimersByTimeAsync(0);
    expect(update.current.value?.phase).toBe("verifying");

    await vi.advanceTimersByTimeAsync(2000);
    expect(update.phase.value).toBe("done");
    expect(update.current.value?.phase).toBe("succeeded");
    expect(reload).toHaveBeenCalledTimes(1);
  });
});
