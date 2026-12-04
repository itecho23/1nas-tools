<script setup lang="ts">
/**
 * 文件在线编辑器 — macOS 访达内嵌的轻量代码与文本编辑窗口。
 *
 * 支持 txt / json / py / yaml / sh / conf / md 等常见可编辑文本文件：
 * - 实时行号槽（大文件零 DOM 膨胀）与当前行高亮
 * - Tab / Shift+Tab 缩进与 Enter 智能续缩进（尊重中文输入法组合态）
 * - ⌘S / Ctrl+S 保存、⌘F / Ctrl+F 内联查找与替换
 * - JSON 实时语法校验与一键格式化
 * - LF / CRLF 换行符保留与切换、只读位置安全预览
 * - 基于内容哈希的外部修改冲突检测（重新加载 / 强制覆盖保存）
 * - 未保存修改离开确认与浏览器关闭提醒
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import {
  AlertTriangle,
  Braces,
  CaseSensitive,
  Check,
  ChevronDown,
  ChevronUp,
  Download,
  FileCode2,
  FileText,
  Lock,
  Maximize2,
  Minimize2,
  RefreshCw,
  Replace,
  Save,
  Search,
  ShieldAlert,
  WrapText,
  X,
} from "lucide-vue-next";
import {
  ApiError,
  fileErrorText,
  getFileContent,
  saveFileContent,
  type FileEntry,
  type FileRoot,
} from "@/api/client";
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
  normalizeToLF,
  outdentSelection,
  utf8ByteLength,
  validateJson,
  type JsonValidationResult,
  type LineEnding,
} from "@/lib/fileEditor";
import { authState } from "@/stores/auth";
import { formatBytes } from "@/utils/format";

const LINE_HEIGHT_PX = 21;
const EDITOR_TOP_PAD_PX = 12;

const props = defineProps<{
  open: boolean;
  root: FileRoot | null;
  entry: FileEntry | null;
  maxEditBytes: number;
}>();

const emit = defineEmits<{
  close: [];
  saved: [entry: FileEntry];
  download: [entry: FileEntry];
}>();

/* ---------- 状态 ---------- */

const loading = ref(false);
const loadError = ref("");
const loadTooLarge = ref(false);
const saving = ref(false);
const saveError = ref("");
const conflictError = ref("");
const noticeText = ref("");
const noticeKind = ref<"ok" | "error">("ok");
const savedFlash = ref(false);

const loadedEntry = ref<FileEntry | null>(null);
const serverVersion = ref("");
const readOnly = ref(false);
const effectiveMaxBytes = ref(2 * 1024 * 1024);

const originalLF = ref("");
const originalEol = ref<LineEnding>("LF");
const draft = ref("");
const lineEnding = ref<LineEnding>("LF");
const indentSize = ref<2 | 4>(2);
const wordWrap = ref(false);
const fullscreen = ref(false);

const cursor = ref({ line: 1, column: 1 });
const textareaRef = ref<HTMLTextAreaElement | null>(null);
const gutterRef = ref<HTMLElement | null>(null);
const findInputRef = ref<HTMLInputElement | null>(null);

const findOpen = ref(false);
const replaceOpen = ref(false);
const findQuery = ref("");
const replaceQuery = ref("");
const findCaseSensitive = ref(false);
const activeMatchIndex = ref(0);

const confirmCloseOpen = ref(false);
const confirmReloadOpen = ref(false);

let loadController: AbortController | null = null;
let savedFlashTimer: number | undefined;
let noticeTimer: number | undefined;
let jsonTimer: number | undefined;

const jsonStatus = ref<JsonValidationResult>({ ok: true });

/* ---------- 派生数据 ---------- */

const activeEntry = computed(() => loadedEntry.value ?? props.entry);
const fileName = computed(() => activeEntry.value?.name || "");
const language = computed(() => detectFileLanguage(fileName.value));

const locationSubtitle = computed(() => {
  const rootLabel = props.root?.label || "";
  const relPath = activeEntry.value?.path || "";
  if (rootLabel && relPath) return `${rootLabel} / ${relPath}`;
  return relPath || rootLabel;
});

const payloadContent = computed(() => applyLineEnding(draft.value, lineEnding.value));
const originalPayload = computed(() => applyLineEnding(originalLF.value, originalEol.value));
const dirty = computed(
  () =>
    !loading.value &&
    !loadError.value &&
    !readOnly.value &&
    payloadContent.value !== originalPayload.value,
);

const lineCount = computed(() => countLines(draft.value));
const currentBytes = computed(() => utf8ByteLength(payloadContent.value));
const overSizeLimit = computed(() => currentBytes.value > effectiveMaxBytes.value);

const gutterDigits = computed(() => Math.max(3, String(lineCount.value).length));
const gutterNumbers = computed(() => {
  const total = lineCount.value;
  const lines = new Array<string>(total);
  for (let i = 0; i < total; i += 1) {
    lines[i] = String(i + 1);
  }
  return lines.join("\n");
});

const matches = computed(() => findMatches(draft.value, findQuery.value, findCaseSensitive.value));
const matchStatusLabel = computed(() => {
  if (!findQuery.value) return "";
  if (!matches.value.length) return "无匹配";
  const clamped = Math.min(activeMatchIndex.value, matches.value.length - 1);
  return `${clamped + 1} / ${matches.value.length}`;
});

const canSave = computed(
  () =>
    !loading.value &&
    !loadError.value &&
    !readOnly.value &&
    !saving.value &&
    dirty.value &&
    !overSizeLimit.value,
);

/* ---------- JSON 实时校验（防抖） ---------- */

function refreshJsonStatusNow() {
  if (!language.value.isJson || loading.value || loadError.value) {
    jsonStatus.value = { ok: true };
    return;
  }
  if (!draft.value.trim()) {
    jsonStatus.value = { ok: false, message: "JSON 内容为空" };
    return;
  }
  jsonStatus.value = validateJson(draft.value);
}

watch(
  [draft, () => language.value.isJson, loading, loadError],
  () => {
    window.clearTimeout(jsonTimer);
    if (!language.value.isJson || loading.value || loadError.value) {
      jsonStatus.value = { ok: true };
      return;
    }
    jsonTimer = window.setTimeout(refreshJsonStatusNow, 180);
  },
);

/* ---------- 文件加载 ---------- */

function showNotice(text: string, kind: "ok" | "error" = "ok", durationMs = 2600) {
  window.clearTimeout(noticeTimer);
  noticeText.value = text;
  noticeKind.value = kind;
  if (durationMs > 0) {
    noticeTimer = window.setTimeout(() => {
      noticeText.value = "";
    }, durationMs);
  }
}

function resetTransientState() {
  saveError.value = "";
  conflictError.value = "";
  noticeText.value = "";
  savedFlash.value = false;
  confirmCloseOpen.value = false;
  confirmReloadOpen.value = false;
  window.clearTimeout(savedFlashTimer);
  window.clearTimeout(noticeTimer);
}

async function loadFile(forceFetch = false) {
  if (!props.root || !props.entry) return;
  loadController?.abort();
  loadController = new AbortController();

  loading.value = true;
  loadError.value = "";
  loadTooLarge.value = false;
  resetTransientState();
  loadedEntry.value = props.entry;
  effectiveMaxBytes.value = props.maxEditBytes || 2 * 1024 * 1024;
  readOnly.value = props.root.mode === "ro";

  const lang = detectFileLanguage(props.entry.name);
  indentSize.value = lang.indentSize;
  wordWrap.value = lang.defaultWrap;

  if (!forceFetch && props.entry.size > effectiveMaxBytes.value) {
    loading.value = false;
    loadTooLarge.value = true;
    loadError.value = `文件大小为 ${formatBytes(props.entry.size)}，超过在线编辑上限（${formatBytes(effectiveMaxBytes.value)}），请下载后在本地编辑。`;
    return;
  }

  try {
    const result = await getFileContent(props.root.id, props.entry.path, loadController.signal);
    loadedEntry.value = result.entry;
    serverVersion.value = result.version;
    readOnly.value = result.readOnly;
    effectiveMaxBytes.value = result.maxBytes || effectiveMaxBytes.value;

    const eol = detectLineEnding(result.content);
    const lf = normalizeToLF(result.content);
    originalEol.value = eol;
    lineEnding.value = eol;
    originalLF.value = lf;
    draft.value = lf;
    cursor.value = { line: 1, column: 1 };

    await nextTick();
    refreshJsonStatusNow();
    if (textareaRef.value) {
      textareaRef.value.scrollTop = 0;
      textareaRef.value.scrollLeft = 0;
      textareaRef.value.setSelectionRange(0, 0);
      textareaRef.value.focus({ preventScroll: true });
    }
    if (gutterRef.value) {
      gutterRef.value.scrollTop = 0;
    }
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") return;
    if (error instanceof ApiError && error.code === "E_PAYLOAD_TOO_LARGE") {
      loadTooLarge.value = true;
    }
    loadError.value = fileErrorText(error);
  } finally {
    loading.value = false;
  }
}

watch(
  () => [props.open, props.root?.id, props.entry?.path] as const,
  ([open]) => {
    if (open) {
      findOpen.value = false;
      replaceOpen.value = false;
      findQuery.value = "";
      replaceQuery.value = "";
      fullscreen.value = false;
      void loadFile();
    } else {
      loadController?.abort();
      resetTransientState();
    }
  },
  { immediate: true },
);

/* ---------- 保存 ---------- */

async function save(options: { force?: boolean; closeAfter?: boolean } = {}) {
  if (saving.value || loading.value || readOnly.value || !props.root || !props.entry) return;
  if (overSizeLimit.value) {
    saveError.value = `当前内容大小（${formatBytes(currentBytes.value)}）超过在线编辑上限（${formatBytes(effectiveMaxBytes.value)}）。`;
    return;
  }
  if (!authState.csrfToken) {
    saveError.value = "会话缺少 CSRF token，请重新登录后再保存。";
    return;
  }

  saving.value = true;
  saveError.value = "";
  conflictError.value = "";
  noticeText.value = "";

  try {
    const result = await saveFileContent({
      rootId: props.root.id,
      path: props.entry.path,
      content: payloadContent.value,
      csrfToken: authState.csrfToken,
      expectedVersion: options.force ? undefined : serverVersion.value || undefined,
    });
    serverVersion.value = result.version;
    loadedEntry.value = result.entry;
    originalLF.value = draft.value;
    originalEol.value = lineEnding.value;
    confirmCloseOpen.value = false;

    savedFlash.value = true;
    window.clearTimeout(savedFlashTimer);
    savedFlashTimer = window.setTimeout(() => {
      savedFlash.value = false;
    }, 2200);

    emit("saved", result.entry);
    if (options.closeAfter) {
      emit("close");
    }
  } catch (error) {
    confirmCloseOpen.value = false;
    if (error instanceof ApiError && error.code === "E_FILE_CONFLICT") {
      conflictError.value = error.message || "文件在打开后已被外部修改，请先重新加载或覆盖保存。";
    } else {
      saveError.value = fileErrorText(error);
    }
  } finally {
    saving.value = false;
  }
}

/* ---------- 编辑器交互 ---------- */

function updateCursor() {
  const el = textareaRef.value;
  if (!el) return;
  cursor.value = cursorPosition(draft.value, el.selectionStart ?? 0);
}

function syncGutterScroll() {
  if (!textareaRef.value || !gutterRef.value) return;
  gutterRef.value.scrollTop = textareaRef.value.scrollTop;
}

function applyTextTransform(next: { value: string; selectionStart: number; selectionEnd: number }) {
  draft.value = next.value;
  void nextTick(() => {
    const el = textareaRef.value;
    if (!el) return;
    el.setSelectionRange(next.selectionStart, next.selectionEnd);
    cursor.value = cursorPosition(draft.value, next.selectionStart);
    syncGutterScroll();
  });
}

function onEditorKeydown(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return;
  const el = textareaRef.value;
  if (!el) return;

  if (event.key === "Tab" && !readOnly.value) {
    event.preventDefault();
    const start = el.selectionStart ?? 0;
    const end = el.selectionEnd ?? start;
    const result = event.shiftKey
      ? outdentSelection(draft.value, start, end, indentSize.value)
      : indentSelection(draft.value, start, end, indentSize.value);
    applyTextTransform(result);
    return;
  }

  if (event.key === "Enter" && !event.metaKey && !event.ctrlKey && !event.altKey) {
    if (readOnly.value) return;
    event.preventDefault();
    const start = el.selectionStart ?? 0;
    const end = el.selectionEnd ?? start;
    const result = autoIndentOnEnter(draft.value, start, end, indentSize.value, language.value.id);
    applyTextTransform(result);
  }
}

function jumpToLine(targetLine: number, targetCol = 1) {
  const el = textareaRef.value;
  if (!el) return;
  const clampedLine = Math.max(1, Math.min(targetLine, lineCount.value));
  const lines = draft.value.split("\n");
  let offset = 0;
  for (let i = 0; i < clampedLine - 1; i += 1) {
    offset += lines[i].length + 1;
  }
  const lineText = lines[clampedLine - 1] ?? "";
  offset += Math.max(0, Math.min(targetCol - 1, lineText.length));

  el.focus({ preventScroll: true });
  el.setSelectionRange(offset, offset);
  cursor.value = cursorPosition(draft.value, offset);
  if (!wordWrap.value) {
    el.scrollTop = Math.max(0, (clampedLine - 1) * LINE_HEIGHT_PX - el.clientHeight / 3);
    syncGutterScroll();
  }
}

function onGutterClick(event: MouseEvent) {
  const el = textareaRef.value;
  const gutter = gutterRef.value;
  if (!el || !gutter) return;
  const rect = gutter.getBoundingClientRect();
  const relativeY = event.clientY - rect.top + el.scrollTop - EDITOR_TOP_PAD_PX;
  const targetLine = Math.floor(relativeY / LINE_HEIGHT_PX) + 1;
  if (targetLine >= 1 && targetLine <= lineCount.value) {
    jumpToLine(targetLine);
  }
}

function handleFormatJson() {
  if (readOnly.value || !language.value.isJson) return;
  const res = formatJson(draft.value, indentSize.value);
  if (!res.ok) {
    refreshJsonStatusNow();
    showNotice(`JSON 语法错误：${res.message}`, "error", 4500);
    if (jsonStatus.value.line) {
      jumpToLine(jsonStatus.value.line, jsonStatus.value.column || 1);
    }
    return;
  }
  draft.value = res.formatted;
  refreshJsonStatusNow();
  showNotice("已格式化 JSON", "ok", 1800);
}

function inspectJsonError() {
  if (jsonStatus.value.ok) return;
  if (jsonStatus.value.message) {
    showNotice(`JSON 语法错误：${jsonStatus.value.message}`, "error", 4500);
  }
  if (jsonStatus.value.line) {
    jumpToLine(jsonStatus.value.line, jsonStatus.value.column || 1);
  }
}

function toggleLineEnding() {
  if (readOnly.value) return;
  lineEnding.value = lineEnding.value === "LF" ? "CRLF" : "LF";
}

function toggleIndentSize() {
  indentSize.value = indentSize.value === 2 ? 4 : 2;
}

/* ---------- 查找与替换 ---------- */

function openFind(withReplace = false) {
  if (loading.value || loadError.value) return;
  findOpen.value = true;
  if (withReplace && !readOnly.value) replaceOpen.value = true;
  const el = textareaRef.value;
  if (el && el.selectionStart !== el.selectionEnd) {
    const selected = draft.value.slice(el.selectionStart, el.selectionEnd);
    if (selected && !selected.includes("\n") && selected.length <= 120) {
      findQuery.value = selected;
    }
  }
  void nextTick(() => {
    findInputRef.value?.focus();
    findInputRef.value?.select();
  });
}

function closeFind() {
  findOpen.value = false;
  replaceOpen.value = false;
  void nextTick(() => textareaRef.value?.focus({ preventScroll: true }));
}

function selectMatch(index: number, focusEditor = false) {
  const list = matches.value;
  if (!list.length) return;
  const normalized = ((index % list.length) + list.length) % list.length;
  activeMatchIndex.value = normalized;
  const match = list[normalized];
  const el = textareaRef.value;
  if (!el) return;

  const pos = cursorPosition(draft.value, match.start);
  cursor.value = pos;
  if (!wordWrap.value) {
    el.scrollTop = Math.max(0, (pos.line - 1) * LINE_HEIGHT_PX - el.clientHeight / 3);
    syncGutterScroll();
  }
  if (focusEditor) {
    el.focus({ preventScroll: true });
    el.setSelectionRange(match.start, match.end);
  } else {
    el.setSelectionRange(match.start, match.end);
  }
}

function stepMatch(delta: number) {
  if (!matches.value.length) return;
  selectMatch(activeMatchIndex.value + delta, true);
}

function replaceCurrentMatch() {
  if (readOnly.value || !matches.value.length) return;
  const idx = Math.min(activeMatchIndex.value, matches.value.length - 1);
  const match = matches.value[idx];
  const replacement = replaceQuery.value;
  draft.value = draft.value.slice(0, match.start) + replacement + draft.value.slice(match.end);
  void nextTick(() => {
    if (matches.value.length) {
      const nextIdx = Math.min(idx, matches.value.length - 1);
      selectMatch(nextIdx, true);
    } else if (textareaRef.value) {
      const caret = match.start + replacement.length;
      textareaRef.value.focus({ preventScroll: true });
      textareaRef.value.setSelectionRange(caret, caret);
      updateCursor();
    }
  });
}

function replaceAllMatches() {
  if (readOnly.value || !matches.value.length) return;
  const list = matches.value;
  const replacement = replaceQuery.value;
  const parts: string[] = [];
  let cursorOffset = 0;
  for (const match of list) {
    parts.push(draft.value.slice(cursorOffset, match.start), replacement);
    cursorOffset = match.end;
  }
  parts.push(draft.value.slice(cursorOffset));
  draft.value = parts.join("");
  showNotice(`已替换 ${list.length} 处匹配`, "ok", 2200);
}

watch([findQuery, findCaseSensitive], () => {
  activeMatchIndex.value = 0;
  if (findQuery.value && matches.value.length) {
    selectMatch(0, false);
  }
});

/* ---------- 关闭 / 重载确认 ---------- */

function requestReload() {
  if (loading.value || saving.value) return;
  if (dirty.value) {
    confirmReloadOpen.value = true;
    return;
  }
  void loadFile(true);
}

function confirmReload() {
  confirmReloadOpen.value = false;
  void loadFile(true);
}

function requestClose() {
  if (saving.value) return;
  if (dirty.value) {
    confirmCloseOpen.value = true;
    return;
  }
  emit("close");
}

function discardAndClose() {
  confirmCloseOpen.value = false;
  emit("close");
}

function triggerDownload() {
  if (activeEntry.value) emit("download", activeEntry.value);
}

/* ---------- 窗口级快捷键 & 离开提醒 ---------- */

function onWindowKeydown(event: KeyboardEvent) {
  if (!props.open) return;

  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
    event.preventDefault();
    event.stopPropagation();
    if (canSave.value) void save();
    return;
  }

  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "f") {
    event.preventDefault();
    event.stopPropagation();
    openFind(false);
    return;
  }

  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    if (confirmCloseOpen.value) {
      confirmCloseOpen.value = false;
    } else if (confirmReloadOpen.value) {
      confirmReloadOpen.value = false;
    } else if (findOpen.value) {
      closeFind();
    } else {
      requestClose();
    }
  }
}

function onBeforeUnload(event: BeforeUnloadEvent) {
  if (!props.open || !dirty.value) return;
  event.preventDefault();
  event.returnValue = "";
}

onMounted(() => {
  window.addEventListener("keydown", onWindowKeydown, true);
  window.addEventListener("beforeunload", onBeforeUnload);
});

onBeforeUnmount(() => {
  loadController?.abort();
  window.clearTimeout(savedFlashTimer);
  window.clearTimeout(noticeTimer);
  window.clearTimeout(jsonTimer);
  window.removeEventListener("keydown", onWindowKeydown, true);
  window.removeEventListener("beforeunload", onBeforeUnload);
});
</script>

<template>
  <Teleport to="body">
    <Transition name="fm-sheet">
      <div v-if="open" class="fm-scrim fe-scrim" @click.self="requestClose">
        <div
          class="fe-window"
          :class="{ 'is-fullscreen': fullscreen }"
          role="dialog"
          aria-modal="true"
          aria-labelledby="fe-title"
          @click.stop
        >
          <!-- 顶部标题栏与工具栏 -->
          <header class="fe-header">
            <div class="fe-header__lead">
              <span class="fe-file-icon" :class="language.isCode ? 'is-code' : 'is-text'" aria-hidden="true">
                <FileCode2 v-if="language.isCode" :size="16" :stroke-width="1.8" />
                <FileText v-else :size="16" :stroke-width="1.8" />
              </span>
              <div class="fe-header__copy">
                <div class="fe-header__title-row">
                  <h2 id="fe-title" class="fe-title" :title="fileName">{{ fileName }}</h2>
                  <span class="fe-badge fe-badge--lang">{{ language.label }}</span>
                  <span v-if="readOnly" class="fe-badge fe-badge--ro" title="该目录为只读，仅可预览">
                    <Lock :size="10" aria-hidden="true" />只读
                  </span>
                  <span v-else-if="dirty" class="set-toolbar__dirty">
                    <i aria-hidden="true" />未保存
                  </span>
                  <span v-else-if="savedFlash" class="fe-badge fe-badge--saved">
                    <Check :size="11" aria-hidden="true" />已保存
                  </span>
                </div>
                <span class="fe-subtitle" :title="locationSubtitle">{{ locationSubtitle }}</span>
              </div>
            </div>

            <div class="fe-header__actions">
              <button
                class="fm-icon-btn"
                :class="{ 'is-on': findOpen }"
                type="button"
                aria-label="查找"
                title="查找 (⌘F)"
                :aria-pressed="findOpen"
                :disabled="loading || Boolean(loadError)"
                @click="findOpen ? closeFind() : openFind(false)"
              >
                <Search :size="15" />
              </button>

              <button
                v-if="language.isJson && !readOnly"
                class="fm-icon-btn"
                type="button"
                aria-label="格式化 JSON"
                title="格式化 JSON"
                :disabled="loading || Boolean(loadError)"
                @click="handleFormatJson"
              >
                <Braces :size="15" />
              </button>

              <button
                class="fm-icon-btn"
                :class="{ 'is-on': wordWrap }"
                type="button"
                aria-label="自动换行"
                :title="wordWrap ? '关闭自动换行' : '开启自动换行'"
                :aria-pressed="wordWrap"
                :disabled="loading || Boolean(loadError)"
                @click="wordWrap = !wordWrap"
              >
                <WrapText :size="15" />
              </button>

              <button
                class="fm-icon-btn"
                type="button"
                aria-label="重新加载"
                title="重新从磁盘加载"
                :disabled="loading || saving"
                @click="requestReload"
              >
                <RefreshCw :size="14" :class="{ 'set-spin': loading }" />
              </button>

              <button
                class="fm-icon-btn"
                type="button"
                aria-label="下载文件"
                title="下载文件"
                :disabled="!activeEntry"
                @click="triggerDownload"
              >
                <Download :size="15" />
              </button>

              <button
                class="fm-icon-btn fe-fullscreen-btn"
                type="button"
                :aria-label="fullscreen ? '退出全屏' : '全屏编辑'"
                :title="fullscreen ? '还原窗口大小' : '全屏编辑'"
                :aria-pressed="fullscreen"
                @click="fullscreen = !fullscreen"
              >
                <Minimize2 v-if="fullscreen" :size="14" />
                <Maximize2 v-else :size="14" />
              </button>

              <span class="fm-toolbar__sep" aria-hidden="true" />

              <button
                v-if="!readOnly"
                class="set-btn set-btn--primary fe-save-btn"
                type="button"
                title="保存 (⌘S)"
                :disabled="!canSave"
                @click="save()"
              >
                <Save :size="13" />
                <span>{{ saving ? "保存中…" : "保存" }}</span>
              </button>

              <button
                class="fm-icon-btn"
                type="button"
                aria-label="关闭编辑器"
                title="关闭 (Esc)"
                :disabled="saving"
                @click="requestClose"
              >
                <X :size="16" />
              </button>
            </div>
          </header>

          <!-- 内联查找 / 替换栏 -->
          <div v-if="findOpen && !loading && !loadError" class="fe-findbar" role="search" aria-label="在文件中查找">
            <div class="fe-findbar__row">
              <label class="fe-find-input">
                <Search :size="12" aria-hidden="true" />
                <input
                  ref="findInputRef"
                  v-model="findQuery"
                  type="text"
                  placeholder="查找内容…"
                  spellcheck="false"
                  aria-label="查找关键字"
                  @keydown.enter.exact.prevent="stepMatch(1)"
                  @keydown.shift.enter.prevent="stepMatch(-1)"
                >
                <span v-if="matchStatusLabel" class="fe-find-count" :class="{ 'is-empty': !matches.length }">
                  {{ matchStatusLabel }}
                </span>
              </label>

              <button
                class="fe-find-btn"
                :class="{ 'is-on': findCaseSensitive }"
                type="button"
                title="区分大小写"
                aria-label="区分大小写"
                :aria-pressed="findCaseSensitive"
                @click="findCaseSensitive = !findCaseSensitive"
              >
                <CaseSensitive :size="14" />
              </button>
              <button
                class="fe-find-btn"
                type="button"
                title="上一处 (Shift+Enter)"
                aria-label="上一处"
                :disabled="!matches.length"
                @click="stepMatch(-1)"
              >
                <ChevronUp :size="14" />
              </button>
              <button
                class="fe-find-btn"
                type="button"
                title="下一处 (Enter)"
                aria-label="下一处"
                :disabled="!matches.length"
                @click="stepMatch(1)"
              >
                <ChevronDown :size="14" />
              </button>
              <button
                v-if="!readOnly"
                class="fe-find-btn"
                :class="{ 'is-on': replaceOpen }"
                type="button"
                title="展开替换"
                aria-label="替换"
                :aria-pressed="replaceOpen"
                @click="replaceOpen = !replaceOpen"
              >
                <Replace :size="13" />
              </button>
              <button class="fe-find-btn" type="button" title="关闭查找 (Esc)" aria-label="关闭查找" @click="closeFind">
                <X :size="13" />
              </button>
            </div>

            <div v-if="replaceOpen && !readOnly" class="fe-findbar__row">
              <label class="fe-find-input">
                <Replace :size="12" aria-hidden="true" />
                <input
                  v-model="replaceQuery"
                  type="text"
                  placeholder="替换为…"
                  spellcheck="false"
                  aria-label="替换内容"
                  @keydown.enter.prevent="replaceCurrentMatch"
                >
              </label>
              <button
                class="set-btn set-btn--ghost fe-replace-btn"
                type="button"
                :disabled="!matches.length"
                @click="replaceCurrentMatch"
              >
                替换
              </button>
              <button
                class="set-btn set-btn--ghost fe-replace-btn"
                type="button"
                :disabled="!matches.length"
                @click="replaceAllMatches"
              >
                全部替换
              </button>
            </div>
          </div>

          <!-- 外部修改冲突提示 -->
          <div v-if="conflictError" class="fe-banner fe-banner--warn" role="alert">
            <AlertTriangle :size="14" class="fe-banner__icon" />
            <span class="fe-banner__text">{{ conflictError }}</span>
            <div class="fe-banner__actions">
              <button class="set-btn set-btn--ghost fe-banner__btn" type="button" :disabled="saving" @click="loadFile(true)">
                重新加载
              </button>
              <button
                class="set-btn set-btn--danger fe-banner__btn"
                type="button"
                :disabled="saving"
                @click="save({ force: true })"
              >
                覆盖保存
              </button>
            </div>
          </div>

          <!-- 保存错误 / 提示条 -->
          <div v-else-if="saveError" class="fe-banner fe-banner--error" role="alert">
            <ShieldAlert :size="14" class="fe-banner__icon" />
            <span class="fe-banner__text">{{ saveError }}</span>
            <button class="fe-find-btn" type="button" aria-label="关闭错误提示" @click="saveError = ''">
              <X :size="13" />
            </button>
          </div>

          <div
            v-else-if="noticeText"
            class="fe-banner"
            :class="noticeKind === 'error' ? 'fe-banner--error' : 'fe-banner--ok'"
            role="status"
          >
            <ShieldAlert v-if="noticeKind === 'error'" :size="14" class="fe-banner__icon" />
            <Check v-else :size="14" class="fe-banner__icon" />
            <span class="fe-banner__text">{{ noticeText }}</span>
            <button class="fe-find-btn" type="button" aria-label="关闭提示" @click="noticeText = ''">
              <X :size="13" />
            </button>
          </div>

          <!-- 编辑主体 -->
          <div class="fe-body">
            <div v-if="loading" class="fe-state">
              <RefreshCw :size="20" class="set-spin" />
              <strong>正在读取文件内容…</strong>
              <span>{{ fileName }}</span>
            </div>

            <div v-else-if="loadError" class="fe-state fe-state--error" role="alert">
              <ShieldAlert :size="24" />
              <strong>{{ loadTooLarge ? "文件过大，暂不支持在线编辑" : "无法打开此文件" }}</strong>
              <span>{{ loadError }}</span>
              <div class="fe-state__actions">
                <button class="set-btn set-btn--ghost" type="button" @click="triggerDownload">
                  <Download :size="13" /> 下载文件
                </button>
                <button v-if="!loadTooLarge" class="set-btn set-btn--primary" type="button" @click="loadFile(true)">
                  <RefreshCw :size="13" /> 重试
                </button>
              </div>
            </div>

            <div v-else class="fe-editor" :class="{ 'is-wrap': wordWrap, 'is-readonly': readOnly }">
              <div
                v-if="!wordWrap"
                ref="gutterRef"
                class="fe-gutter"
                :style="{ '--fe-digits': gutterDigits }"
                aria-hidden="true"
                @click="onGutterClick"
              >
                <div class="fe-gutter__inner">
                  <div
                    class="fe-gutter__active"
                    :style="{ transform: `translateY(${(cursor.line - 1) * LINE_HEIGHT_PX}px)` }"
                  >
                    {{ cursor.line }}
                  </div>
                  <pre class="fe-gutter__nums">{{ gutterNumbers }}</pre>
                </div>
              </div>

              <textarea
                ref="textareaRef"
                v-model="draft"
                class="fe-textarea"
                :style="{ tabSize: indentSize }"
                :readonly="readOnly"
                :wrap="wordWrap ? 'soft' : 'off'"
                spellcheck="false"
                autocapitalize="off"
                autocomplete="off"
                autocorrect="off"
                :aria-label="`编辑 ${fileName}`"
                @keydown="onEditorKeydown"
                @scroll.passive="syncGutterScroll"
                @click="updateCursor"
                @keyup="updateCursor"
                @select="updateCursor"
                @input="updateCursor"
              />
            </div>
          </div>

          <!-- 底部状态栏 -->
          <footer class="fe-statusbar">
            <div class="fe-statusbar__group">
              <span v-if="!loading && !loadError">行 {{ cursor.line }}, 列 {{ cursor.column }}</span>
              <span v-if="!loading && !loadError" class="fe-statusbar__sep">·</span>
              <span v-if="!loading && !loadError">共 {{ lineCount }} 行</span>
              <span v-if="!loading && !loadError" class="fe-statusbar__sep">·</span>
              <span
                v-if="!loading && !loadError"
                :class="{ 'is-over': overSizeLimit }"
                :title="`在线编辑上限 ${formatBytes(effectiveMaxBytes)}`"
              >
                {{ formatBytes(currentBytes) }}
                <template v-if="overSizeLimit"> / 上限 {{ formatBytes(effectiveMaxBytes) }}</template>
              </span>

              <button
                v-if="!loading && !loadError && language.isJson"
                class="fe-status-pill"
                :class="jsonStatus.ok ? 'is-ok' : 'is-bad'"
                type="button"
                :title="jsonStatus.ok ? 'JSON 语法校验通过' : jsonStatus.message"
                @click="inspectJsonError"
              >
                {{ jsonStatus.ok ? "✓ JSON 有效" : "✕ JSON 语法错误" }}
              </button>
            </div>

            <div class="fe-statusbar__group">
              <span>UTF-8</span>
              <button
                class="fe-status-btn"
                type="button"
                :disabled="readOnly || loading || Boolean(loadError)"
                :title="readOnly ? `换行符：${lineEnding}` : '点击切换换行符（LF / CRLF）'"
                @click="toggleLineEnding"
              >
                {{ lineEnding }}
              </button>
              <button
                class="fe-status-btn"
                type="button"
                :disabled="loading || Boolean(loadError)"
                title="点击切换 Tab 缩进宽度（2 / 4 空格）"
                @click="toggleIndentSize"
              >
                空格: {{ indentSize }}
              </button>
            </div>
          </footer>
        </div>
      </div>
    </Transition>

    <!-- 未保存关闭确认 -->
    <Transition name="fm-sheet">
      <div v-if="open && confirmCloseOpen" class="fm-scrim fm-scrim--front" @click.self="confirmCloseOpen = false">
        <div class="fm-sheet fm-sheet--confirm" role="alertdialog" aria-modal="true" aria-labelledby="fe-unsaved-title">
          <div class="fm-sheet__icon fm-sheet__icon--blue"><Save :size="22" /></div>
          <h2 id="fe-unsaved-title" class="fm-sheet__title">有未保存的修改</h2>
          <p class="fm-sheet__desc">关闭前是否保存对「{{ fileName }}」的修改？</p>
          <div class="fe-confirm-actions">
            <button class="set-btn set-btn--primary" type="button" :disabled="saving || overSizeLimit" @click="save({ closeAfter: true })">
              {{ saving ? "保存中…" : "保存并关闭" }}
            </button>
            <button class="set-btn set-btn--ghost" type="button" :disabled="saving" @click="confirmCloseOpen = false">
              继续编辑
            </button>
            <button class="set-btn set-btn--danger" type="button" :disabled="saving" @click="discardAndClose">
              放弃修改
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 未保存重新加载确认 -->
    <Transition name="fm-sheet">
      <div v-if="open && confirmReloadOpen" class="fm-scrim fm-scrim--front" @click.self="confirmReloadOpen = false">
        <div class="fm-sheet fm-sheet--confirm" role="alertdialog" aria-modal="true" aria-labelledby="fe-reload-title">
          <div class="fm-sheet__icon fm-sheet__icon--gray"><RefreshCw :size="22" /></div>
          <h2 id="fe-reload-title" class="fm-sheet__title">重新加载文件？</h2>
          <p class="fm-sheet__desc">重新从磁盘加载将丢弃当前对「{{ fileName }}」未保存的修改。</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="confirmReloadOpen = false">取消</button>
            <button class="set-btn set-btn--danger" type="button" @click="confirmReload">重新加载</button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.fe-scrim {
  padding: 20px;
}

.fe-window {
  --fe-line-h: 21px;
  position: relative;
  z-index: 1;
  display: flex;
  width: min(94vw, 980px);
  height: min(86dvh, 720px);
  flex-direction: column;
  overflow: hidden;
  border-radius: 12px;
  background: var(--aw-bg);
  box-shadow: var(--window-shadow);
  color: var(--aw-text);
  transition: width var(--dur-base) var(--ease-apple), height var(--dur-base) var(--ease-apple),
    border-radius var(--dur-base) var(--ease-apple);
}

.fe-window.is-fullscreen {
  width: calc(100vw - 24px);
  height: calc(100dvh - 24px);
}

/* ---------- 顶部栏 ---------- */

.fe-header {
  display: flex;
  min-height: 52px;
  flex: 0 0 auto;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  border-bottom: 1px solid var(--list-separator);
  background: var(--aw-bg-alt);
  padding: 8px 12px 8px 14px;
}

.fe-header__lead {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  align-items: center;
  gap: 10px;
}

.fe-file-icon {
  display: grid;
  width: 30px;
  height: 30px;
  flex: 0 0 auto;
  place-items: center;
  border-radius: 7px;
  background: var(--fill-3);
  color: var(--aw-accent);
}

.fe-file-icon.is-code {
  background: rgb(var(--teal-rgb) / 0.16);
  color: var(--teal);
}

:global(html[data-theme="white"]) .fe-file-icon.is-code {
  background: rgb(14 147 181 / 0.12);
  color: #0e7490;
}

.fe-file-icon.is-text {
  background: rgb(var(--blue-rgb) / 0.16);
  color: var(--aw-accent);
}

.fe-header__copy {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  flex-direction: column;
  gap: 1px;
}

.fe-header__title-row {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 6px;
}

.fe-title {
  overflow: hidden;
  margin: 0;
  color: var(--aw-text-strong);
  font-family: var(--font-display);
  font-size: 14px;
  font-weight: 600;
  line-height: 1.25;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.fe-subtitle {
  overflow: hidden;
  color: var(--aw-text-3);
  font-family: var(--font-mono);
  font-size: 11px;
  line-height: 1.3;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.fe-badge {
  display: inline-flex;
  height: 19px;
  flex: 0 0 auto;
  align-items: center;
  gap: 3px;
  border-radius: 999px;
  padding: 0 7px;
  font-size: 10.5px;
  font-weight: 600;
  white-space: nowrap;
}

.fe-badge--lang {
  background: var(--fill-3);
  color: var(--aw-text-2);
}

.fe-badge--ro {
  background: var(--fill-3);
  color: var(--aw-text-2);
}

.fe-badge--saved {
  background: var(--aw-success-bg);
  color: var(--aw-success-text);
}

.fe-header__actions {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  gap: 4px;
}

.fe-header__actions .fm-icon-btn.is-on {
  background: var(--aw-active-bg);
  color: var(--aw-accent);
}

.set-btn.fe-save-btn {
  height: 28px;
  padding: 0 11px;
  font-size: 12.5px;
}

/* ---------- 查找与替换 ---------- */

.fe-findbar {
  display: flex;
  flex: 0 0 auto;
  flex-direction: column;
  gap: 6px;
  border-bottom: 1px solid var(--list-separator);
  background: var(--aw-bg-alt);
  padding: 7px 12px;
}

.fe-findbar__row {
  display: flex;
  align-items: center;
  gap: 5px;
}

.fe-find-input {
  display: inline-flex;
  height: 26px;
  min-width: 0;
  flex: 1 1 240px;
  max-width: 340px;
  align-items: center;
  gap: 6px;
  border-radius: 6px;
  background: var(--fill-4);
  box-shadow: inset 0 0 0 0.5px var(--aw-border-2);
  padding: 0 8px;
  color: var(--aw-text-3);
}

.fe-find-input:focus-within {
  box-shadow: 0 0 0 2.5px rgb(var(--blue-rgb) / 0.45);
}

.fe-find-input input {
  min-width: 0;
  flex: 1 1 auto;
  border: 0;
  outline: 0;
  background: transparent;
  color: var(--aw-text-strong);
  font-family: var(--font-mono);
  font-size: 12px;
}

.fe-find-input input::placeholder {
  color: var(--aw-text-4);
  font-family: var(--font-sans);
}

.fe-find-count {
  flex: 0 0 auto;
  color: var(--aw-text-3);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.fe-find-count.is-empty {
  color: var(--aw-danger-text);
}

.fe-find-btn {
  display: grid;
  width: 24px;
  height: 24px;
  flex: 0 0 auto;
  place-items: center;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--aw-text-2);
  cursor: pointer;
  transition: background-color var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out);
}

.fe-find-btn:hover:not(:disabled) {
  background: var(--fill-3);
  color: var(--aw-text-strong);
}

.fe-find-btn.is-on {
  background: var(--aw-active-bg);
  color: var(--aw-accent);
}

.fe-find-btn:disabled {
  cursor: default;
  opacity: 0.35;
}

.set-btn.fe-replace-btn {
  height: 26px;
  padding: 0 9px;
  font-size: 12px;
}

/* ---------- 提示 / 冲突条 ---------- */

.fe-banner {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  gap: 8px;
  border-bottom: 1px solid var(--list-separator);
  padding: 7px 12px;
  font-size: 12px;
  line-height: 1.45;
}

.fe-banner--warn {
  background: var(--aw-warning-bg);
  color: var(--aw-warning-text);
}

.fe-banner--error {
  background: var(--aw-danger-bg);
  color: var(--aw-danger-text);
}

.fe-banner--ok {
  background: var(--aw-success-bg);
  color: var(--aw-success-text);
}

.fe-banner__icon {
  flex: 0 0 auto;
}

.fe-banner__text {
  min-width: 0;
  flex: 1 1 auto;
  overflow-wrap: anywhere;
}

.fe-banner__actions {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  gap: 6px;
}

.set-btn.fe-banner__btn {
  height: 24px;
  padding: 0 9px;
  font-size: 11.5px;
}

/* ---------- 编辑主体 ---------- */

.fe-body {
  position: relative;
  display: flex;
  min-height: 0;
  flex: 1 1 auto;
  background: var(--aw-bg);
}

.fe-state {
  display: flex;
  width: 100%;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 28px 20px;
  color: var(--aw-text-3);
  text-align: center;
}

.fe-state strong {
  color: var(--aw-text-strong);
  font-size: 14px;
  font-weight: 600;
}

.fe-state > span {
  max-width: 440px;
  font-size: 12.5px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}

.fe-state--error > svg {
  color: var(--aw-danger-text);
}

.fe-state__actions {
  display: flex;
  gap: 8px;
  margin-top: 8px;
}

.fe-editor {
  display: flex;
  width: 100%;
  min-width: 0;
  min-height: 0;
  flex: 1 1 auto;
  background: var(--surface-inset);
}

.fe-gutter {
  position: relative;
  width: calc(var(--fe-digits, 3) * 1ch + 24px);
  flex: 0 0 auto;
  overflow: hidden;
  border-right: 1px solid var(--list-separator);
  background: var(--aw-bg-alt);
  color: var(--aw-text-4);
  font-family: var(--font-mono);
  font-size: 12.5px;
  font-variant-numeric: tabular-nums;
  line-height: var(--fe-line-h);
  text-align: right;
  user-select: none;
  cursor: pointer;
}

.fe-gutter__inner {
  position: relative;
  padding: 12px 10px 28px 8px;
}

.fe-gutter__nums {
  margin: 0;
  font: inherit;
  line-height: var(--fe-line-h);
}

.fe-gutter__active {
  position: absolute;
  top: 12px;
  right: 0;
  left: 0;
  height: var(--fe-line-h);
  background: rgb(var(--blue-rgb) / 0.12);
  padding: 0 10px 0 8px;
  color: var(--aw-accent);
  font-weight: 600;
  pointer-events: none;
}

.fe-textarea {
  min-width: 0;
  min-height: 0;
  flex: 1 1 auto;
  border: 0;
  outline: 0;
  background: transparent;
  padding: 12px 16px 28px 14px;
  color: var(--aw-text-strong);
  font-family: var(--font-mono);
  font-size: 12.5px;
  line-height: var(--fe-line-h);
  tab-size: 2;
  white-space: pre;
  overflow: auto;
  overscroll-behavior: contain;
  resize: none;
}

.fe-editor.is-wrap .fe-textarea {
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.fe-editor.is-readonly .fe-textarea {
  color: var(--aw-text);
}

/* ---------- 底部状态栏 ---------- */

.fe-statusbar {
  display: flex;
  height: 28px;
  flex: 0 0 auto;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  border-top: 1px solid var(--list-separator);
  background: var(--aw-bg-alt);
  padding: 0 12px;
  color: var(--aw-text-3);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.fe-statusbar__group {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
}

.fe-statusbar__sep {
  color: var(--aw-text-4);
}

.fe-statusbar .is-over {
  color: var(--aw-danger-text);
  font-weight: 600;
}

.fe-status-btn,
.fe-status-pill {
  display: inline-flex;
  height: 20px;
  align-items: center;
  border: 0;
  border-radius: 4px;
  background: transparent;
  padding: 0 6px;
  color: var(--aw-text-2);
  font: inherit;
  font-size: 11px;
  cursor: pointer;
  transition: background-color var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out);
}

.fe-status-btn:hover:not(:disabled) {
  background: var(--fill-4);
  color: var(--aw-text-strong);
}

.fe-status-btn:disabled {
  cursor: default;
  opacity: 0.7;
}

.fe-status-pill {
  margin-left: 4px;
  border-radius: 999px;
  font-weight: 600;
}

.fe-status-pill.is-ok {
  background: var(--aw-success-bg);
  color: var(--aw-success-text);
  cursor: default;
}

.fe-status-pill.is-bad {
  background: var(--aw-danger-bg);
  color: var(--aw-danger-text);
}

.fe-status-pill.is-bad:hover {
  filter: brightness(1.06);
}

/* ---------- 离开确认三按钮纵向排列（macOS sheet 风格） ---------- */

.fe-confirm-actions {
  display: flex;
  flex-direction: column;
  gap: 7px;
  margin-top: 14px;
}

.fe-confirm-actions > .set-btn {
  width: 100%;
  justify-content: center;
}

/* ---------- 动画与响应式 ---------- */

:global(.fm-sheet-enter-active) .fe-window,
:global(.fm-sheet-leave-active) .fe-window {
  transition: transform var(--dur-sheet) var(--ease-sheet), opacity var(--dur-base) var(--ease-out);
}

:global(.fm-sheet-enter-from) .fe-window,
:global(.fm-sheet-leave-to) .fe-window {
  transform: scale(0.97);
  opacity: 0;
}

@media (max-width: 639px) {
  .fe-scrim {
    padding: 0;
  }

  .fe-window,
  .fe-window.is-fullscreen {
    width: 100%;
    height: 100%;
    max-height: 100dvh;
    border-radius: 0;
  }

  .fe-header {
    flex-wrap: wrap;
    gap: 8px;
    padding: 8px 10px;
  }

  .fe-header__actions {
    width: 100%;
    justify-content: flex-end;
  }

  .fe-fullscreen-btn {
    display: none;
  }

  .fe-statusbar {
    height: 30px;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .fe-statusbar::-webkit-scrollbar {
    display: none;
  }
}
</style>
