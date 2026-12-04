<script setup lang="ts">
/**
 * 文件 — 与「系统设置 / 启动台 / 备份」同源的 macOS 访达（Finder）窗口。
 *
 * 结构与 SettingsPage 一致（窗口外壳见 styles/window.css）：
 *  - 左栏（全高通透侧栏）：顶部交通灯 + 搜索框（⌘F）+「位置」（真实文件根，访达蓝线性图标）+「其他 › 废纸篓」；
 *  - 右栏：52px 统一工具栏（‹ 返回上级 + 当前文件夹名 | 视图分段器 + 多选 + 新建文件 + 新建文件夹 + 刷新 + 上传）
 *          + 唯一滚动的文件画布（支持空白处/项目/多选右键菜单、多选压缩 ZIP、解压 ZIP、页内直接下载）
 *          + 28px 底栏（路径栏 + 数量 / 权限 / 上传上限）；
 *  - ≤899px：iOS 导航栏「‹ 桌面」+ 搜索、废纸篓与位置胶囊。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRouter } from "vue-router";
import {
  Archive,
  ArchiveRestore,
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Eye,
  File,
  FileArchive,
  FileCode2,
  FilePenLine,
  FilePlus,
  FileText,
  Film,
  Folder,
  FolderOpen,
  FolderPlus,
  Grid2X2,
  Image as ImageIcon,
  List,
  ListChecks,
  Lock,
  MoreHorizontal,
  Music,
  PackageOpen,
  Pencil,
  RefreshCw,
  Search,
  Scissors,
  ShieldAlert,
  Trash2,
  Upload,
  X,
} from "lucide-vue-next";
import {
  compressFiles,
  copyFile,
  createFile,
  createFolder,
  deleteFile,
  emptyTrash,
  extractZip,
  fileDownloadUrl,
  fileErrorText,
  filesDownloadZipUrl,
  getFileRoots,
  listFiles,
  listTrash,
  moveFile,
  renameFile,
  restoreTrash,
  uploadFile,
  type FileEntry,
  type FileRoot,
  type FileTrashEntry,
} from "@/api/client";
import FileEditorModal from "@/components/FileEditorModal.vue";
import { authState } from "@/stores/auth";
import WindowControls from "@/components/WindowControls.vue";
import { useModalKeyboard } from "@/composables/useFocusTrap";
import {
  ensureZipExtension,
  isZipFilename,
  suggestExtractDirName,
  suggestZipArchiveName,
  triggerDirectDownload,
  validateSingleName,
} from "@/lib/fileActions";
import { detectFileLanguage, isEditableEntry, isEditableFilename } from "@/lib/fileEditor";
import { formatBytes, formatDateTime } from "@/utils/format";

type FileKind = "image" | "video" | "audio" | "archive" | "code" | "text" | "other";
type ViewMode = "grid" | "list";
type MenuKind = "canvas" | "entry" | "selection";

const QUICK_FILE_EXTENSIONS = [".txt", ".json", ".yaml", ".py", ".md", ".sh", ".env"] as const;
const MAX_DOWNLOAD_ZIP_URL_LENGTH = 6000;

const router = useRouter();

/* ---------- 真实数据 ---------- */

const roots = ref<FileRoot[]>([]);
const maxUploadBytes = ref(2 * 1024 ** 3);
const maxEditBytes = ref(2 * 1024 ** 2);
const rootsLoading = ref(true);
const rootsError = ref("");
const activeRootId = ref("");
const activeRoot = computed<FileRoot | null>(
  () => roots.value.find((root) => root.id === activeRootId.value) ?? roots.value[0] ?? null,
);
const readOnly = computed(() => activeRoot.value?.mode === "ro");
const hasRoots = computed(() => roots.value.length > 0);

const currentPath = ref("");
const entries = ref<FileEntry[]>([]);
const total = ref(0);
const listLoading = ref(false);
const listError = ref("");
const keyword = ref("");
const searchInput = ref<HTMLInputElement | null>(null);
const viewMode = ref<ViewMode>("grid");
const canvas = ref<HTMLElement | null>(null);
const scrolled = ref(false);
const scrollY = ref(0);
const dragActive = ref(false);
/** <900px 时侧栏收折为顶部胶囊导航，这里只用来切换分组标题的措辞。 */
const mediaQueryMobile = ref(false);
let mediaQuery: MediaQueryList | null = null;
function syncMediaQuery() {
  mediaQueryMobile.value = mediaQuery?.matches ?? false;
}
let dragDepth = 0;

const upload = ref({ active: false, name: "", percent: 0, index: 0, total: 0, error: "" });
const fileInput = ref<HTMLInputElement | null>(null);

/* ---------- 轻量反馈条（压缩 / 解压 / 下载提示） ---------- */

interface ActionNotice {
  text: string;
  error?: boolean;
  downloadEntry?: FileEntry;
}

const actionNotice = ref<ActionNotice | null>(null);
let noticeTimer: number | null = null;

function showNotice(notice: ActionNotice, autoHideMs = 5200) {
  if (noticeTimer !== null) {
    window.clearTimeout(noticeTimer);
    noticeTimer = null;
  }
  actionNotice.value = notice;
  if (autoHideMs > 0) {
    noticeTimer = window.setTimeout(() => {
      actionNotice.value = null;
      noticeTimer = null;
    }, autoHideMs);
  }
}

function dismissNotice() {
  if (noticeTimer !== null) {
    window.clearTimeout(noticeTimer);
    noticeTimer = null;
  }
  actionNotice.value = null;
}

/* ---------- 多选状态 ---------- */

const selectionMode = ref(false);
const selectedPaths = ref<string[]>([]);
const lastAnchorPath = ref<string | null>(null);

/* ---------- 弹窗状态 ---------- */

const createFileOpen = ref(false);
const createFileDir = ref("");
const createFileName = ref("");
const createFileOpenAfter = ref(true);
const createFileError = ref("");
const createFileBusy = ref(false);
const createFileRef = ref<HTMLElement | null>(null);
const createFileInputRef = ref<HTMLInputElement | null>(null);

const mkdirOpen = ref(false);
const mkdirDir = ref("");
const mkdirName = ref("");
const mkdirError = ref("");
const mkdirBusy = ref(false);
const mkdirRef = ref<HTMLElement | null>(null);
const mkdirInputRef = ref<HTMLInputElement | null>(null);

const compressOpen = ref(false);
const compressTargets = ref<FileEntry[]>([]);
const compressName = ref("");
const compressOverwrite = ref(false);
const compressDownloadAfter = ref(false);
const compressError = ref("");
const compressBusy = ref(false);
const compressRef = ref<HTMLElement | null>(null);
const compressInputRef = ref<HTMLInputElement | null>(null);

const extractOpen = ref(false);
const extractTarget = ref<FileEntry | null>(null);
const extractDest = ref("");
const extractOverwrite = ref(false);
const extractError = ref("");
const extractBusy = ref(false);
const extractRef = ref<HTMLElement | null>(null);
const extractInputRef = ref<HTMLInputElement | null>(null);

const renameOpen = ref(false);
const renameTarget = ref<FileEntry | null>(null);
const renameName = ref("");
const renameError = ref("");
const renameBusy = ref(false);
const renameRef = ref<HTMLElement | null>(null);
const renameInputRef = ref<HTMLInputElement | null>(null);

const transferOpen = ref(false);
const transferMode = ref<"move" | "copy">("move");
const transferTarget = ref<FileEntry | null>(null);
const transferRootId = ref("");
const transferDest = ref("");
const transferError = ref("");
const transferBusy = ref(false);
const transferRef = ref<HTMLElement | null>(null);

const deleteOpen = ref(false);
const deleteTarget = ref<FileEntry | null>(null);
const deleteError = ref("");
const deleteBusy = ref(false);
const deleteRef = ref<HTMLElement | null>(null);

const batchDeleteOpen = ref(false);
const batchDeleteTargets = ref<FileEntry[]>([]);
const batchDeleteError = ref("");
const batchDeleteBusy = ref(false);
const batchDeleteRef = ref<HTMLElement | null>(null);

const trashOpen = ref(false);
const trashRootId = ref("");
const trashEntries = ref<FileTrashEntry[]>([]);
const trashLoading = ref(false);
const trashError = ref("");
const trashBusy = ref(false);
const trashRef = ref<HTMLElement | null>(null);
const emptyOpen = ref(false);
const emptyBusy = ref(false);
const emptyRef = ref<HTMLElement | null>(null);

const editorOpen = ref(false);
const editorTarget = ref<FileEntry | null>(null);

const trashRoot = computed<FileRoot | null>(() => roots.value.find((root) => root.id === trashRootId.value) ?? null);
const trashReadOnly = computed(() => trashRoot.value?.mode === "ro");

/* ---------- 派生视图 ---------- */

const breadcrumbs = computed(() => {
  const parts = currentPath.value.split("/").filter(Boolean);
  return parts.map((name, index) => ({ name, path: parts.slice(0, index + 1).join("/") }));
});

const searching = computed(() => keyword.value.trim().length > 0);

const visibleEntries = computed(() => {
  const needle = keyword.value.trim().toLowerCase();
  const filtered = needle ? entries.value.filter((entry) => entry.name.toLowerCase().includes(needle)) : entries.value;
  return [...filtered].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    return a.name.localeCompare(b.name, "zh-CN");
  });
});

const selectedSet = computed(() => new Set(selectedPaths.value));
const selectedEntries = computed(() => visibleEntries.value.filter((entry) => selectedSet.value.has(entry.path)));
const selectedCount = computed(() => selectedEntries.value.length);
const allVisibleSelected = computed(
  () => visibleEntries.value.length > 0 && selectedEntries.value.length === visibleEntries.value.length,
);
const showSelectionUI = computed(() => selectionMode.value || selectedCount.value > 0);

function formatLocationFor(dir: string): string {
  const root = activeRoot.value?.label || "文件";
  const normalized = normalizePath(dir);
  return normalized ? `${root} / ${normalized.split("/").filter(Boolean).join(" / ")}` : root;
}

const locationLabel = computed(() => formatLocationFor(currentPath.value));
const createFileLocationLabel = computed(() => formatLocationFor(createFileDir.value));
const mkdirLocationLabel = computed(() => formatLocationFor(mkdirDir.value));
const createFileIsEditable = computed(() => {
  const name = createFileName.value.trim();
  return Boolean(name) && !validateSingleName(name) && isEditableFilename(name);
});

/** 工具栏标题：当前文件夹名（最后一段面包屑），在根目录时为位置名称。 */
const folderTitle = computed(() => breadcrumbs.value[breadcrumbs.value.length - 1]?.name || activeRoot.value?.label || "文件");
const uploadLimitLabel = computed(() => formatBytes(maxUploadBytes.value));
const countLabel = computed(() => {
  if (selectedCount.value > 0) {
    return `已选 ${selectedCount.value} / 共 ${entries.value.length} 项`;
  }
  return searching.value
    ? `显示 ${visibleEntries.value.length} / 共 ${entries.value.length} 项`
    : `共 ${entries.value.length} 项`;
});

/** 访达式文件夹：所有文件夹同一种蓝色；常见目录名在前页压印一个深色符号（下载 / 文档 / 照片 / 影视 / 音乐）。 */
function folderGlyph(name: string): typeof File | null {
  const key = name.toLowerCase();
  if (/download|下载/.test(key)) return Download;
  if (/document|docs|文档/.test(key)) return FileText;
  if (/photo|image|picture|gallery|照片|相册|图片/.test(key)) return ImageIcon;
  if (/movie|media|video|影视|视频|影音|电影/.test(key)) return Film;
  if (/music|audio|音乐/.test(key)) return Music;
  return null;
}

function fileKind(entry: FileEntry): FileKind {
  const extension = entry.name.includes(".") ? entry.name.split(".").pop()!.toLowerCase() : "";
  if (["png", "jpg", "jpeg", "gif", "webp", "avif", "bmp", "heic", "tiff"].includes(extension)) return "image";
  if (["mp4", "mkv", "avi", "mov", "webm", "m4v", "flv"].includes(extension)) return "video";
  if (["mp3", "flac", "wav", "m4a", "aac", "ogg", "opus"].includes(extension)) return "audio";
  if (["zip", "tar", "gz", "tgz", "7z", "rar", "xz", "bz2"].includes(extension)) return "archive";
  if (isEditableEntry(entry)) {
    return detectFileLanguage(entry.name).isCode ? "code" : "text";
  }
  if (extension === "pdf") return "text";
  return "other";
}

const KIND_ICONS: Record<FileKind, typeof File> = {
  image: ImageIcon,
  video: Film,
  audio: Music,
  archive: FileArchive,
  code: FileCode2,
  text: FileText,
  other: File,
};

function fileIcon(entry: FileEntry) {
  return KIND_ICONS[fileKind(entry)];
}

function fileExtension(entry: FileEntry): string {
  return entry.name.includes(".") ? entry.name.split(".").pop()!.toUpperCase().slice(0, 4) : "";
}

function entryMeta(entry: FileEntry): string {
  return entry.isDir ? "文件夹" : formatBytes(entry.size);
}

function formatDate(value?: string): string {
  return value ? formatDateTime(value) : "—";
}

function joinPath(base: string, name: string): string {
  return [base, name].map(normalizePath).filter(Boolean).join("/");
}

function normalizePath(value: string): string {
  return value.replace(/^\/+|\/+$/g, "");
}

function parentPath(path: string): string {
  const parts = path.split("/").filter(Boolean);
  parts.pop();
  return parts.join("/");
}

/* ---------- 多选操作 ---------- */

function isSelected(entry: FileEntry): boolean {
  return selectedSet.value.has(entry.path);
}

function clearSelection(exitMode = true) {
  selectedPaths.value = [];
  lastAnchorPath.value = null;
  if (exitMode) selectionMode.value = false;
}

function toggleSelectionMode() {
  if (selectionMode.value || selectedCount.value > 0) {
    clearSelection(true);
    return;
  }
  selectionMode.value = true;
}

function toggleSelectAll() {
  if (allVisibleSelected.value) {
    selectedPaths.value = [];
    lastAnchorPath.value = null;
    return;
  }
  selectedPaths.value = visibleEntries.value.map((entry) => entry.path);
  lastAnchorPath.value = visibleEntries.value[visibleEntries.value.length - 1]?.path ?? null;
}

function toggleSelectEntry(entry: FileEntry, shiftKey = false) {
  const list = visibleEntries.value;
  if (shiftKey && lastAnchorPath.value) {
    const start = list.findIndex((item) => item.path === lastAnchorPath.value);
    const end = list.findIndex((item) => item.path === entry.path);
    if (start >= 0 && end >= 0) {
      const [low, high] = start < end ? [start, end] : [end, start];
      const next = new Set(selectedPaths.value);
      for (let idx = low; idx <= high; idx += 1) {
        next.add(list[idx].path);
      }
      selectedPaths.value = Array.from(next);
      return;
    }
  }
  const next = new Set(selectedPaths.value);
  if (next.has(entry.path)) {
    next.delete(entry.path);
  } else {
    next.add(entry.path);
  }
  selectedPaths.value = Array.from(next);
  lastAnchorPath.value = entry.path;
}

function pruneSelection() {
  if (!selectedPaths.value.length) return;
  const available = new Set(entries.value.map((entry) => entry.path));
  selectedPaths.value = selectedPaths.value.filter((item) => available.has(item));
  if (lastAnchorPath.value && !available.has(lastAnchorPath.value)) {
    lastAnchorPath.value = null;
  }
}

function onEntryClick(entry: FileEntry, event: MouseEvent) {
  if (event.metaKey || event.ctrlKey) {
    event.preventDefault();
    toggleSelectEntry(entry, false);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    toggleSelectEntry(entry, true);
    return;
  }
  if (selectionMode.value) {
    event.preventDefault();
    toggleSelectEntry(entry, false);
    return;
  }
  openEntry(entry);
}

function onCanvasClick(event: MouseEvent) {
  if (selectionMode.value || !selectedCount.value) return;
  const target = event.target as HTMLElement | null;
  if (!target) return;
  if (target.closest(".fm-tile, .fm-table__row, .fm-table__head, .fm-selection-bar, .fm-upload, .fm-notice, button, a, input")) {
    return;
  }
  clearSelection(false);
}

/* ---------- 数据装载 ---------- */

async function loadRoots() {
  rootsLoading.value = true;
  rootsError.value = "";
  try {
    const result = await getFileRoots();
    roots.value = result.roots;
    maxUploadBytes.value = result.maxUploadBytes || 2 * 1024 ** 3;
    maxEditBytes.value = result.maxEditBytes || 2 * 1024 ** 2;
    if (!result.roots.length) {
      entries.value = [];
      total.value = 0;
      clearSelection(true);
      return;
    }
    const saved = window.localStorage.getItem("1nas.files.root") || "";
    if (!activeRootId.value || !roots.value.some((root) => root.id === activeRootId.value)) {
      activeRootId.value = roots.value.some((root) => root.id === saved) ? saved : roots.value[0].id;
    }
    await loadDir(currentPath.value);
  } catch (error) {
    rootsError.value = fileErrorText(error);
  } finally {
    rootsLoading.value = false;
  }
}

async function loadDir(path: string = currentPath.value) {
  const root = activeRoot.value;
  if (!root) return;
  listLoading.value = true;
  listError.value = "";
  try {
    const result = await listFiles(root.id, normalizePath(path));
    currentPath.value = normalizePath(result.path);
    entries.value = result.entries;
    total.value = result.total;
    pruneSelection();
  } catch (error) {
    listError.value = fileErrorText(error);
    entries.value = [];
    total.value = 0;
    clearSelection(false);
  } finally {
    listLoading.value = false;
  }
}

function onCanvasScroll(event: Event) {
  const top = (event.target as HTMLElement).scrollTop;
  scrollY.value = top;
  scrolled.value = top > 4;
}

watch(currentPath, async () => {
  clearSelection(true);
  await nextTick();
  canvas.value?.scrollTo({ top: 0 });
  scrollY.value = 0;
  scrolled.value = false;
});

function selectRoot(id: string) {
  if (!id || id === activeRoot.value?.id) return;
  activeRootId.value = id;
  window.localStorage.setItem("1nas.files.root", id);
  currentPath.value = "";
  keyword.value = "";
  clearSelection(true);
  void loadDir("");
}

function navigate(path: string) {
  if (path === currentPath.value) return;
  currentPath.value = path;
  void loadDir(path);
}

function goParent() {
  if (!currentPath.value) return;
  navigate(parentPath(currentPath.value));
}

/** 访达刷新：保留滚动位置，不闪加载态。 */
async function refresh() {
  const root = activeRoot.value;
  if (!root) return;
  try {
    const result = await listFiles(root.id, normalizePath(currentPath.value));
    currentPath.value = normalizePath(result.path);
    entries.value = result.entries;
    total.value = result.total;
    listError.value = "";
    pruneSelection();
  } catch (error) {
    listError.value = fileErrorText(error);
  }
  await nextTick();
  canvas.value?.scrollTo({ top: scrollY.value });
}

function openEditor(entry: FileEntry) {
  if (!activeRoot.value || entry.isDir) return;
  editorTarget.value = entry;
  editorOpen.value = true;
}

function closeEditor() {
  editorOpen.value = false;
}

async function handleEditorSaved(updated: FileEntry) {
  const index = entries.value.findIndex((item) => item.path === updated.path);
  if (index >= 0) {
    entries.value[index] = { ...entries.value[index], ...updated };
  }
  await refresh();
}

function openEntry(entry: FileEntry) {
  if (entry.isDir) {
    navigate(joinPath(currentPath.value, entry.name));
    return;
  }
  if (isEditableEntry(entry)) {
    openEditor(entry);
    return;
  }
  downloadEntry(entry);
}

/** 在当前页面直接下载，不再打开新标签页。 */
function downloadEntry(entry: FileEntry) {
  if (!activeRoot.value || entry.isDir) return;
  triggerDirectDownload(fileDownloadUrl(activeRoot.value.id, entry.path), entry.name);
}

/** 将单个文件夹或多个选中项目在当前页面直接打包为 ZIP 流下载。 */
function downloadEntriesAsZip(items: FileEntry[]) {
  if (!activeRoot.value || !items.length) return;
  const archiveName = suggestZipArchiveName(items, folderTitle.value, []);
  const url = filesDownloadZipUrl(
    activeRoot.value.id,
    items.map((item) => item.path),
    archiveName,
  );
  if (url.length > MAX_DOWNLOAD_ZIP_URL_LENGTH) {
    if (!readOnly.value) {
      openCompress(items, true);
      return;
    }
    showNotice({ text: "所选项目过多，请分批打包下载。", error: true }, 6000);
    return;
  }
  triggerDirectDownload(url, archiveName);
  showNotice({ text: `正在当前页面打包下载 ${archiveName}…` }, 3200);
}

/* ---------- 搜索（侧栏固定展开输入框，实时筛选当前目录） ---------- */

function clearSearch(focus = true) {
  keyword.value = "";
  if (focus) searchInput.value?.focus();
}

function onSearchKeydown(event: KeyboardEvent) {
  if (event.key === "Escape" && keyword.value) {
    event.stopPropagation();
    clearSearch(false);
  }
}

/* ---------- 右键 / “···” 菜单 ---------- */

interface MenuItem {
  key: string;
  label: string;
  icon: typeof File;
  danger?: boolean;
  /** 与上一组之间画一条 macOS 菜单分隔线 */
  divider?: boolean;
}

const menuOpen = ref(false);
const menuAt = ref({ x: 0, y: 0 });
const menuKind = ref<MenuKind>("entry");
const menuTarget = ref<FileEntry | null>(null);

const menuItems = computed<MenuItem[]>(() => {
  if (menuKind.value === "canvas") {
    const items: MenuItem[] = [];
    if (!readOnly.value && hasRoots.value) {
      items.push(
        { key: "new-file", label: "新建文件…", icon: FilePlus },
        { key: "new-folder", label: "新建文件夹…", icon: FolderPlus },
        { key: "upload", label: "上传文件…", icon: Upload, divider: true },
      );
    }
    if (hasRoots.value) {
      if (visibleEntries.value.length > 0) {
        items.push({
          key: "select-all",
          label: allVisibleSelected.value ? "取消全选" : "全选",
          icon: ListChecks,
          divider: items.length > 0,
        });
      }
      items.push({
        key: "refresh",
        label: "刷新",
        icon: RefreshCw,
        divider: items.length > 0 && visibleEntries.value.length === 0,
      });
    }
    return items;
  }

  if (menuKind.value === "selection") {
    const count = selectedCount.value;
    const items: MenuItem[] = [];
    if (!readOnly.value) {
      items.push({ key: "compress-selected", label: `压缩所选 ${count} 项为 ZIP…`, icon: FileArchive });
    }
    items.push({ key: "download-zip-selected", label: `打包下载 (${count} 项)`, icon: Download });
    if (!readOnly.value) {
      items.push({ key: "delete-selected", label: `移到废纸篓（${count} 项）`, icon: Trash2, danger: true, divider: true });
    }
    items.push({ key: "clear-selection", label: "取消选择", icon: X, divider: true });
    return items;
  }

  const entry = menuTarget.value;
  if (!entry) return [];
  const items: MenuItem[] = [];
  if (entry.isDir) {
    items.push({ key: "open", label: "打开", icon: FolderOpen });
    if (!readOnly.value) {
      items.push(
        { key: "new-file-in", label: "在此新建文件…", icon: FilePlus, divider: true },
        { key: "new-folder-in", label: "在此新建文件夹…", icon: FolderPlus },
        { key: "compress-one", label: "压缩为 ZIP…", icon: FileArchive, divider: true },
      );
    }
    items.push({ key: "download-zip-one", label: "打包下载 (ZIP)", icon: Download, divider: readOnly.value });
  } else {
    if (isEditableEntry(entry)) {
      items.push({
        key: "edit",
        label: readOnly.value ? "查看内容" : "编辑",
        icon: readOnly.value ? Eye : FilePenLine,
      });
    }
    items.push({ key: "download", label: "下载", icon: Download });
    if (!readOnly.value) {
      items.push({ key: "compress-one", label: "压缩为 ZIP…", icon: FileArchive, divider: true });
      if (isZipFilename(entry.name)) {
        items.push({ key: "extract-one", label: "解压 ZIP…", icon: PackageOpen });
      }
    }
  }
  if (!readOnly.value) {
    items.push(
      { key: "rename", label: "重命名…", icon: Pencil, divider: true },
      { key: "move", label: "移动到…", icon: Scissors, divider: true },
      { key: "copy", label: "复制到…", icon: Copy },
      { key: "delete", label: "移到废纸篓", icon: Trash2, danger: true, divider: true },
    );
  }
  return items;
});

function positionMenu(event: MouseEvent, items: MenuItem[]) {
  const width = 224;
  const dividers = items.filter((item) => item.divider).length;
  const height = items.length * 24 + dividers * 11 + 38;
  // 键盘触发（Enter / 空格）没有鼠标坐标：菜单从「···」按钮的下沿展开
  let x = event.clientX;
  let y = event.clientY;
  const anchor = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
  if (!x && !y && anchor) {
    const rect = anchor.getBoundingClientRect();
    x = rect.left;
    y = rect.bottom + 4;
  }
  menuAt.value = {
    x: Math.max(8, Math.min(x, window.innerWidth - width - 10)),
    y: Math.max(8, Math.min(y, window.innerHeight - height - 10)),
  };
}

function openMenu(entry: FileEntry, event: MouseEvent, forceSingle = false) {
  if (!forceSingle && selectedCount.value > 1 && isSelected(entry)) {
    menuKind.value = "selection";
    menuTarget.value = entry;
  } else {
    menuKind.value = "entry";
    menuTarget.value = entry;
  }
  positionMenu(event, menuItems.value);
  menuOpen.value = true;
  void nextTick(() => window.addEventListener("scroll", closeMenu, { once: true, capture: true }));
}

function openCanvasMenu(event: MouseEvent) {
  if (!hasRoots.value || rootsLoading.value) return;
  menuKind.value = "canvas";
  menuTarget.value = null;
  if (!menuItems.value.length) return;
  positionMenu(event, menuItems.value);
  menuOpen.value = true;
  void nextTick(() => window.addEventListener("scroll", closeMenu, { once: true, capture: true }));
}

function closeMenu() {
  menuOpen.value = false;
}

function handleMenu(key: string) {
  const entry = menuTarget.value;
  menuOpen.value = false;
  if (key === "new-file") {
    openCreateFile(currentPath.value);
    return;
  }
  if (key === "new-folder") {
    openMkdir(currentPath.value);
    return;
  }
  if (key === "upload") {
    triggerUpload();
    return;
  }
  if (key === "select-all") {
    toggleSelectAll();
    return;
  }
  if (key === "refresh") {
    void refresh();
    return;
  }
  if (key === "compress-selected") {
    openCompress(selectedEntries.value);
    return;
  }
  if (key === "download-zip-selected") {
    downloadEntriesAsZip(selectedEntries.value);
    return;
  }
  if (key === "delete-selected") {
    openBatchDelete(selectedEntries.value);
    return;
  }
  if (key === "clear-selection") {
    clearSelection(true);
    return;
  }
  if (!entry) return;
  if (key === "open") openEntry(entry);
  else if (key === "edit") openEditor(entry);
  else if (key === "download") downloadEntry(entry);
  else if (key === "download-zip-one") downloadEntriesAsZip([entry]);
  else if (key === "new-file-in") openCreateFile(entry.path);
  else if (key === "new-folder-in") openMkdir(entry.path);
  else if (key === "compress-one") openCompress([entry]);
  else if (key === "extract-one") openExtract(entry);
  else if (key === "rename") openRename(entry);
  else if (key === "move") openTransfer("move", entry);
  else if (key === "copy") openTransfer("copy", entry);
  else if (key === "delete") openDelete(entry);
}

/* ---------- 上传 ---------- */

function triggerUpload() {
  if (readOnly.value || !activeRoot.value) return;
  fileInput.value?.click();
}

async function uploadFiles(files: File[]) {
  const root = activeRoot.value;
  if (!files.length || !root) return;
  if (readOnly.value) {
    upload.value = { active: true, name: "", percent: 0, index: 0, total: 0, error: "该位置为只读，无法上传文件。" };
    return;
  }
  upload.value = { active: true, name: "", percent: 0, index: 0, total: files.length, error: "" };
  try {
    for (const [index, file] of files.entries()) {
      if (file.size > maxUploadBytes.value) {
        upload.value.error = `${file.name} 超过单文件上限 ${uploadLimitLabel.value}`;
        return;
      }
      upload.value.index = index + 1;
      upload.value.name = file.name;
      upload.value.percent = 0;
      await uploadFile({ rootId: root.id, path: currentPath.value, file, csrfToken: authState.csrfToken }, (percent) => {
        upload.value.percent = percent;
      });
    }
    upload.value.percent = 100;
    await loadDir(currentPath.value);
    await nextTick();
    canvas.value?.scrollTo({ top: scrollY.value });
    window.setTimeout(() => {
      if (!upload.value.error) upload.value.active = false;
    }, 1600);
  } catch (error) {
    upload.value.error = fileErrorText(error);
  }
}

async function handleFileInput(event: Event) {
  const input = event.target as HTMLInputElement;
  const files = Array.from(input.files ?? []);
  input.value = "";
  await uploadFiles(files);
}

function dismissUpload() {
  upload.value.active = false;
  upload.value.error = "";
}

/* ---------- 拖拽上传 ---------- */

function onDragEnter(event: DragEvent) {
  if (readOnly.value || !event.dataTransfer?.types.includes("Files")) return;
  dragDepth += 1;
  dragActive.value = true;
}

function onDragLeave() {
  dragDepth = Math.max(0, dragDepth - 1);
  if (!dragDepth) dragActive.value = false;
}

function onDrop(event: DragEvent) {
  dragDepth = 0;
  dragActive.value = false;
  const files = Array.from(event.dataTransfer?.files ?? []);
  void uploadFiles(files);
}

/* ---------- 新建文件 ---------- */

function openCreateFile(targetDir: string = currentPath.value) {
  if (readOnly.value || !activeRoot.value) return;
  createFileDir.value = normalizePath(targetDir);
  createFileName.value = "";
  createFileOpenAfter.value = true;
  createFileError.value = "";
  createFileOpen.value = true;
  void nextTick(() => createFileInputRef.value?.focus());
}

function applyQuickExtension(ext: string) {
  const current = createFileName.value.trim();
  if (ext === ".env") {
    createFileName.value = current && !current.startsWith(".") ? `${current}.env` : ".env";
  } else if (!current) {
    createFileName.value = `untitled${ext}`;
  } else if (current.toLowerCase().endsWith(ext)) {
    // 已经是该后缀时保持不变
  } else {
    const dot = current.lastIndexOf(".");
    const stem = dot > 0 ? current.slice(0, dot) : current;
    createFileName.value = `${stem}${ext}`;
  }
  createFileError.value = "";
  void nextTick(() => {
    const input = createFileInputRef.value;
    if (!input) return;
    input.focus();
    const dot = createFileName.value.lastIndexOf(".");
    if (dot > 0) {
      input.setSelectionRange(0, dot);
    } else {
      input.select();
    }
  });
}

async function submitCreateFile() {
  const name = createFileName.value.trim();
  const validation = validateSingleName(name, "文件名");
  if (validation) {
    createFileError.value = validation;
    return;
  }
  if (!activeRoot.value) return;
  createFileBusy.value = true;
  createFileError.value = "";
  try {
    const created = await createFile(activeRoot.value.id, joinPath(createFileDir.value, name), authState.csrfToken);
    createFileOpen.value = false;
    if (createFileDir.value === currentPath.value) {
      await refresh();
    }
    showNotice({ text: `已创建文件 ${created.name}` }, 3200);
    if (createFileOpenAfter.value && isEditableEntry(created)) {
      openEditor(created);
    }
  } catch (error) {
    createFileError.value = fileErrorText(error);
  } finally {
    createFileBusy.value = false;
  }
}

/* ---------- 新建文件夹 ---------- */

function openMkdir(targetDir: string = currentPath.value) {
  if (readOnly.value || !activeRoot.value) return;
  mkdirDir.value = normalizePath(targetDir);
  mkdirName.value = "";
  mkdirError.value = "";
  mkdirOpen.value = true;
  void nextTick(() => mkdirInputRef.value?.focus());
}

async function submitMkdir() {
  const name = mkdirName.value.trim().replace(/^\/+|\/+$/g, "");
  if (!name) {
    mkdirError.value = "请输入文件夹名称";
    return;
  }
  if (name.split("/").some((part) => part === "." || part === ".." || part === ".trash")) {
    mkdirError.value = "名称不能包含 .、.. 或 .trash 路径段";
    return;
  }
  if (!activeRoot.value) return;
  mkdirBusy.value = true;
  mkdirError.value = "";
  try {
    await createFolder(activeRoot.value.id, joinPath(mkdirDir.value, name), authState.csrfToken);
    mkdirOpen.value = false;
    if (mkdirDir.value === currentPath.value) {
      await refresh();
    }
    showNotice({ text: `已新建文件夹 ${name}` }, 3200);
  } catch (error) {
    mkdirError.value = fileErrorText(error);
  } finally {
    mkdirBusy.value = false;
  }
}

/* ---------- 压缩 ZIP ---------- */

function openCompress(targets: FileEntry[], downloadAfter = false) {
  if (readOnly.value || !activeRoot.value || !targets.length) return;
  compressTargets.value = [...targets];
  compressName.value = suggestZipArchiveName(
    targets,
    folderTitle.value,
    entries.value.map((item) => item.name),
  );
  compressOverwrite.value = false;
  compressDownloadAfter.value = downloadAfter;
  compressError.value = "";
  compressOpen.value = true;
  void nextTick(() => {
    const input = compressInputRef.value;
    if (!input) return;
    input.focus();
    const dot = compressName.value.toLowerCase().lastIndexOf(".zip");
    if (dot > 0) input.setSelectionRange(0, dot);
    else input.select();
  });
}

async function submitCompress() {
  if (!activeRoot.value || !compressTargets.value.length) return;
  const archiveName = ensureZipExtension(compressName.value);
  const validation = validateSingleName(archiveName, "压缩包文件名");
  if (validation) {
    compressError.value = validation;
    return;
  }
  compressName.value = archiveName;
  compressBusy.value = true;
  compressError.value = "";
  try {
    const result = await compressFiles({
      rootId: activeRoot.value.id,
      paths: compressTargets.value.map((item) => item.path),
      target: joinPath(currentPath.value, archiveName),
      overwrite: compressOverwrite.value,
      csrfToken: authState.csrfToken,
    });
    compressOpen.value = false;
    clearSelection(true);
    await refresh();
    showNotice({
      text: `已压缩生成 ${result.entry.name}（${result.fileCount} 个文件，${formatBytes(result.entry.size)}）`,
      downloadEntry: result.entry,
    });
    if (compressDownloadAfter.value) {
      downloadEntry(result.entry);
    }
  } catch (error) {
    compressError.value = fileErrorText(error);
  } finally {
    compressBusy.value = false;
  }
}

/* ---------- 解压 ZIP ---------- */

function openExtract(entry: FileEntry) {
  if (readOnly.value || !activeRoot.value || entry.isDir) return;
  extractTarget.value = entry;
  const suggestedDir = suggestExtractDirName(
    entry.name,
    entries.value.map((item) => item.name),
  );
  extractDest.value = joinPath(currentPath.value, suggestedDir);
  extractOverwrite.value = false;
  extractError.value = "";
  extractOpen.value = true;
  void nextTick(() => extractInputRef.value?.focus());
}

function setExtractDestMode(mode: "subfolder" | "current") {
  const entry = extractTarget.value;
  if (!entry) return;
  if (mode === "current") {
    extractDest.value = currentPath.value;
    return;
  }
  const suggestedDir = suggestExtractDirName(
    entry.name,
    entries.value.map((item) => item.name),
  );
  extractDest.value = joinPath(currentPath.value, suggestedDir);
}

async function submitExtract() {
  const entry = extractTarget.value;
  if (!entry || !activeRoot.value) return;
  const normalizedDest = normalizePath(extractDest.value.trim());
  if (normalizedDest.split("/").filter(Boolean).some((part) => part === "." || part === ".." || part === ".trash")) {
    extractError.value = "目标路径不能包含 .、.. 或 .trash";
    return;
  }
  extractBusy.value = true;
  extractError.value = "";
  try {
    const result = await extractZip({
      rootId: activeRoot.value.id,
      path: entry.path,
      targetDir: normalizedDest,
      overwrite: extractOverwrite.value,
      csrfToken: authState.csrfToken,
    });
    extractOpen.value = false;
    await refresh();
    const targetText = result.targetDir || activeRoot.value.label || "根目录";
    showNotice({ text: `已解压 ${entry.name} 到「${targetText}」（共 ${result.fileCount} 个文件）` });
  } catch (error) {
    extractError.value = fileErrorText(error);
  } finally {
    extractBusy.value = false;
  }
}

/* ---------- 重命名 / 移动 / 复制 / 删除 ---------- */

function openRename(entry: FileEntry) {
  renameTarget.value = entry;
  renameName.value = entry.name;
  renameError.value = "";
  renameOpen.value = true;
  void nextTick(() => {
    const input = renameInputRef.value;
    if (!input) return;
    input.focus();
    const dot = !entry.isDir ? entry.name.lastIndexOf(".") : -1;
    if (dot > 0) input.setSelectionRange(0, dot);
    else input.select();
  });
}

async function submitRename() {
  const entry = renameTarget.value;
  const name = renameName.value.trim();
  if (!entry) return;
  const validation = validateSingleName(name, "新名称");
  if (validation) {
    renameError.value = validation;
    return;
  }
  if (!activeRoot.value) return;
  renameBusy.value = true;
  renameError.value = "";
  try {
    await renameFile(activeRoot.value.id, entry.path, name, authState.csrfToken);
    renameOpen.value = false;
    await refresh();
  } catch (error) {
    renameError.value = fileErrorText(error);
  } finally {
    renameBusy.value = false;
  }
}

function openTransfer(mode: "move" | "copy", entry: FileEntry) {
  transferMode.value = mode;
  transferTarget.value = entry;
  transferRootId.value = activeRoot.value?.id ?? "";
  transferDest.value = currentPath.value;
  transferError.value = "";
  transferOpen.value = true;
}

async function submitTransfer() {
  const entry = transferTarget.value;
  if (!entry || !activeRoot.value || !transferRootId.value) return;
  const to = joinPath(transferDest.value, entry.name);
  if (transferMode.value === "move" && transferRootId.value === activeRoot.value.id && to === entry.path) {
    transferError.value = "目标位置与当前位置相同";
    return;
  }
  transferBusy.value = true;
  transferError.value = "";
  try {
    const options = transferRootId.value !== activeRoot.value.id ? { toRoot: transferRootId.value } : {};
    if (transferMode.value === "move") {
      await moveFile(activeRoot.value.id, entry.path, to, authState.csrfToken, options);
    } else {
      await copyFile(activeRoot.value.id, entry.path, to, authState.csrfToken, options);
    }
    transferOpen.value = false;
    await refresh();
  } catch (error) {
    transferError.value = fileErrorText(error);
  } finally {
    transferBusy.value = false;
  }
}

function openDelete(entry: FileEntry) {
  deleteTarget.value = entry;
  deleteError.value = "";
  deleteOpen.value = true;
}

async function submitDelete() {
  const entry = deleteTarget.value;
  if (!entry || !activeRoot.value) return;
  deleteBusy.value = true;
  deleteError.value = "";
  try {
    await deleteFile(activeRoot.value.id, entry.path, authState.csrfToken);
    deleteOpen.value = false;
    await refresh();
  } catch (error) {
    deleteError.value = fileErrorText(error);
  } finally {
    deleteBusy.value = false;
  }
}

function openBatchDelete(targets: FileEntry[]) {
  if (readOnly.value || !targets.length) return;
  batchDeleteTargets.value = [...targets];
  batchDeleteError.value = "";
  batchDeleteOpen.value = true;
}

async function submitBatchDelete() {
  if (!activeRoot.value || !batchDeleteTargets.value.length) return;
  batchDeleteBusy.value = true;
  batchDeleteError.value = "";
  let removed = 0;
  try {
    for (const item of batchDeleteTargets.value) {
      await deleteFile(activeRoot.value.id, item.path, authState.csrfToken);
      removed += 1;
    }
    batchDeleteOpen.value = false;
    clearSelection(true);
    await refresh();
    showNotice({ text: `已将 ${removed} 个项目移到废纸篓` }, 3200);
  } catch (error) {
    batchDeleteError.value = removed > 0 ? `已删除 ${removed} 项，后续失败：${fileErrorText(error)}` : fileErrorText(error);
    await refresh();
  } finally {
    batchDeleteBusy.value = false;
  }
}

/* ---------- 废纸篓 ---------- */

async function openTrash() {
  if (!activeRoot.value) return;
  trashRootId.value = activeRoot.value.id;
  trashOpen.value = true;
  await loadTrash();
}

async function loadTrash() {
  if (!trashRootId.value) return;
  trashLoading.value = true;
  trashError.value = "";
  try {
    trashEntries.value = await listTrash(trashRootId.value);
  } catch (error) {
    trashError.value = fileErrorText(error);
    trashEntries.value = [];
  } finally {
    trashLoading.value = false;
  }
}

async function restoreEntry(entry: FileTrashEntry) {
  trashBusy.value = true;
  trashError.value = "";
  try {
    await restoreTrash(trashRootId.value, entry.path, authState.csrfToken, entry.trashId || undefined);
    await Promise.all([loadTrash(), refresh()]);
  } catch (error) {
    trashError.value = fileErrorText(error);
  } finally {
    trashBusy.value = false;
  }
}

async function submitEmptyTrash() {
  emptyBusy.value = true;
  trashError.value = "";
  try {
    await emptyTrash(trashRootId.value, authState.csrfToken);
    emptyOpen.value = false;
    await loadTrash();
  } catch (error) {
    trashError.value = fileErrorText(error);
    emptyOpen.value = false;
  } finally {
    emptyBusy.value = false;
  }
}

/* ---------- 键盘：弹窗焦点锁定 / Esc 关闭 ---------- */

useModalKeyboard(createFileRef, () => (createFileOpen.value = false));
useModalKeyboard(mkdirRef, () => (mkdirOpen.value = false));
useModalKeyboard(compressRef, () => (compressOpen.value = false));
useModalKeyboard(extractRef, () => (extractOpen.value = false));
useModalKeyboard(renameRef, () => (renameOpen.value = false));
useModalKeyboard(transferRef, () => (transferOpen.value = false));
useModalKeyboard(deleteRef, () => (deleteOpen.value = false));
useModalKeyboard(batchDeleteRef, () => (batchDeleteOpen.value = false));
useModalKeyboard(trashRef, () => (trashOpen.value = false));
useModalKeyboard(emptyRef, () => (emptyOpen.value = false));

/** 是否有任何弹窗 / 菜单打开：此时窗口级快捷键不处理（弹窗自己的 Esc 在 useModalKeyboard 里）。 */
const anyOverlayOpen = computed(
  () =>
    menuOpen.value ||
    editorOpen.value ||
    createFileOpen.value ||
    mkdirOpen.value ||
    compressOpen.value ||
    extractOpen.value ||
    renameOpen.value ||
    transferOpen.value ||
    deleteOpen.value ||
    batchDeleteOpen.value ||
    trashOpen.value ||
    emptyOpen.value,
);

function isEditableElementFocused(): boolean {
  const el = document.activeElement;
  if (!el) return false;
  const tag = el.tagName.toLowerCase();
  return tag === "input" || tag === "textarea" || tag === "select" || (el as HTMLElement).isContentEditable;
}

/** 窗口快捷键：⌘F 搜索；⌘A 全选；Esc 依次关闭菜单 → 清空多选 → 清空搜索。 */
function onWindowKeydown(event: KeyboardEvent) {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "f") {
    if (!hasRoots.value || anyOverlayOpen.value) return;
    event.preventDefault();
    searchInput.value?.focus();
    searchInput.value?.select();
    return;
  }
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "a") {
    if (!hasRoots.value || anyOverlayOpen.value || !visibleEntries.value.length || isEditableElementFocused()) return;
    event.preventDefault();
    selectedPaths.value = visibleEntries.value.map((entry) => entry.path);
    return;
  }
  if (event.key !== "Escape") return;
  if (menuOpen.value) {
    closeMenu();
    return;
  }
  if (!anyOverlayOpen.value && showSelectionUI.value) {
    clearSelection(true);
    return;
  }
  if (!anyOverlayOpen.value && keyword.value) clearSearch(false);
}

/* ---------- 杂项 ---------- */

function goSettingsStorage() {
  void router.push({ path: "/settings", query: { section: "storage" } });
}

onMounted(() => {
  mediaQuery = window.matchMedia("(max-width: 899px)");
  syncMediaQuery();
  mediaQuery.addEventListener("change", syncMediaQuery);
  window.addEventListener("keydown", onWindowKeydown);
});

onBeforeUnmount(() => {
  if (noticeTimer !== null) window.clearTimeout(noticeTimer);
  mediaQuery?.removeEventListener("change", syncMediaQuery);
  window.removeEventListener("keydown", onWindowKeydown);
});

void loadRoots();
</script>

<template>
  <div class="ac-page fm-page">
    <h1 class="sr-only">访达</h1>

    <div class="ac-panel fm-window window-split">
      <!-- 手机上的 iOS 导航栏（≥900px 隐藏，交通灯与工具栏标题取代整行标题栏） -->
      <header class="ac-header fm-window__header">
        <WindowControls variant="back" />
        <div class="ac-title">访达</div>
      </header>

      <!-- 左栏：交通灯 + 搜索 + 废纸篓 + 位置，内容独立滚动 -->
      <aside class="fm-sidebar window-sidebar window-sidebar--finder" aria-label="文件导航">
        <div class="window-sidebar__top">
          <WindowControls />
        </div>

        <div class="window-sidebar__body">
          <label class="window-search fm-search">
            <Search :size="13" class="window-search__icon" aria-hidden="true" />
            <input
              ref="searchInput"
              v-model="keyword"
              type="text"
              class="window-search__input"
              placeholder="搜索"
              aria-label="搜索当前目录"
              :disabled="!hasRoots"
              @keydown="onSearchKeydown"
            >
            <button v-if="keyword" class="window-search__clear" type="button" aria-label="清空搜索" @click.prevent="clearSearch()">
              <X :size="10" :stroke-width="3" />
            </button>
            <kbd v-else class="window-search__kbd" aria-hidden="true">⌘F</kbd>
          </label>

          <p v-if="rootsLoading" class="fm-side-note">
            <RefreshCw :size="12" class="set-spin" aria-hidden="true" />
            正在读取文件位置…
          </p>

          <div v-else-if="rootsError" class="fm-side-note is-error" role="alert">
            <ShieldAlert :size="12" aria-hidden="true" />
            <span>{{ rootsError }}</span>
            <button class="fm-side-note__link" type="button" @click="loadRoots">重试</button>
          </div>

          <template v-else-if="hasRoots">
            <div class="window-sidebar__section">
              <div class="window-sidebar__heading">位置</div>
              <div class="window-sidebar__list" role="tablist" aria-label="文件位置">
                <button
                  v-for="root in roots"
                  :key="root.id"
                  class="set-nav__item"
                  :class="{ 'is-active': root.id === activeRoot?.id }"
                  type="button"
                  role="tab"
                  :aria-selected="root.id === activeRoot?.id"
                  :title="root.path"
                  @click="selectRoot(root.id)"
                >
                  <Folder :size="16" :stroke-width="1.8" class="window-sidebar__glyph" aria-hidden="true" />
                  <span class="set-nav__label">{{ root.label }}</span>
                  <Lock v-if="root.mode === 'ro'" :size="11" class="fm-ro-mark" aria-label="只读" />
                </button>
              </div>
            </div>

            <div class="window-sidebar__section fm-side-other">
              <div class="window-sidebar__heading">其他</div>
              <div class="window-sidebar__list">
                <button class="set-nav__item" type="button" title="废纸篓" @click="openTrash">
                  <Trash2 :size="16" :stroke-width="1.8" class="window-sidebar__glyph" aria-hidden="true" />
                  <span class="set-nav__label">废纸篓</span>
                </button>
              </div>
            </div>
          </template>

          <div v-else class="fm-side-note fm-side-note--empty">
            <span>还没有文件位置。在系统设置中添加一个本地目录，即可在这里浏览与管理文件。</span>
            <button class="fm-side-note__link" type="button" @click="goSettingsStorage">前往系统设置添加</button>
          </div>
        </div>
      </aside>

      <!-- 右栏：52px 统一工具栏 + 文件画布 + 状态栏 -->
      <main class="fm-main window-pane">
        <header class="window-toolbar fm-toolbar" :class="{ 'is-scrolled': scrolled }">
          <div class="window-toolbar__lead fm-toolbar__lead">
            <button
              class="fm-icon-btn fm-back"
              type="button"
              aria-label="返回上一级"
              title="返回上一级"
              :disabled="!currentPath"
              @click="goParent"
            >
              <ChevronLeft :size="18" />
            </button>
            <span class="window-toolbar__title fm-toolbar__title" :title="locationLabel">{{ folderTitle }}</span>
          </div>

          <div class="window-toolbar__actions">
            <div class="fm-seg" role="group" aria-label="视图方式">
              <span class="fm-seg__thumb" :class="{ 'is-list': viewMode === 'list' }" aria-hidden="true" />
              <button
                class="fm-seg__btn"
                :class="{ 'is-active': viewMode === 'grid' }"
                type="button"
                aria-label="图标视图"
                title="图标视图"
                :aria-pressed="viewMode === 'grid'"
                @click="viewMode = 'grid'"
              >
                <Grid2X2 :size="14" />
              </button>
              <button
                class="fm-seg__btn"
                :class="{ 'is-active': viewMode === 'list' }"
                type="button"
                aria-label="列表视图"
                title="列表视图"
                :aria-pressed="viewMode === 'list'"
                @click="viewMode = 'list'"
              >
                <List :size="14" />
              </button>
            </div>

            <span class="fm-toolbar__sep" aria-hidden="true" />

            <button
              v-if="hasRoots && visibleEntries.length > 0"
              class="fm-icon-btn"
              :class="{ 'is-active': showSelectionUI }"
              type="button"
              aria-label="多选"
              :title="showSelectionUI ? '退出多选' : '多选（也可按住 ⌘/Ctrl 或 Shift 点击）'"
              :aria-pressed="showSelectionUI"
              @click="toggleSelectionMode"
            >
              <ListChecks :size="16" />
            </button>
            <button
              v-if="!readOnly && hasRoots"
              class="fm-icon-btn fm-btn-new-file"
              type="button"
              aria-label="新建文件"
              title="新建文件"
              @click="openCreateFile()"
            >
              <FilePlus :size="16" />
            </button>
            <button
              v-if="!readOnly && hasRoots"
              class="fm-icon-btn fm-btn-new-folder"
              type="button"
              aria-label="新建文件夹"
              title="新建文件夹"
              @click="openMkdir()"
            >
              <FolderPlus :size="16" />
            </button>
            <button
              class="fm-icon-btn"
              type="button"
              aria-label="刷新"
              title="刷新"
              :disabled="!hasRoots"
              @click="refresh"
            >
              <RefreshCw :size="16" :class="{ 'set-spin': listLoading }" />
            </button>
            <button
              v-if="!readOnly && hasRoots"
              class="set-btn set-btn--primary fm-upload-btn"
              type="button"
              aria-label="上传文件"
              title="上传文件"
              @click="triggerUpload"
            >
              <Upload :size="13" aria-hidden="true" />
              <span>上传</span>
            </button>
            <span v-else-if="readOnly" class="fm-ro-pill" title="该位置为只读">
              <Lock :size="11" aria-hidden="true" />只读
            </span>
          </div>
        </header>

        <div
          ref="canvas"
          class="fm-canvas"
          :class="{ 'is-dragging': dragActive, 'is-selecting': showSelectionUI }"
          @scroll.passive="onCanvasScroll"
          @click="onCanvasClick"
          @contextmenu.prevent="openCanvasMenu($event)"
          @dragenter.prevent="onDragEnter"
          @dragover.prevent
          @dragleave.prevent="onDragLeave"
          @drop.prevent="onDrop"
        >
          <!-- 多选操作栏：进入多选或选中项目时在顶部出现 -->
          <Transition name="set-fade">
            <div v-if="showSelectionUI && hasRoots" class="fm-selection-bar" role="region" aria-label="多选操作">
              <div class="fm-selection-bar__lead">
                <span class="fm-selection-bar__count">
                  {{ selectedCount > 0 ? `已选 ${selectedCount} 项` : "点击项目以多选" }}
                </span>
                <button
                  v-if="visibleEntries.length > 0"
                  class="fm-selection-bar__link"
                  type="button"
                  @click="toggleSelectAll"
                >
                  {{ allVisibleSelected ? "取消全选" : "全选" }}
                </button>
              </div>
              <div class="fm-selection-bar__actions">
                <button
                  v-if="!readOnly"
                  class="set-btn set-btn--primary fm-selection-bar__btn"
                  type="button"
                  :disabled="selectedCount === 0"
                  @click="openCompress(selectedEntries)"
                >
                  <FileArchive :size="13" />
                  <span>压缩为 ZIP</span>
                </button>
                <button
                  class="set-btn set-btn--ghost fm-selection-bar__btn"
                  type="button"
                  :disabled="selectedCount === 0"
                  @click="downloadEntriesAsZip(selectedEntries)"
                >
                  <Download :size="13" />
                  <span>打包下载</span>
                </button>
                <button
                  v-if="!readOnly"
                  class="set-btn set-btn--danger fm-selection-bar__btn"
                  type="button"
                  :disabled="selectedCount === 0"
                  @click="openBatchDelete(selectedEntries)"
                >
                  <Trash2 :size="13" />
                  <span>删除</span>
                </button>
                <button class="fm-upload__close" type="button" aria-label="退出多选" title="退出多选" @click="clearSelection(true)">
                  <X :size="12" />
                </button>
              </div>
            </div>
          </Transition>

          <!-- 操作完成 / 提示条（如压缩完成可直接页内下载） -->
          <Transition name="set-fade">
            <div v-if="actionNotice" class="fm-upload fm-notice" :class="{ 'is-error': actionNotice.error }" role="status">
              <ShieldAlert v-if="actionNotice.error" :size="13" class="fm-upload__icon" />
              <FileArchive v-else :size="13" class="fm-upload__icon" />
              <span class="fm-upload__name">{{ actionNotice.text }}</span>
              <button
                v-if="actionNotice.downloadEntry"
                class="fm-notice__action"
                type="button"
                @click="downloadEntry(actionNotice.downloadEntry)"
              >
                <Download :size="12" />
                <span>下载</span>
              </button>
              <button class="fm-upload__close" type="button" aria-label="关闭提示" @click="dismissNotice">
                <X :size="11" />
              </button>
            </div>
          </Transition>

          <!-- 上传进度：紧凑柔和的顶部条，非上传时完全隐藏 -->
          <Transition name="set-fade">
            <div v-if="upload.active" class="fm-upload" :class="{ 'is-error': upload.error }">
              <ShieldAlert v-if="upload.error" :size="13" class="fm-upload__icon" />
              <Upload v-else :size="13" class="fm-upload__icon" />
              <span class="fm-upload__name">{{ upload.error || upload.name }}</span>
              <span v-if="!upload.error" class="fm-upload__count">
                {{ upload.total > 1 ? `${upload.index}/${upload.total}` : "" }} {{ upload.percent }}%
              </span>
              <span class="fm-upload__rail" v-if="!upload.error" aria-hidden="true">
                <i :style="{ width: upload.percent + '%' }" />
              </span>
              <button class="fm-upload__close" type="button" aria-label="收起" @click="dismissUpload">
                <X :size="11" />
              </button>
            </div>
          </Transition>

          <div v-if="dragActive" class="fm-drop" aria-hidden="true">
            <span><Upload :size="20" /></span>
            <strong>松开以上传文件</strong>
            <small>{{ locationLabel }}</small>
          </div>

          <div v-if="!hasRoots && !rootsLoading && !rootsError" class="fm-empty">
            <span class="fm-empty__art"><FolderPlus :size="24" /></span>
            <strong>还没有可浏览的文件位置</strong>
            <span>前往系统设置 → 存储与文件目录，添加一个本地目录。</span>
            <button class="set-btn set-btn--primary" type="button" @click="goSettingsStorage">前往系统设置</button>
          </div>

          <div v-else-if="listError" class="set-alert fm-alert">
            <ShieldAlert :size="16" />
            <div>
              <strong>无法读取这个位置</strong>
              <p>{{ listError }}</p>
            </div>
            <button class="set-btn set-btn--ghost" type="button" @click="refresh">
              <RefreshCw :size="13" /> 重试
            </button>
          </div>

          <div v-else-if="listLoading && !entries.length" class="fm-empty">
            <span class="fm-empty__art fm-empty__art--loading"><RefreshCw :size="20" class="set-spin" /></span>
            <strong>正在读取文件…</strong>
            <span>{{ locationLabel }}</span>
          </div>

          <div v-else-if="!visibleEntries.length" class="fm-empty">
            <span class="fm-empty__art">
              <Search v-if="searching" :size="22" />
              <Folder v-else :size="24" />
            </span>
            <strong>{{ searching ? `没有匹配“${keyword.trim()}”的项目` : "这个文件夹是空的" }}</strong>
            <span v-if="searching">搜索只筛选当前目录，可清空搜索查看全部项目。</span>
            <span v-else-if="readOnly">这是一个只读位置，不支持上传或新建文件。</span>
            <span v-else>右键空白处或拖入文件即可新建、上传。</span>
            <button v-if="searching" class="set-btn set-btn--ghost" type="button" @click="clearSearch()">清空搜索</button>
            <div v-else-if="!readOnly" class="fm-empty__actions">
              <button class="set-btn set-btn--ghost" type="button" @click="openCreateFile()">
                <FilePlus :size="13" /> 新建文件
              </button>
              <button class="set-btn set-btn--ghost" type="button" @click="openMkdir()">
                <FolderPlus :size="13" /> 新建文件夹
              </button>
              <button class="set-btn set-btn--primary" type="button" @click="triggerUpload">
                <Upload :size="13" /> 上传文件
              </button>
            </div>
          </div>

          <div v-else-if="viewMode === 'grid'" class="fm-grid">
            <div
              v-for="entry in visibleEntries"
              :key="entry.path"
              class="fm-tile"
              :class="{ 'is-selected': isSelected(entry) }"
              @contextmenu.prevent.stop="openMenu(entry, $event)"
            >
              <button
                class="fm-tile__check"
                :class="{ 'is-checked': isSelected(entry) }"
                type="button"
                role="checkbox"
                :aria-checked="isSelected(entry)"
                :aria-label="`选择 ${entry.name}`"
                @click.stop="toggleSelectEntry(entry, $event.shiftKey)"
              >
                <Check v-if="isSelected(entry)" :size="11" :stroke-width="3" />
              </button>
              <button class="fm-tile__main" type="button" :title="entry.name" @click="onEntryClick(entry, $event)">
                <span class="fm-tile__art">
                  <span v-if="entry.isDir" class="fm-folder" aria-hidden="true">
                    <span class="fm-folder__back" />
                    <span class="fm-folder__front">
                      <component :is="folderGlyph(entry.name)" v-if="folderGlyph(entry.name)" :size="20" :stroke-width="2" />
                    </span>
                  </span>
                  <span v-else class="fm-tile__file" :class="`is-${fileKind(entry)}`">
                    <component :is="fileIcon(entry)" :size="22" :stroke-width="1.7" />
                    <em v-if="fileExtension(entry)">{{ fileExtension(entry) }}</em>
                  </span>
                </span>
                <strong class="fm-tile__name">{{ entry.name }}</strong>
                <span class="fm-tile__meta">{{ entryMeta(entry) }}</span>
              </button>
              <button
                class="fm-tile__more"
                type="button"
                :aria-label="`${entry.name} 的更多操作`"
                @click.stop="openMenu(entry, $event, true)"
              >
                <MoreHorizontal :size="14" />
              </button>
            </div>
          </div>

          <div v-else class="fm-table">
            <div class="fm-table__head" role="row">
              <span class="fm-table__check-cell">
                <button
                  class="fm-checkbox"
                  :class="{ 'is-checked': allVisibleSelected }"
                  type="button"
                  role="checkbox"
                  :aria-checked="allVisibleSelected"
                  :aria-label="allVisibleSelected ? '取消全选' : '全选'"
                  @click.stop="toggleSelectAll"
                >
                  <Check v-if="allVisibleSelected" :size="10" :stroke-width="3" />
                </button>
              </span>
              <span>名称</span>
              <span>修改日期</span>
              <span class="fm-num">大小</span>
              <span />
            </div>
            <div
              v-for="entry in visibleEntries"
              :key="entry.path"
              class="fm-table__row"
              :class="{ 'is-selected': isSelected(entry) }"
              role="row"
              @contextmenu.prevent.stop="openMenu(entry, $event)"
            >
              <span class="fm-table__check-cell">
                <button
                  class="fm-checkbox"
                  :class="{ 'is-checked': isSelected(entry) }"
                  type="button"
                  role="checkbox"
                  :aria-checked="isSelected(entry)"
                  :aria-label="`选择 ${entry.name}`"
                  @click.stop="toggleSelectEntry(entry, $event.shiftKey)"
                >
                  <Check v-if="isSelected(entry)" :size="10" :stroke-width="3" />
                </button>
              </span>
              <button class="fm-table__name" type="button" :title="entry.name" @click="onEntryClick(entry, $event)">
                <span v-if="entry.isDir" class="fm-folder fm-folder--mini" aria-hidden="true">
                  <span class="fm-folder__back" />
                  <span class="fm-folder__front" />
                </span>
                <component v-else :is="fileIcon(entry)" :size="15" :class="`fm-mini-file is-${fileKind(entry)}`" />
                <span>{{ entry.name }}</span>
              </button>
              <span class="fm-table__date">{{ formatDate(entry.modifiedAt) }}</span>
              <span class="fm-table__size fm-num">{{ entry.isDir ? "—" : formatBytes(entry.size) }}</span>
              <button
                class="fm-table__more"
                type="button"
                :aria-label="`${entry.name} 的更多操作`"
                @click.stop="openMenu(entry, $event, true)"
              >
                <MoreHorizontal :size="14" />
              </button>
            </div>
          </div>
        </div>

        <footer class="fm-statusbar">
          <nav class="fm-pathbar" aria-label="当前路径">
            <button
              class="fm-path"
              :class="{ 'is-current': !breadcrumbs.length }"
              type="button"
              :title="activeRoot?.path || activeRoot?.label || '文件'"
              :disabled="!activeRoot"
              @click="navigate('')"
            >
              <Folder :size="12" :stroke-width="2" aria-hidden="true" />
              <span>{{ activeRoot?.label || "文件" }}</span>
            </button>
            <template v-for="(crumb, index) in breadcrumbs" :key="crumb.path">
              <ChevronRight :size="11" class="fm-path__sep" aria-hidden="true" />
              <button
                class="fm-path"
                :class="{ 'is-current': index === breadcrumbs.length - 1 }"
                type="button"
                :title="crumb.name"
                @click="navigate(crumb.path)"
              >
                <Folder :size="12" :stroke-width="2" aria-hidden="true" />
                <span>{{ crumb.name }}</span>
              </button>
            </template>
          </nav>
          <span class="fm-statusbar__meta">
            {{ countLabel }}<span class="fm-statusbar__extra"> · {{ readOnly ? "只读" : "可读写" }} · 单文件上限 {{ uploadLimitLabel }}</span>
          </span>
        </footer>
      </main>
    </div>

    <input ref="fileInput" class="sr-only" type="file" multiple @change="handleFileInput" />

    <!-- 操作菜单（支持空白画布 / 单项 / 多选三种上下文） -->
    <Teleport to="body">
      <div v-if="menuOpen" class="fm-menu-layer" @click="closeMenu" @contextmenu.prevent="closeMenu">
        <div class="fm-menu" role="menu" :style="{ left: menuAt.x + 'px', top: menuAt.y + 'px' }" @click.stop>
          <div class="fm-menu__head">
            <template v-if="menuKind === 'canvas'">
              <Folder :size="12" />
              <span>{{ folderTitle }}</span>
            </template>
            <template v-else-if="menuKind === 'selection'">
              <ListChecks :size="12" />
              <span>已选 {{ selectedCount }} 项</span>
            </template>
            <template v-else>
              <Folder v-if="menuTarget?.isDir" :size="12" />
              <component v-else-if="menuTarget" :is="fileIcon(menuTarget)" :size="12" />
              <span>{{ menuTarget?.name }}</span>
            </template>
          </div>
          <template v-for="item in menuItems" :key="item.key">
            <div v-if="item.divider" class="fm-menu__sep" role="separator" />
            <button
              class="fm-menu__item"
              :class="{ 'is-danger': item.danger }"
              type="button"
              role="menuitem"
              @click="handleMenu(item.key)"
            >
              <component :is="item.icon" :size="13" />
              <span>{{ item.label }}</span>
            </button>
          </template>
        </div>
      </div>
    </Teleport>

    <!-- 新建文件 -->
    <Transition name="fm-sheet">
      <div v-if="createFileOpen" class="fm-scrim" @click.self="createFileOpen = false">
        <div ref="createFileRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-nf-title">
          <div class="fm-sheet__icon fm-sheet__icon--blue"><FilePlus :size="24" /></div>
          <h2 id="fm-nf-title" class="fm-sheet__title">新建文件</h2>
          <p class="fm-sheet__desc">将在「{{ createFileLocationLabel }}」中创建新文件。</p>
          <input
            ref="createFileInputRef"
            v-model="createFileName"
            class="fm-input"
            placeholder="例如 config.yaml、notes.txt"
            aria-label="文件名称"
            @keyup.enter="submitCreateFile"
          >
          <div class="fm-ext-chips" aria-label="快捷后缀">
            <button
              v-for="ext in QUICK_FILE_EXTENSIONS"
              :key="ext"
              class="fm-ext-chip"
              type="button"
              @click="applyQuickExtension(ext)"
            >
              {{ ext }}
            </button>
          </div>
          <label v-if="createFileIsEditable" class="fm-check-option">
            <input v-model="createFileOpenAfter" type="checkbox">
            <span>创建后立即在线编辑</span>
          </label>
          <p v-if="createFileError" class="fm-sheet__error">{{ createFileError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="createFileOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="createFileBusy" @click="submitCreateFile">
              {{ createFileBusy ? "创建中…" : "创建" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 新建文件夹 -->
    <Transition name="fm-sheet">
      <div v-if="mkdirOpen" class="fm-scrim" @click.self="mkdirOpen = false">
        <div ref="mkdirRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-mk-title">
          <div class="fm-sheet__icon fm-sheet__icon--folder" aria-hidden="true">
            <span class="fm-folder"><span class="fm-folder__back" /><span class="fm-folder__front"><FolderPlus :size="18" :stroke-width="2" /></span></span>
          </div>
          <h2 id="fm-mk-title" class="fm-sheet__title">新建文件夹</h2>
          <p class="fm-sheet__desc">将在「{{ mkdirLocationLabel }}」中创建新文件夹。</p>
          <input
            ref="mkdirInputRef"
            v-model="mkdirName"
            class="fm-input"
            placeholder="未命名文件夹"
            aria-label="文件夹名称"
            @keyup.enter="submitMkdir"
          >
          <p v-if="mkdirError" class="fm-sheet__error">{{ mkdirError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="mkdirOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="mkdirBusy" @click="submitMkdir">
              {{ mkdirBusy ? "创建中…" : "创建" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 压缩为 ZIP -->
    <Transition name="fm-sheet">
      <div v-if="compressOpen" class="fm-scrim" @click.self="compressOpen = false">
        <div ref="compressRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-zip-title">
          <div class="fm-sheet__icon fm-sheet__icon--amber"><FileArchive :size="24" /></div>
          <h2 id="fm-zip-title" class="fm-sheet__title">
            {{ compressTargets.length > 1 ? `压缩 ${compressTargets.length} 个项目` : "压缩为 ZIP" }}
          </h2>
          <div v-if="compressTargets.length === 1" class="fm-sheet__subject">{{ compressTargets[0]?.name }}</div>
          <div v-else class="fm-sheet__tags">
            <span v-for="item in compressTargets.slice(0, 4)" :key="item.path" class="fm-sheet__tag">{{ item.name }}</span>
            <span v-if="compressTargets.length > 4" class="fm-sheet__tag fm-sheet__tag--more">
              +{{ compressTargets.length - 4 }} 项
            </span>
          </div>
          <label class="fm-field">
            <span>压缩包名称</span>
            <input
              ref="compressInputRef"
              v-model="compressName"
              class="fm-input"
              placeholder="archive.zip"
              aria-label="压缩包名称"
              @keyup.enter="submitCompress"
            >
          </label>
          <div class="fm-check-group">
            <label class="fm-check-option">
              <input v-model="compressDownloadAfter" type="checkbox">
              <span>压缩完成后直接下载</span>
            </label>
            <label class="fm-check-option">
              <input v-model="compressOverwrite" type="checkbox">
              <span>若存在同名压缩包则覆盖</span>
            </label>
          </div>
          <p v-if="compressError" class="fm-sheet__error">{{ compressError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" :disabled="compressBusy" @click="compressOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="compressBusy" @click="submitCompress">
              {{ compressBusy ? "压缩中…" : "开始压缩" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 解压 ZIP -->
    <Transition name="fm-sheet">
      <div v-if="extractOpen" class="fm-scrim" @click.self="extractOpen = false">
        <div ref="extractRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-unzip-title">
          <div class="fm-sheet__icon fm-sheet__icon--amber"><PackageOpen :size="24" /></div>
          <h2 id="fm-unzip-title" class="fm-sheet__title">解压 ZIP</h2>
          <div class="fm-sheet__subject">{{ extractTarget?.name }}</div>
          <label class="fm-field">
            <span>解压到目录</span>
            <input
              ref="extractInputRef"
              v-model="extractDest"
              class="fm-input"
              placeholder="留空表示解压到根目录"
              aria-label="解压目标目录"
              @keyup.enter="submitExtract"
            >
          </label>
          <div class="fm-ext-chips">
            <button class="fm-ext-chip" type="button" @click="setExtractDestMode('subfolder')">同名文件夹</button>
            <button class="fm-ext-chip" type="button" @click="setExtractDestMode('current')">当前目录</button>
          </div>
          <label class="fm-check-option">
            <input v-model="extractOverwrite" type="checkbox">
            <span>覆盖已存在的同名文件</span>
          </label>
          <p v-if="extractError" class="fm-sheet__error">{{ extractError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" :disabled="extractBusy" @click="extractOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="extractBusy" @click="submitExtract">
              {{ extractBusy ? "解压中…" : "开始解压" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 重命名 -->
    <Transition name="fm-sheet">
      <div v-if="renameOpen" class="fm-scrim" @click.self="renameOpen = false">
        <div ref="renameRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-rn-title">
          <div class="fm-sheet__icon fm-sheet__icon--gray"><Pencil :size="24" /></div>
          <h2 id="fm-rn-title" class="fm-sheet__title">重命名</h2>
          <div class="fm-sheet__subject">{{ renameTarget?.path }}</div>
          <input ref="renameInputRef" v-model="renameName" class="fm-input" aria-label="新名称" @keyup.enter="submitRename">
          <p v-if="renameError" class="fm-sheet__error">{{ renameError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="renameOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="renameBusy" @click="submitRename">
              {{ renameBusy ? "保存中…" : "重命名" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 移动 / 复制 -->
    <Transition name="fm-sheet">
      <div v-if="transferOpen" class="fm-scrim" @click.self="transferOpen = false">
        <div ref="transferRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-mv-title">
          <div class="fm-sheet__icon" :class="transferMode === 'move' ? 'fm-sheet__icon--violet' : 'fm-sheet__icon--blue'">
            <component :is="transferMode === 'move' ? Scissors : Copy" :size="24" />
          </div>
          <h2 id="fm-mv-title" class="fm-sheet__title">{{ transferMode === "move" ? "移动到" : "复制到" }}</h2>
          <div class="fm-sheet__subject">{{ transferTarget?.name }}</div>
          <label class="fm-field">
            <span>位置</span>
            <select v-model="transferRootId" class="fm-select">
              <option v-for="root in roots" :key="root.id" :value="root.id">
                {{ root.label }}{{ root.mode === "ro" ? "（只读）" : "" }}
              </option>
            </select>
          </label>
          <label class="fm-field">
            <span>目标文件夹</span>
            <input v-model="transferDest" class="fm-input" placeholder="留空表示根目录，例如 media/movies" @keyup.enter="submitTransfer">
          </label>
          <p v-if="transferError" class="fm-sheet__error">{{ transferError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="transferOpen = false">取消</button>
            <button class="set-btn set-btn--primary" type="button" :disabled="transferBusy" @click="submitTransfer">
              {{ transferBusy ? "处理中…" : transferMode === "move" ? "移动" : "复制" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 移到废纸篓 -->
    <Transition name="fm-sheet">
      <div v-if="deleteOpen" class="fm-scrim" @click.self="deleteOpen = false">
        <div ref="deleteRef" class="fm-sheet" role="alertdialog" aria-modal="true" aria-labelledby="fm-del-title">
          <div class="fm-sheet__icon fm-sheet__icon--red"><Trash2 :size="24" /></div>
          <h2 id="fm-del-title" class="fm-sheet__title">移到废纸篓？</h2>
          <p class="fm-sheet__desc">
            确定要将「{{ deleteTarget?.name }}」移到废纸篓吗？可以稍后在废纸篓中恢复。
          </p>
          <p v-if="deleteError" class="fm-sheet__error">{{ deleteError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="deleteOpen = false">取消</button>
            <button class="set-btn set-btn--danger" type="button" :disabled="deleteBusy" @click="submitDelete">
              {{ deleteBusy ? "删除中…" : "移到废纸篓" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 批量移到废纸篓 -->
    <Transition name="fm-sheet">
      <div v-if="batchDeleteOpen" class="fm-scrim" @click.self="batchDeleteOpen = false">
        <div ref="batchDeleteRef" class="fm-sheet" role="alertdialog" aria-modal="true" aria-labelledby="fm-bdel-title">
          <div class="fm-sheet__icon fm-sheet__icon--red"><Trash2 :size="24" /></div>
          <h2 id="fm-bdel-title" class="fm-sheet__title">移到废纸篓？</h2>
          <p class="fm-sheet__desc">
            确定要将所选 {{ batchDeleteTargets.length }} 个项目移到废纸篓吗？可以稍后在废纸篓中恢复。
          </p>
          <div class="fm-sheet__tags">
            <span v-for="item in batchDeleteTargets.slice(0, 4)" :key="item.path" class="fm-sheet__tag">{{ item.name }}</span>
            <span v-if="batchDeleteTargets.length > 4" class="fm-sheet__tag fm-sheet__tag--more">
              +{{ batchDeleteTargets.length - 4 }} 项
            </span>
          </div>
          <p v-if="batchDeleteError" class="fm-sheet__error">{{ batchDeleteError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" :disabled="batchDeleteBusy" @click="batchDeleteOpen = false">取消</button>
            <button class="set-btn set-btn--danger" type="button" :disabled="batchDeleteBusy" @click="submitBatchDelete">
              {{ batchDeleteBusy ? "删除中…" : "移到废纸篓" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 废纸篓 -->
    <Transition name="fm-sheet">
      <div v-if="trashOpen" class="fm-scrim" @click.self="trashOpen = false">
        <div ref="trashRef" class="fm-sheet fm-sheet--wide" role="dialog" aria-modal="true" aria-labelledby="fm-trash-title">
          <header class="fm-trash__head">
            <div class="fm-sheet__icon fm-sheet__icon--gray"><Trash2 :size="24" /></div>
            <div class="fm-trash__copy">
              <h2 id="fm-trash-title" class="fm-sheet__title">废纸篓</h2>
              <span>{{ trashEntries.length ? `${trashEntries.length} 个项目` : "空" }}</span>
            </div>
            <select v-model="trashRootId" class="fm-select" aria-label="废纸篓所在位置" @change="loadTrash">
              <option v-for="root in roots" :key="root.id" :value="root.id">{{ root.label }}</option>
            </select>
            <button class="fm-icon-btn" type="button" aria-label="刷新废纸篓" :disabled="trashLoading" @click="loadTrash">
              <RefreshCw :size="13" :class="{ 'set-spin': trashLoading }" />
            </button>
          </header>

          <p v-if="trashError" class="fm-sheet__error">{{ trashError }}</p>
          <div v-if="trashReadOnly" class="fm-note">
            <Lock :size="13" />该位置为只读，无法恢复或清空。
          </div>

          <div v-if="trashLoading" class="fm-empty fm-empty--compact">
            <span class="fm-empty__art fm-empty__art--loading"><RefreshCw :size="18" class="set-spin" /></span>
            <strong>正在读取废纸篓…</strong>
          </div>
          <div v-else-if="!trashEntries.length" class="fm-empty fm-empty--compact">
            <span class="fm-empty__art"><Archive :size="22" /></span>
            <strong>废纸篓是空的</strong>
            <span>删除的项目会暂时保留在这里，随时可以恢复。</span>
          </div>
          <div v-else class="fm-trash-list">
            <div v-for="entry in trashEntries" :key="entry.trashId + entry.path" class="fm-trash-row">
              <span class="fm-trash-row__icon" aria-hidden="true">
                <span v-if="entry.isDir" class="fm-folder fm-folder--mini"><span class="fm-folder__back" /><span class="fm-folder__front" /></span>
                <File v-else :size="15" />
              </span>
              <div class="fm-trash-row__copy">
                <strong>{{ entry.name }}</strong>
                <span v-if="entry.path && entry.path !== entry.name">{{ entry.path }}</span>
                <span v-else>{{ entry.isDir ? "文件夹" : formatBytes(entry.size) }}</span>
              </div>
              <span class="fm-trash-row__meta">{{ formatBytes(entry.size) }}</span>
              <button
                class="set-btn set-btn--ghost fm-trash-row__restore"
                type="button"
                :disabled="trashBusy || trashReadOnly"
                @click="restoreEntry(entry)"
              >
                <ArchiveRestore :size="12" /> 恢复
              </button>
            </div>
          </div>

          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="trashOpen = false">完成</button>
            <button
              class="set-btn set-btn--danger"
              type="button"
              :disabled="!trashEntries.length || trashReadOnly || trashLoading"
              @click="emptyOpen = true"
            >
              清空废纸篓
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 清空废纸篓确认（叠在废纸篓之上） -->
    <Transition name="fm-sheet">
      <div v-if="emptyOpen" class="fm-scrim fm-scrim--front" @click.self="emptyOpen = false">
        <div ref="emptyRef" class="fm-sheet fm-sheet--confirm" role="alertdialog" aria-modal="true" aria-labelledby="fm-empty-title">
          <div class="fm-sheet__icon fm-sheet__icon--red"><Trash2 :size="24" /></div>
          <h2 id="fm-empty-title" class="fm-sheet__title">清空废纸篓？</h2>
          <p class="fm-sheet__desc">
            将永久删除「{{ trashRoot?.label }}」废纸篓中的 {{ trashEntries.length }} 个项目，此操作不可撤销。
          </p>
          <p v-if="trashError" class="fm-sheet__error">{{ trashError }}</p>
          <div class="fm-sheet__actions">
            <button class="set-btn set-btn--ghost" type="button" @click="emptyOpen = false">取消</button>
            <button class="set-btn set-btn--danger" type="button" :disabled="emptyBusy" @click="submitEmptyTrash">
              {{ emptyBusy ? "清空中…" : "永久清空" }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- 在线文本 / 代码编辑器 -->
    <FileEditorModal
      :open="editorOpen"
      :root="activeRoot"
      :entry="editorTarget"
      :max-edit-bytes="maxEditBytes"
      @close="closeEditor"
      @saved="handleEditorSaved"
      @download="downloadEntry"
    />
  </div>
</template>
