import type { FileEntry } from "@/api/client";

export type LineEnding = "LF" | "CRLF";

export interface FileLanguageInfo {
  id: string;
  label: string;
  badge: string;
  indentSize: 2 | 4;
  defaultWrap: boolean;
  isJson: boolean;
  isCode: boolean;
}

export interface TextEditResult {
  value: string;
  selectionStart: number;
  selectionEnd: number;
}

export interface TextMatch {
  start: number;
  end: number;
}

export interface JsonValidationResult {
  ok: boolean;
  message?: string;
  line?: number;
  column?: number;
}

const EDITABLE_EXTENSIONS = new Set([
  // Plain text, docs, logs, tables, subtitles
  "txt", "md", "markdown", "mdx", "rst", "log", "out", "csv", "tsv", "nfo", "srt", "vtt", "ass", "sub", "lrc", "tex",
  // Structured data & configuration
  "json", "jsonc", "json5", "jsonl", "ndjson", "yaml", "yml", "toml", "ini", "cfg", "conf", "cnf", "config",
  "properties", "prop", "env", "xml", "xsl", "xslt", "plist", "hcl", "tf", "tfvars", "caddy", "nginx",
  "service", "timer", "socket", "mount", "target", "rules", "list", "sources", "repo", "desktop", "reg", "inf",
  // Programming languages & scripts
  "py", "pyw", "pyi", "sh", "bash", "zsh", "fish", "ksh", "bat", "cmd", "ps1", "psm1",
  "js", "mjs", "cjs", "jsx", "ts", "mts", "cts", "tsx", "vue", "svelte", "astro",
  "go", "mod", "sum", "rs", "c", "h", "cpp", "cc", "cxx", "hpp", "hh", "cs",
  "java", "kt", "kts", "scala", "groovy", "gradle", "rb", "php", "pl", "pm", "lua", "r",
  "sql", "graphql", "gql", "proto", "swift", "dart", "ex", "exs", "erl", "hrl", "zig", "nim",
  "awk", "sed", "vim", "el", "clj", "hs", "ml", "f90", "m",
  // Web & markup
  "html", "htm", "xhtml", "css", "scss", "sass", "less", "svg",
  // Build, templates & diffs
  "mk", "cmake", "dockerfile", "diff", "patch", "tmpl", "tpl",
]);

const EDITABLE_EXACT_NAMES = new Set([
  "dockerfile", "containerfile", "makefile", "gnumakefile",
  "caddyfile", "procfile", "jenkinsfile", "vagrantfile",
  "gemfile", "rakefile", "justfile", "brewfile",
  "readme", "license", "licence", "notice",
  "changelog", "authors", "contributing", "codeowners",
  "crontab", "hosts", "fstab",
  ".env", ".gitignore", ".gitattributes", ".gitconfig",
  ".dockerignore", ".editorconfig", ".npmrc", ".yarnrc",
  ".nvmrc", ".prettierrc", ".eslintrc", ".babelrc",
  ".bashrc", ".zshrc", ".profile", ".bash_profile",
  ".vimrc", ".htaccess", ".htpasswd",
]);

const EDITABLE_WRAPPER_SUFFIXES = [".example", ".sample", ".template", ".dist", ".default", ".bak", ".orig"];

const PLAIN_TEXT_EXTENSIONS = new Set([
  "txt", "md", "markdown", "mdx", "rst", "log", "out", "csv", "tsv", "nfo", "srt", "vtt", "ass", "sub", "lrc", "tex",
]);

function fileBasename(name: string): string {
  const normalized = name.trim().replace(/\\/g, "/");
  const idx = normalized.lastIndexOf("/");
  return idx >= 0 ? normalized.slice(idx + 1) : normalized;
}

function fileExtLower(base: string): string {
  const dot = base.lastIndexOf(".");
  if (dot <= 0 || dot === base.length - 1) return "";
  return base.slice(dot + 1).toLowerCase();
}

function unwrapTemplateName(lower: string): string {
  for (const suffix of EDITABLE_WRAPPER_SUFFIXES) {
    if (lower.endsWith(suffix) && lower.length > suffix.length) {
      return unwrapTemplateName(lower.slice(0, -suffix.length));
    }
  }
  return lower;
}

/** Matches backend files.IsEditableFilename rules. */
export function isEditableFilename(name: string): boolean {
  const base = fileBasename(name);
  if (!base || base === "." || base === "..") return false;
  const lower = base.toLowerCase();
  if (EDITABLE_EXACT_NAMES.has(lower)) return true;
  if (lower.startsWith(".env.") && lower.length > ".env.".length) return true;
  if (lower.startsWith("dockerfile.") && lower.length > "dockerfile.".length) return true;
  if (lower.startsWith("containerfile.") && lower.length > "containerfile.".length) return true;

  const ext = fileExtLower(lower);
  if (ext && EDITABLE_EXTENSIONS.has(ext)) return true;

  for (const suffix of EDITABLE_WRAPPER_SUFFIXES) {
    if (lower.endsWith(suffix) && lower.length > suffix.length) {
      return isEditableFilename(lower.slice(0, -suffix.length));
    }
  }
  return false;
}

export function isEditableEntry(entry: Pick<FileEntry, "name" | "isDir" | "type" | "editable">): boolean {
  if (entry.isDir) return false;
  if (typeof entry.editable === "boolean") return entry.editable;
  return entry.type === "file" && isEditableFilename(entry.name);
}

export function detectFileLanguage(name: string): FileLanguageInfo {
  const base = fileBasename(name).toLowerCase();
  const effective = unwrapTemplateName(base);

  if (effective === "dockerfile" || effective.startsWith("dockerfile.") || effective === "containerfile" || effective.startsWith("containerfile.")) {
    return { id: "dockerfile", label: "Dockerfile", badge: "DOCKER", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
  }
  if (effective === "makefile" || effective === "gnumakefile") {
    return { id: "makefile", label: "Makefile", badge: "MAKE", indentSize: 4, defaultWrap: false, isJson: false, isCode: true };
  }
  if (effective === ".env" || effective.startsWith(".env.")) {
    return { id: "env", label: "Environment", badge: "ENV", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
  }
  if (effective === "caddyfile") {
    return { id: "caddy", label: "Caddyfile", badge: "CADDY", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
  }

  const ext = fileExtLower(effective);
  switch (ext) {
    case "json":
      return { id: "json", label: "JSON", badge: "JSON", indentSize: 2, defaultWrap: false, isJson: true, isCode: true };
    case "jsonc":
    case "json5":
    case "jsonl":
    case "ndjson":
      return { id: "json", label: ext.toUpperCase(), badge: ext.toUpperCase().slice(0, 5), indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "yaml":
    case "yml":
      return { id: "yaml", label: "YAML", badge: "YAML", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "py":
    case "pyw":
    case "pyi":
      return { id: "python", label: "Python", badge: "PY", indentSize: 4, defaultWrap: false, isJson: false, isCode: true };
    case "sh":
    case "bash":
    case "zsh":
    case "fish":
    case "ksh":
      return { id: "shell", label: "Shell", badge: "SH", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "ps1":
    case "psm1":
      return { id: "powershell", label: "PowerShell", badge: "PS1", indentSize: 4, defaultWrap: false, isJson: false, isCode: true };
    case "bat":
    case "cmd":
      return { id: "batch", label: "Batch", badge: ext.toUpperCase(), indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "toml":
      return { id: "toml", label: "TOML", badge: "TOML", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "ini":
    case "cfg":
    case "conf":
    case "cnf":
    case "config":
    case "properties":
    case "prop":
    case "service":
    case "timer":
    case "socket":
    case "mount":
      return { id: "ini", label: "Config", badge: ext.toUpperCase().slice(0, 4), indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "env":
      return { id: "env", label: "Environment", badge: "ENV", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "js":
    case "mjs":
    case "cjs":
    case "jsx":
      return { id: "javascript", label: "JavaScript", badge: "JS", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "ts":
    case "mts":
    case "cts":
    case "tsx":
      return { id: "typescript", label: "TypeScript", badge: "TS", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "vue":
      return { id: "vue", label: "Vue", badge: "VUE", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "go":
      return { id: "go", label: "Go", badge: "GO", indentSize: 4, defaultWrap: false, isJson: false, isCode: true };
    case "rs":
      return { id: "rust", label: "Rust", badge: "RS", indentSize: 4, defaultWrap: false, isJson: false, isCode: true };
    case "html":
    case "htm":
    case "xhtml":
      return { id: "html", label: "HTML", badge: "HTML", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "css":
    case "scss":
    case "sass":
    case "less":
      return { id: "css", label: ext.toUpperCase(), badge: ext.toUpperCase(), indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "xml":
    case "xsl":
    case "xslt":
    case "plist":
    case "svg":
      return { id: "xml", label: ext === "svg" ? "SVG" : "XML", badge: ext.toUpperCase().slice(0, 4), indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "sql":
      return { id: "sql", label: "SQL", badge: "SQL", indentSize: 2, defaultWrap: false, isJson: false, isCode: true };
    case "md":
    case "markdown":
    case "mdx":
      return { id: "markdown", label: "Markdown", badge: "MD", indentSize: 2, defaultWrap: true, isJson: false, isCode: false };
    case "txt":
      return { id: "text", label: "纯文本", badge: "TXT", indentSize: 4, defaultWrap: true, isJson: false, isCode: false };
    case "log":
    case "out":
      return { id: "log", label: "日志", badge: "LOG", indentSize: 2, defaultWrap: false, isJson: false, isCode: false };
    case "csv":
    case "tsv":
      return { id: "csv", label: ext.toUpperCase(), badge: ext.toUpperCase(), indentSize: 2, defaultWrap: false, isJson: false, isCode: false };
    default: {
      const isCode = Boolean(ext) && !PLAIN_TEXT_EXTENSIONS.has(ext) && EDITABLE_EXTENSIONS.has(ext);
      return {
        id: ext || "text",
        label: ext ? ext.toUpperCase() : "纯文本",
        badge: ext ? ext.toUpperCase().slice(0, 4) : "TXT",
        indentSize: isCode ? 2 : 4,
        defaultWrap: !isCode,
        isJson: false,
        isCode,
      };
    }
  }
}

export function detectLineEnding(raw: string): LineEnding {
  return raw.includes("\r\n") ? "CRLF" : "LF";
}

export function normalizeToLF(raw: string): string {
  return raw.replace(/\r\n/g, "\n");
}

export function applyLineEnding(lfText: string, eol: LineEnding): string {
  const normalized = normalizeToLF(lfText);
  return eol === "CRLF" ? normalized.replace(/\n/g, "\r\n") : normalized;
}

const utf8Encoder = new TextEncoder();

export function utf8ByteLength(text: string): number {
  return utf8Encoder.encode(text).length;
}

export function countLines(text: string): number {
  if (!text) return 1;
  let lines = 1;
  for (let i = 0; i < text.length; i += 1) {
    if (text.charCodeAt(i) === 10) lines += 1;
  }
  return lines;
}

export function cursorPosition(text: string, offset: number): { line: number; column: number } {
  const clamped = Math.max(0, Math.min(offset, text.length));
  let line = 1;
  let lastBreak = -1;
  for (let i = 0; i < clamped; i += 1) {
    if (text.charCodeAt(i) === 10) {
      line += 1;
      lastBreak = i;
    }
  }
  return { line, column: clamped - lastBreak };
}

export function indentSelection(value: string, start: number, end: number, spaces: number): TextEditResult {
  const pad = " ".repeat(spaces);
  const selected = value.slice(start, end);
  if (start === end || !selected.includes("\n")) {
    return {
      value: value.slice(0, start) + pad + value.slice(end),
      selectionStart: start + spaces,
      selectionEnd: start + spaces,
    };
  }
  const lineStart = value.lastIndexOf("\n", start - 1) + 1;
  const effectiveEnd = end > start && value[end - 1] === "\n" ? end - 1 : end;
  const lineEndIdx = value.indexOf("\n", effectiveEnd);
  const blockEnd = lineEndIdx === -1 ? value.length : lineEndIdx;
  const block = value.slice(lineStart, blockEnd);
  const lines = block.split("\n");
  const indented = lines.map((line) => pad + line).join("\n");
  return {
    value: value.slice(0, lineStart) + indented + value.slice(blockEnd),
    selectionStart: start + spaces,
    selectionEnd: end + spaces * lines.length,
  };
}

export function outdentSelection(value: string, start: number, end: number, spaces: number): TextEditResult {
  const lineStart = value.lastIndexOf("\n", start - 1) + 1;
  const effectiveEnd = end > start && value[end - 1] === "\n" ? end - 1 : end;
  const lineEndIdx = value.indexOf("\n", effectiveEnd);
  const blockEnd = lineEndIdx === -1 ? value.length : lineEndIdx;
  const block = value.slice(lineStart, blockEnd);
  const lines = block.split("\n");

  let removedFirst = 0;
  let removedTotal = 0;
  const outdented = lines.map((line, index) => {
    let remove = 0;
    if (line.startsWith("\t")) {
      remove = 1;
    } else {
      while (remove < spaces && remove < line.length && line[remove] === " ") {
        remove += 1;
      }
    }
    if (index === 0) removedFirst = remove;
    removedTotal += remove;
    return line.slice(remove);
  });

  if (removedTotal === 0) {
    return { value, selectionStart: start, selectionEnd: end };
  }

  const nextStart = Math.max(lineStart, start - removedFirst);
  const nextEnd = Math.max(nextStart, end - removedTotal);
  return {
    value: value.slice(0, lineStart) + outdented.join("\n") + value.slice(blockEnd),
    selectionStart: nextStart,
    selectionEnd: nextEnd,
  };
}

export function autoIndentOnEnter(
  value: string,
  start: number,
  end: number,
  spaces: number,
  langId: string,
): TextEditResult {
  const lineStart = value.lastIndexOf("\n", start - 1) + 1;
  const beforeCursor = value.slice(lineStart, start);
  const leadingMatch = /^[\t ]*/.exec(beforeCursor);
  const baseIndent = leadingMatch ? leadingMatch[0] : "";
  const trimmed = beforeCursor.trimEnd();

  let extra = "";
  const colonLangs = new Set(["python", "yaml"]);
  const braceLangs = new Set(["json", "javascript", "typescript", "vue", "css", "go", "rust", "c", "cpp", "java", "kotlin", "php", "caddy"]);
  if (colonLangs.has(langId) && trimmed.endsWith(":")) {
    extra = " ".repeat(spaces);
  } else if (braceLangs.has(langId) && (trimmed.endsWith("{") || trimmed.endsWith("["))) {
    extra = " ".repeat(spaces);
  }

  const insert = `\n${baseIndent}${extra}`;
  return {
    value: value.slice(0, start) + insert + value.slice(end),
    selectionStart: start + insert.length,
    selectionEnd: start + insert.length,
  };
}

export function validateJson(text: string): JsonValidationResult {
  try {
    JSON.parse(text);
    return { ok: true };
  } catch (error) {
    const raw = error instanceof Error ? error.message : "JSON 语法无效";
    const posMatch = /position\s+(\d+)/i.exec(raw);
    if (posMatch) {
      const pos = Number(posMatch[1]);
      if (Number.isFinite(pos)) {
        const { line, column } = cursorPosition(text, pos);
        return { ok: false, message: `第 ${line} 行第 ${column} 列：${raw}`, line, column };
      }
    }
    const lineColMatch = /line\s+(\d+)\s+column\s+(\d+)/i.exec(raw);
    if (lineColMatch) {
      return {
        ok: false,
        message: raw,
        line: Number(lineColMatch[1]),
        column: Number(lineColMatch[2]),
      };
    }
    return { ok: false, message: raw };
  }
}

export function formatJson(
  text: string,
  indent = 2,
): { ok: true; formatted: string } | { ok: false; message: string } {
  try {
    const parsed = JSON.parse(text);
    const trailingNewline = text.endsWith("\n");
    const formatted = JSON.stringify(parsed, null, indent) + (trailingNewline ? "\n" : "");
    return { ok: true, formatted };
  } catch (error) {
    const check = validateJson(text);
    return { ok: false, message: check.message || (error instanceof Error ? error.message : "JSON 格式化失败") };
  }
}

export function findMatches(text: string, query: string, caseSensitive: boolean): TextMatch[] {
  if (!query) return [];
  const haystack = caseSensitive ? text : text.toLowerCase();
  const needle = caseSensitive ? query : query.toLowerCase();
  const matches: TextMatch[] = [];
  let from = 0;
  const step = Math.max(1, needle.length);
  while (from <= haystack.length - needle.length) {
    const index = haystack.indexOf(needle, from);
    if (index === -1) break;
    matches.push({ start: index, end: index + needle.length });
    from = index + step;
    if (matches.length >= 10000) break;
  }
  return matches;
}
