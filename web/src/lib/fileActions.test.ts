import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ensureZipExtension,
  isZipFilename,
  stripZipExtension,
  suggestExtractDirName,
  suggestZipArchiveName,
  triggerDirectDownload,
  validateSingleName,
} from "./fileActions";

describe("fileActions helpers", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("recognizes and normalizes .zip filenames", () => {
    expect(isZipFilename("backup.zip")).toBe(true);
    expect(isZipFilename("ARCHIVE.ZIP")).toBe(true);
    expect(isZipFilename("notes.txt")).toBe(false);

    expect(ensureZipExtension("demo")).toBe("demo.zip");
    expect(ensureZipExtension("demo.zip")).toBe("demo.zip");
    expect(ensureZipExtension("demo.ZIP")).toBe("demo.ZIP");
    expect(ensureZipExtension("  ")).toBe("");

    expect(stripZipExtension("demo.zip")).toBe("demo");
    expect(stripZipExtension("demo.txt")).toBe("demo.txt");
  });

  it("validates single filenames against unsafe names", () => {
    expect(validateSingleName("config.yaml")).toBe("");
    expect(validateSingleName("   ")).not.toBe("");
    expect(validateSingleName("..")).not.toBe("");
    expect(validateSingleName(".")).not.toBe("");
    expect(validateSingleName(".trash")).not.toBe("");
    expect(validateSingleName("a/b.txt")).not.toBe("");
    expect(validateSingleName("a\\b.txt")).not.toBe("");
  });

  it("suggests clean unique ZIP archive names", () => {
    expect(suggestZipArchiveName([{ name: "report.pdf", isDir: false }], "docs", [])).toBe("report.zip");
    expect(suggestZipArchiveName([{ name: "photos", isDir: true }], "docs", ["photos.zip"])).toBe("photos (2).zip");
    expect(
      suggestZipArchiveName(
        [
          { name: "a.txt", isDir: false },
          { name: "b.txt", isDir: false },
        ],
        "project",
        ["project.zip", "project (2).zip"],
      ),
    ).toBe("project (3).zip");
    expect(
      suggestZipArchiveName(
        [
          { name: "a.txt", isDir: false },
          { name: "b.txt", isDir: false },
        ],
        "文件",
        [],
      ),
    ).toBe("归档.zip");
  });

  it("suggests unique extraction directory names", () => {
    expect(suggestExtractDirName("release.zip", [])).toBe("release");
    expect(suggestExtractDirName("release.zip", ["release", "release (2)"])).toBe("release (3)");
  });

  it("triggers direct in-page download without opening a new tab", () => {
    vi.useFakeTimers();
    const click = vi.fn();
    const remove = vi.fn();
    const link: Record<string, unknown> = {
      href: "",
      download: "",
      rel: "",
      target: "",
      style: { display: "" },
      click,
      remove,
    };
    const appendChild = vi.fn();
    vi.stubGlobal("document", {
      createElement: vi.fn(() => link),
      body: { appendChild },
    });
    vi.stubGlobal("window", {
      setTimeout: globalThis.setTimeout,
    });

    triggerDirectDownload("/api/v1/files/download?root=appdata&path=notes.txt", "notes.txt");

    expect(link.href).toBe("/api/v1/files/download?root=appdata&path=notes.txt");
    expect(link.download).toBe("notes.txt");
    expect(link.target).toBe("");
    expect(appendChild).toHaveBeenCalledWith(link);
    expect(click).toHaveBeenCalledTimes(1);

    vi.runAllTimers();
    expect(remove).toHaveBeenCalledTimes(1);
    vi.useRealTimers();
  });
});
