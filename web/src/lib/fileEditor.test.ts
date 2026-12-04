import { describe, expect, it } from "vitest";
import {
  applyLineEnding,
  autoIndentOnEnter,
  countLines,
  cursorPosition,
  detectFileLanguage,
  detectLineEnding,
  findMatches,
  formatJson,
  indentSelection,
  isEditableEntry,
  isEditableFilename,
  normalizeToLF,
  outdentSelection,
  utf8ByteLength,
  validateJson,
} from "./fileEditor";

describe("isEditableFilename & isEditableEntry", () => {
  it("recognizes common editable text, config, script, and code files", () => {
    const allowed = [
      "notes.txt",
      "config.json",
      "worker.py",
      "compose.yaml",
      "docker-compose.yml",
      "README.md",
      "settings.toml",
      "nginx.conf",
      ".env",
      ".env.production",
      "Dockerfile",
      "Dockerfile.release",
      "Makefile",
      "config.yaml.example",
      "settings.json.bak",
      "deploy.sh",
      "App.vue",
      "main.go",
    ];
    for (const name of allowed) {
      expect(isEditableFilename(name), name).toBe(true);
    }
  });

  it("rejects binary, media, archive, pdf, and unknown extensionless files", () => {
    const blocked = [
      "",
      ".",
      "..",
      "photo.png",
      "movie.mp4",
      "backup.tar.gz",
      "report.pdf",
      "panel.db",
      "db.sqlite.bak",
      "1nas-tools",
      "music.flac",
    ];
    for (const name of blocked) {
      expect(isEditableFilename(name), name).toBe(false);
    }
  });

  it("respects backend editable flag on FileEntry and always blocks directories", () => {
    expect(isEditableEntry({ name: "notes.txt", isDir: true, type: "dir", editable: true })).toBe(false);
    expect(isEditableEntry({ name: "custom", isDir: false, type: "file", editable: true })).toBe(true);
    expect(isEditableEntry({ name: "notes.txt", isDir: false, type: "file", editable: false })).toBe(false);
    expect(isEditableEntry({ name: "app.yaml", isDir: false, type: "file" })).toBe(true);
    expect(isEditableEntry({ name: "photo.jpg", isDir: false, type: "file" })).toBe(false);
  });
});

describe("detectFileLanguage", () => {
  it("detects JSON, YAML, Python, TXT, and wrapper templates", () => {
    expect(detectFileLanguage("settings.json")).toMatchObject({ id: "json", isJson: true, isCode: true, indentSize: 2, defaultWrap: false });
    expect(detectFileLanguage("docker-compose.yaml.example")).toMatchObject({ id: "yaml", isCode: true, indentSize: 2 });
    expect(detectFileLanguage("script.py")).toMatchObject({ id: "python", isCode: true, indentSize: 4 });
    expect(detectFileLanguage("readme.txt")).toMatchObject({ id: "text", isCode: false, defaultWrap: true });
    expect(detectFileLanguage("Dockerfile.release")).toMatchObject({ id: "dockerfile", isCode: true });
  });
});

describe("line endings, utf8 length, and cursor helpers", () => {
  it("detects, normalizes, and reapplies LF and CRLF", () => {
    expect(detectLineEnding("a\r\nb\r\n")).toBe("CRLF");
    expect(detectLineEnding("a\nb\n")).toBe("LF");
    expect(normalizeToLF("a\r\nb\r\n")).toBe("a\nb\n");
    expect(applyLineEnding("a\nb\n", "CRLF")).toBe("a\r\nb\r\n");
    expect(applyLineEnding("a\r\nb\r\n", "LF")).toBe("a\nb\n");
  });

  it("counts utf8 bytes, lines, and 1-based cursor line/column", () => {
    expect(utf8ByteLength("你好")).toBe(6);
    expect(countLines("")).toBe(1);
    expect(countLines("a\nb\nc")).toBe(3);
    expect(cursorPosition("abc\ndef\nghi", 0)).toEqual({ line: 1, column: 1 });
    expect(cursorPosition("abc\ndef\nghi", 6)).toEqual({ line: 2, column: 3 });
    expect(cursorPosition("abc\ndef\nghi", 99)).toEqual({ line: 3, column: 4 });
  });
});

describe("indentation & auto-indent", () => {
  it("indents single cursor and multi-line selections", () => {
    expect(indentSelection("abc", 1, 1, 2)).toEqual({ value: "a  bc", selectionStart: 3, selectionEnd: 3 });
    expect(indentSelection("line1\nline2\nline3", 2, 10, 2)).toEqual({
      value: "  line1\n  line2\nline3",
      selectionStart: 4,
      selectionEnd: 14,
    });
  });

  it("outdents spaces and tabs across lines", () => {
    expect(outdentSelection("  line1\n\tline2\nline3", 2, 12, 2)).toEqual({
      value: "line1\nline2\nline3",
      selectionStart: 0,
      selectionEnd: 9,
    });
  });

  it("auto-indents on Enter for python, yaml, json, and plain text", () => {
    expect(autoIndentOnEnter("def foo():", 10, 10, 4, "python")).toEqual({
      value: "def foo():\n    ",
      selectionStart: 15,
      selectionEnd: 15,
    });
    expect(autoIndentOnEnter("services:\n  web:", 16, 16, 2, "yaml")).toEqual({
      value: "services:\n  web:\n    ",
      selectionStart: 21,
      selectionEnd: 21,
    });
    expect(autoIndentOnEnter("  {", 3, 3, 2, "json")).toEqual({
      value: "  {\n    ",
      selectionStart: 8,
      selectionEnd: 8,
    });
    expect(autoIndentOnEnter("  hello:", 8, 8, 2, "text")).toEqual({
      value: "  hello:\n  ",
      selectionStart: 11,
      selectionEnd: 11,
    });
  });
});

describe("JSON validation, formatting, and search", () => {
  it("validates and formats JSON", () => {
    expect(validateJson('{"a":1}')).toEqual({ ok: true });
    expect(validateJson('{"a":}')).toMatchObject({ ok: false });

    expect(formatJson('{"a":1,"b":[2,3]}\n', 2)).toEqual({
      ok: true,
      formatted: '{\n  "a": 1,\n  "b": [\n    2,\n    3\n  ]\n}\n',
    });
    expect(formatJson("{bad")).toMatchObject({ ok: false });
  });

  it("finds case-insensitive and case-sensitive matches", () => {
    expect(findMatches("Foo bar foo FOO", "foo", false)).toEqual([
      { start: 0, end: 3 },
      { start: 8, end: 11 },
      { start: 12, end: 15 },
    ]);
    expect(findMatches("Foo bar foo FOO", "foo", true)).toEqual([{ start: 8, end: 11 }]);
    expect(findMatches("abc", "", false)).toEqual([]);
  });
});
