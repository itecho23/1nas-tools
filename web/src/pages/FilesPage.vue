<script setup lang="ts">
/**
 * 文件 — 与「系统设置 / 启动台 / 备份」同源的 macOS 访达（Finder）窗口。
 *
 * 结构与 SettingsPage 一致（窗口外壳见 styles/window.css）：
 *  - 左栏（全高通透侧栏）：顶部交通灯 + 搜索框（⌘F）+「位置」（真实文件根，访达蓝线性图标）+「其他 › 废纸篓」；
 *  - 右栏：52px 统一工具栏（‹ 返回上级 + 当前文件夹名 | 视图分段器 + 新建 + 刷新 + 上传）
 *          + 唯一滚动的文件画布（macOS 蓝色文件夹 / Finder 列表）+ 28px 底栏（路径栏 + 数量 / 权限 / 上传上限）；
 *  - ≤899px：iOS 导航栏「‹ 桌面」+ 搜索、废纸篓与位置胶囊。
 * 所有数据仍来自真实文件 API（上传 / 下载 / 新建 / 重命名 / 移动 / 复制 / 删除 / 废纸篓）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRouter } from "vue-router";
import {
  Archive,
  ArchiveRestore,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Eye,
  File,
  FileArchive,
  FileCode2,
  FilePenLine,
  FileText,
  Film,
  Folder,
  FolderOpen,
  FolderPlus,
  Grid2X2,
  Image as ImageIcon,
  List,
  Lock,
  MoreHorizontal,
  Music,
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
  copyFile,
  createFolder,
  deleteFile,
  emptyTrash,
  fileDownloadUrl,
  fileErrorText,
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
import { detectFileLanguage, isEditableEntry } from "@/lib/fileEditor";
import { formatBytes, formatDateTime } from "@/utils/format";

type FileKind = "image" | "video" | "audio" | "archive" | "code" | "text" | "other";
type ViewMode = "grid" | "list";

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

/* ---------- 弹窗状态 ---------- */

const mkdirOpen = ref(false);
const mkdirName = ref("");
const mkdirError = ref("");
const mkdirBusy = ref(false);
const mkdirRef = ref<HTMLElement | null>(null);

const renameOpen = ref(false);
const renameTarget = ref<FileEntry | null>(null);
const renameName = ref("");
const renameError = ref("");
const renameBusy = ref(false);
const renameRef = ref<HTMLElement | null>(null);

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

const locationLabel = computed(() => {
  const root = activeRoot.value?.label || "文件";
  return currentPath.value ? `${root} / ${currentPath.value.split("/").filter(Boolean).join(" / ")}` : root;
});
/** 工具栏标题：当前文件夹名（最后一段面包屑），在根目录时为位置名称。 */
const folderTitle = computed(() => breadcrumbs.value[breadcrumbs.value.length - 1]?.name || activeRoot.value?.label || "文件");
const uploadLimitLabel = computed(() => formatBytes(maxUploadBytes.value));
const countLabel = computed(() =>
  searching.value
    ? `显示 ${visibleEntries.value.length} / 共 ${entries.value.length} 项`
    : `共 ${entries.value.length} 项`,
);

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
  } catch (error) {
    listError.value = fileErrorText(error);
    entries.value = [];
    total.value = 0;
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

function downloadEntry(entry: FileEntry) {
  if (!activeRoot.value || entry.isDir) return;
  window.open(fileDownloadUrl(activeRoot.value.id, entry.path), "_blank", "noopener,noreferrer");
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
const menuTarget = ref<FileEntry | null>(null);

const menuItems = computed<MenuItem[]>(() => {
  const entry = menuTarget.value;
  if (!entry) return [];
  const items: MenuItem[] = [];
  if (entry.isDir) {
    items.push({ key: "open", label: "打开", icon: FolderOpen });
  } else {
    if (isEditableEntry(entry)) {
      items.push({
        key: "edit",
        label: readOnly.value ? "查看内容" : "编辑",
        icon: readOnly.value ? Eye : FilePenLine,
      });
    }
    items.push({ key: "download", label: "下载", icon: Download });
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

function openMenu(entry: FileEntry, event: MouseEvent) {
  menuTarget.value = entry;
  const width = 200;
  const dividers = menuItems.value.filter((item) => item.divider).length;
  const height = menuItems.value.length * 24 + dividers * 11 + 38;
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
  menuOpen.value = true;
  void nextTick(() => window.addEventListener("scroll", closeMenu, { once: true, capture: true }));
}

function closeMenu() {
  menuOpen.value = false;
}

function handleMenu(key: string) {
  const entry = menuTarget.value;
  menuOpen.value = false;
  if (!entry) return;
  if (key === "open") openEntry(entry);
  else if (key === "edit") openEditor(entry);
  else if (key === "download") downloadEntry(entry);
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

/* ---------- 新建文件夹 / 重命名 / 移动 / 复制 / 删除 ---------- */

function openMkdir() {
  mkdirName.value = "";
  mkdirError.value = "";
  mkdirOpen.value = true;
}

async function submitMkdir() {
  const name = mkdirName.value.trim().replace(/^\/+|\/+$/g, "");
  if (!name) {
    mkdirError.value = "请输入文件夹名称";
    return;
  }
  if (name.split("/").some((part) => part === "." || part === "..")) {
    mkdirError.value = "名称不能包含 . 或 .. 路径段";
    return;
  }
  if (!activeRoot.value) return;
  mkdirBusy.value = true;
  mkdirError.value = "";
  try {
    await createFolder(activeRoot.value.id, joinPath(currentPath.value, name), authState.csrfToken);
    mkdirOpen.value = false;
    await loadDir();
  } catch (error) {
    mkdirError.value = fileErrorText(error);
  } finally {
    mkdirBusy.value = false;
  }
}

function openRename(entry: FileEntry) {
  renameTarget.value = entry;
  renameName.value = entry.name;
  renameError.value = "";
  renameOpen.value = true;
}

async function submitRename() {
  const entry = renameTarget.value;
  const name = renameName.value.trim();
  if (!entry) return;
  if (!name) {
    renameError.value = "请输入新名称";
    return;
  }
  if (name.includes("/")) {
    renameError.value = "新名称不能包含 /";
    return;
  }
  if (!activeRoot.value) return;
  renameBusy.value = true;
  renameError.value = "";
  try {
    await renameFile(activeRoot.value.id, entry.path, name, authState.csrfToken);
    renameOpen.value = false;
    await loadDir();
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
    await loadDir();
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
    await loadDir();
  } catch (error) {
    deleteError.value = fileErrorText(error);
  } finally {
    deleteBusy.value = false;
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
    await Promise.all([loadTrash(), loadDir()]);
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

useModalKeyboard(mkdirRef, () => (mkdirOpen.value = false));
useModalKeyboard(renameRef, () => (renameOpen.value = false));
useModalKeyboard(transferRef, () => (transferOpen.value = false));
useModalKeyboard(deleteRef, () => (deleteOpen.value = false));
useModalKeyboard(trashRef, () => (trashOpen.value = false));
useModalKeyboard(emptyRef, () => (emptyOpen.value = false));

/** 是否有任何弹窗 / 菜单打开：此时窗口级快捷键不处理（弹窗自己的 Esc 在 useModalKeyboard 里）。 */
const anyOverlayOpen = computed(
  () =>
    menuOpen.value ||
    editorOpen.value ||
    mkdirOpen.value ||
    renameOpen.value ||
    transferOpen.value ||
    deleteOpen.value ||
    trashOpen.value ||
    emptyOpen.value,
);

/** 窗口快捷键：没有弹窗 / 菜单时 ⌘F / Ctrl+F 聚焦搜索框；Esc 关闭菜单，或在没有弹窗时清空搜索。 */
function onWindowKeydown(event: KeyboardEvent) {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "f") {
    // 弹窗或菜单打开时不抢焦点，也不拦截浏览器默认行为。
    if (!hasRoots.value || anyOverlayOpen.value) return;
    event.preventDefault();
    searchInput.value?.focus();
    searchInput.value?.select();
    return;
  }
  if (event.key !== "Escape") return;
  if (menuOpen.value) {
    closeMenu();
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
              v-if="!readOnly && hasRoots"
              class="fm-icon-btn"
              type="button"
              aria-label="新建文件夹"
              title="新建文件夹"
              @click="openMkdir"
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
              @click="triggerUpload"
            >
              <Upload :size="13" />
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
          :class="{ 'is-dragging': dragActive }"
          @scroll.passive="onCanvasScroll"
          @dragenter.prevent="onDragEnter"
          @dragover.prevent
          @dragleave.prevent="onDragLeave"
          @drop.prevent="onDrop"
        >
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
            <span v-else-if="readOnly">这是一个只读位置，不支持上传或新建文件夹。</span>
            <span v-else>拖入文件即可上传，或使用工具栏的上传与新建文件夹。</span>
            <button v-if="searching" class="set-btn set-btn--ghost" type="button" @click="clearSearch()">清空搜索</button>
          </div>

          <div v-else-if="viewMode === 'grid'" class="fm-grid">
            <div
              v-for="entry in visibleEntries"
              :key="entry.path"
              class="fm-tile"
              @contextmenu.prevent.stop="openMenu(entry, $event)"
            >
              <button class="fm-tile__main" type="button" :title="entry.name" @click="openEntry(entry)">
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
                @click.stop="openMenu(entry, $event)"
              >
                <MoreHorizontal :size="14" />
              </button>
            </div>
          </div>

          <div v-else class="fm-table">
            <div class="fm-table__head" role="row">
              <span>名称</span>
              <span>修改日期</span>
              <span class="fm-num">大小</span>
              <span />
            </div>
            <div
              v-for="entry in visibleEntries"
              :key="entry.path"
              class="fm-table__row"
              role="row"
              @contextmenu.prevent.stop="openMenu(entry, $event)"
            >
              <button class="fm-table__name" type="button" :title="entry.name" @click="openEntry(entry)">
                <span v-if="entry.isDir" class="fm-folder fm-folder--mini" aria-hidden="true">
                  <span class="fm-folder__back" />
                  <span class="fm-folder__front" />
                </span>
                <component v-else :is="fileIcon(entry)" :size="15" :class="`fm-mini-file is-${fileKind(entry)}`" />
                <span>{{ entry.name }}</span>
              </button>
              <span class="fm-table__date">{{ formatDate(entry.modifiedAt) }}</span>
              <span class="fm-table__size fm-num">{{ entry.isDir ? "—" : formatBytes(entry.size) }}</span>
              <button class="fm-table__more" type="button" :aria-label="`${entry.name} 的更多操作`" @click.stop="openMenu(entry, $event)">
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

    <!-- 操作菜单 -->
    <Teleport to="body">
      <div v-if="menuOpen" class="fm-menu-layer" @click="closeMenu" @contextmenu.prevent="closeMenu">
        <div class="fm-menu" role="menu" :style="{ left: menuAt.x + 'px', top: menuAt.y + 'px' }" @click.stop>
          <div class="fm-menu__head">
            <Folder v-if="menuTarget?.isDir" :size="12" />
            <component v-else-if="menuTarget" :is="fileIcon(menuTarget)" :size="12" />
            <span>{{ menuTarget?.name }}</span>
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

    <!-- 新建文件夹 -->
    <Transition name="fm-sheet">
      <div v-if="mkdirOpen" class="fm-scrim" @click.self="mkdirOpen = false">
        <div ref="mkdirRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-mk-title">
          <div class="fm-sheet__icon fm-sheet__icon--folder" aria-hidden="true">
            <span class="fm-folder"><span class="fm-folder__back" /><span class="fm-folder__front"><FolderPlus :size="18" :stroke-width="2" /></span></span>
          </div>
          <h2 id="fm-mk-title" class="fm-sheet__title">新建文件夹</h2>
          <p class="fm-sheet__desc">将在「{{ locationLabel }}」中创建新文件夹。</p>
          <input v-model="mkdirName" class="fm-input" placeholder="未命名文件夹" aria-label="文件夹名称" @keyup.enter="submitMkdir">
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

    <!-- 重命名 -->
    <Transition name="fm-sheet">
      <div v-if="renameOpen" class="fm-scrim" @click.self="renameOpen = false">
        <div ref="renameRef" class="fm-sheet" role="dialog" aria-modal="true" aria-labelledby="fm-rn-title">
          <div class="fm-sheet__icon fm-sheet__icon--gray"><Pencil :size="24" /></div>
          <h2 id="fm-rn-title" class="fm-sheet__title">重命名</h2>
          <div class="fm-sheet__subject">{{ renameTarget?.path }}</div>
          <input v-model="renameName" class="fm-input" aria-label="新名称" @keyup.enter="submitRename">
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
