import { describe, expect, it } from "vitest";
import type { InstanceDetail } from "@/api/client";
import {
  isExternalInstance,
  isLoopbackBindIP,
  resolveInstanceWebTarget,
  shouldShowOnDesktop,
  validateExternalWebUrl,
} from "./externalInstances";

function makeExternal(overrides: Partial<InstanceDetail> = {}): InstanceDetail {
  return {
    id: "ext_1234567890abcdef",
    appId: "gitea",
    templateVersion: "1.22.6",
    name: "gitea",
    status: "running",
    createdAt: "2026-12-04T00:00:00Z",
    ports: [],
    mounts: [],
    secretKeys: [],
    source: "external",
    external: {
      kind: "container",
      groupKey: "container:gitea",
      defaultName: "gitea",
      image: "gitea/gitea:1.22.6",
      containerCount: 1,
      containers: [],
      showDesktopMode: -1,
      showOnDesktop: false,
      hidden: false,
    },
    ...overrides,
  };
}

describe("externalInstances helpers", () => {
  it("identifies external instances and loopback bind IPs", () => {
    expect(isExternalInstance(makeExternal())).toBe(true);
    expect(isExternalInstance(makeExternal({ source: "builtin", external: undefined }))).toBe(false);

    expect(isLoopbackBindIP("127.0.0.1")).toBe(true);
    expect(isLoopbackBindIP("::1")).toBe(true);
    expect(isLoopbackBindIP("localhost")).toBe(true);
    expect(isLoopbackBindIP("0.0.0.0")).toBe(false);
    expect(isLoopbackBindIP("")).toBe(false);
  });

  it("applies desktop visibility rules correctly", () => {
    expect(shouldShowOnDesktop(makeExternal({ source: "builtin", external: undefined }))).toBe(true);
    expect(shouldShowOnDesktop(makeExternal())).toBe(false);
    expect(
      shouldShowOnDesktop(
        makeExternal({
          external: {
            kind: "container",
            groupKey: "container:gitea",
            defaultName: "gitea",
            image: "gitea/gitea:1.22.6",
            containerCount: 1,
            containers: [],
            showDesktopMode: -1,
            showOnDesktop: true,
            hidden: false,
          },
        }),
      ),
    ).toBe(true);
    expect(
      shouldShowOnDesktop(
        makeExternal({
          external: {
            kind: "container",
            groupKey: "container:gitea",
            defaultName: "gitea",
            image: "gitea/gitea:1.22.6",
            containerCount: 1,
            containers: [],
            showDesktopMode: 1,
            showOnDesktop: true,
            hidden: true,
          },
        }),
      ),
    ).toBe(false);
  });

  it("resolves custom URL, reachable port, and loopback-only ports", () => {
    const loopbackOnly = makeExternal({
      ports: [{ instanceId: "ext_1", name: "web", hostPort: 30300, containerPort: 3000, protocol: "tcp", bindIp: "127.0.0.1" }],
    });
    expect(resolveInstanceWebTarget(loopbackOnly, "122.51.87.74")).toMatchObject({
      url: "",
      loopbackOnly: true,
    });

    const withCustomUrl = makeExternal({
      ports: loopbackOnly.ports,
      external: { ...loopbackOnly.external!, webUrl: "https://git.example.com" },
    });
    expect(resolveInstanceWebTarget(withCustomUrl, "122.51.87.74")).toEqual({
      url: "https://git.example.com",
      loopbackOnly: false,
    });

    const publicPort = makeExternal({
      ports: [
        { instanceId: "ext_1", name: "local", hostPort: 30300, containerPort: 3000, protocol: "tcp", bindIp: "127.0.0.1" },
        { instanceId: "ext_1", name: "http", hostPort: 8080, containerPort: 80, protocol: "tcp", bindIp: "0.0.0.0" },
      ],
    });
    expect(resolveInstanceWebTarget(publicPort, "122.51.87.74")).toMatchObject({
      url: "http://122.51.87.74:8080",
      loopbackOnly: false,
    });
  });

  it("validates custom external Web URLs", () => {
    expect(validateExternalWebUrl("")).toBe("");
    expect(validateExternalWebUrl("https://git.example.com")).toBe("");
    expect(validateExternalWebUrl("http://192.168.1.10:3000")).toBe("");
    expect(validateExternalWebUrl("javascript:alert(1)")).not.toBe("");
    expect(validateExternalWebUrl("not-a-url")).not.toBe("");
  });
});
