/**
 * 文件管理辅助工具：文件名校验、ZIP 命名建议与当前页直接下载。
 */

export interface ZipCandidate {
  name: string;
  isDir: boolean;
}

export function isZipFilename(name: string): boolean {
  return name.trim().toLowerCase().endsWith(".zip");
}

export function ensureZipExtension(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return "";
  return isZipFilename(trimmed) ? trimmed : `${trimmed}.zip`;
}

export function stripZipExtension(name: string): string {
  const trimmed = name.trim();
  return isZipFilename(trimmed) ? trimmed.slice(0, -4) : trimmed;
}

export function validateSingleName(raw: string, label = "文件名"): string {
  const name = raw.trim();
  if (!name) return `请输入${label}`;
  if (name === "." || name === "..") return `${label}不能为 . 或 ..`;
  if (name === ".trash") return ".trash 为保留目录名称";
  if (/[\\/\x00]/.test(name)) return `${label}不能包含 / 或 \\`;
  return "";
}

function deduplicateFilename(stem: string, ext: string, existingNames: readonly string[]): string {
  const taken = new Set(existingNames.map((item) => item.toLowerCase()));
  const base = `${stem}${ext}`;
  if (!taken.has(base.toLowerCase())) return base;
  for (let index = 2; index < 1000; index += 1) {
    const candidate = `${stem} (${index})${ext}`;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
  return `${stem}-${Date.now()}${ext}`;
}

/**
 * 为单文件/文件夹或多选项目推荐唯一的 .zip 文件名。
 */
export function suggestZipArchiveName(
  items: readonly ZipCandidate[],
  currentFolderName: string,
  existingNames: readonly string[] = [],
): string {
  let stem = "归档";
  if (items.length === 1) {
    const item = items[0];
    if (item.isDir) {
      stem = item.name.trim() || "归档";
    } else {
      const name = item.name.trim();
      const dot = name.lastIndexOf(".");
      stem = dot > 0 ? name.slice(0, dot) : name || "归档";
    }
  } else {
    const folder = currentFolderName.trim();
    stem = folder && folder !== "文件" ? folder : "归档";
  }
  return deduplicateFilename(stem, ".zip", existingNames);
}

/**
 * 为 ZIP 解压推荐不冲突的子目录名称。
 */
export function suggestExtractDirName(zipName: string, existingNames: readonly string[] = []): string {
  const stem = stripZipExtension(zipName) || "解压文件";
  return deduplicateFilename(stem, "", existingNames);
}

/**
 * 在当前页面直接触发浏览器文件下载，不打开新标签页也不离开当前路由。
 * 依赖同源 Cookie 会话与服务端 Content-Disposition: attachment 响应头。
 */
export function triggerDirectDownload(url: string, filename?: string): void {
  const link = document.createElement("a");
  link.href = url;
  link.download = filename ?? "";
  link.rel = "noopener";
  link.style.display = "none";
  document.body.appendChild(link);
  link.click();
  window.setTimeout(() => {
    link.remove();
  }, 0);
}
