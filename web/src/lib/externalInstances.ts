import type { InstanceDetail, InstancePort } from "@/api/client";

export interface InstanceWebTarget {
  url: string;
  loopbackOnly: boolean;
  port?: InstancePort;
}

export function isExternalInstance(instance: InstanceDetail | null | undefined): boolean {
  return instance?.source === "external" || Boolean(instance?.external);
}

export function isLoopbackBindIP(bindIp?: string): boolean {
  const ip = (bindIp ?? "").trim().toLowerCase();
  return ip === "127.0.0.1" || ip === "::1" || ip === "localhost";
}

/**
 * 判定实例是否应展示在桌面主网格（未搜索时）：
 * - 面板托管实例（builtin / custom）始终展示；
 * - 外部容器按后端计算的 showOnDesktop 判定（默认有映射端口或自定义访问地址才上桌面）。
 */
export function shouldShowOnDesktop(instance: InstanceDetail): boolean {
  if (!isExternalInstance(instance)) return true;
  if (instance.external?.hidden) return false;
  if (typeof instance.external?.showOnDesktop === "boolean") return instance.external.showOnDesktop;
  return Boolean(instance.external?.webUrl || instance.ports?.length);
}

/**
 * 解析实例的首选 Web 访问目标，正确识别自定义访问地址与 127.0.0.1 本机监听端口。
 */
export function resolveInstanceWebTarget(instance: InstanceDetail, hostname: string): InstanceWebTarget {
  const customUrl = instance.external?.webUrl?.trim();
  if (customUrl) {
    return { url: customUrl, loopbackOnly: false };
  }
  const ports = instance.ports ?? [];
  if (!ports.length) {
    return { url: "", loopbackOnly: false };
  }
  const reachable = ports.find((port) => !isLoopbackBindIP(port.bindIp));
  if (reachable) {
    const scheme = reachable.protocol === "https" ? "https" : "http";
    return { url: `${scheme}://${hostname}:${reachable.hostPort}`, loopbackOnly: false, port: reachable };
  }
  return { url: "", loopbackOnly: true, port: ports[0] };
}

export function validateExternalWebUrl(raw: string): string {
  const value = raw.trim();
  if (!value) return "";
  try {
    const parsed = new URL(value);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      return "访问地址必须以 http:// 或 https:// 开头";
    }
    if (!parsed.host) return "请输入完整的访问地址";
    return "";
  } catch {
    return "访问地址格式不正确，例如 https://git.example.com";
  }
}
