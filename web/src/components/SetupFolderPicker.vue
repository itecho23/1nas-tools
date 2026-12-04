<script setup lang="ts">
// 设置助理的目录选择器（仿 macOS 打开面板，以 sheet 形式从窗口顶部落下）。
// 浏览走只读接口 /setup/browse；「新建文件夹」只在前端记录，真正的目录由 POST /setup 创建。
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from "vue";
import { ChevronLeft, ChevronRight, CircleAlert, FolderPlus, HardDrive, LoaderCircle, Monitor, Server } from "lucide-vue-next";
import { ApiError, apiErrorMessage, browseSetupDir, type SetupBrowse } from "@/api/client";
import { formatBytes } from "@/utils/format";

interface Place {
  name: string;
  path: string;
  freeBytes: number;
  writable: boolean;
}
const props = defineProps<{
  title: string;
  initialPath: string;
  places: Place[];
  /** 浏览函数：设置助理用初始化前的接口，登录后用 /host/browse。 */
  browse?: (path: string, signal?: AbortSignal) => Promise<SetupBrowse>;
}>();
const browseDir = (path: string, signal?: AbortSignal) => (props.browse ?? browseSetupDir)(path, signal);
const emit = defineEmits<{ select: [path: string]; close: [] }>();

const current = ref("/");
const listing = ref<SetupBrowse | null>(null);
const loading = ref(false);
const loadError = ref("");
const selected = ref<string | null>(null);
// 用户新建、尚不存在的目录（绝对路径）
const pending = ref<Set<string>>(new Set());
const creating = ref(false);
const newName = ref("");
const newNameError = ref("");
const nameInput = ref<HTMLInputElement | null>(null);
let controller: AbortController | null = null;

function clean(path: string): string {
  const v = path.trim().replace(/\/+/g, "/");
  return v.length > 1 ? v.replace(/\/$/, "") : v || "/";
}
function join(base: string, name: string): string {
  return base === "/" ? `/${name}` : `${base}/${name}`;
}
function parentOf(path: string): string {
  const i = path.lastIndexOf("/");
  return i <= 0 ? "/" : path.slice(0, i);
}

const isVirtual = computed(() => pending.value.has(current.value));
const crumbs = computed(() => {
  const parts = current.value.split("/").filter(Boolean);
  const out = [{ name: "/", path: "/" }];
  parts.forEach((name, i) => out.push({ name, path: "/" + parts.slice(0, i + 1).join("/") }));
  return out;
});
const entries = computed(() => {
  const existing = isVirtual.value ? [] : listing.value?.entries ?? [];
  const names = new Set(existing.map((e) => e.name));
  const fresh = [...pending.value]
    .filter((p) => parentOf(p) === current.value && !names.has(p.slice(p.lastIndexOf("/") + 1)))
    .map((p) => ({ name: p.slice(p.lastIndexOf("/") + 1), path: p, fresh: true }));
  return [...fresh, ...existing.map((e) => ({ ...e, fresh: false }))];
});
// 侧边栏高亮：当前目录所在的位置（最长前缀）
const activePlace = computed(() => {
  let best: Place | null = null;
  for (const place of props.places) {
    const inside = place.path === "/" || current.value === place.path || current.value.startsWith(place.path + "/");
    if (inside && (!best || place.path.length > best.path.length)) best = place;
  }
  return best?.path ?? null;
});
const target = computed(() => selected.value ?? current.value);
const readOnly = computed(() => !isVirtual.value && listing.value !== null && !listing.value.writable);

async function open(path: string) {
  current.value = path;
  selected.value = null;
  creating.value = false;
  loadError.value = "";
  if (pending.value.has(path)) {
    listing.value = null;
    return;
  }
  controller?.abort();
  controller = new AbortController();
  loading.value = true;
  try {
    listing.value = await browseDir(path, controller.signal);
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") return;
    listing.value = null;
    loadError.value = apiErrorMessage(err);
  } finally {
    loading.value = false;
  }
}

// 从输入框里的路径打开：路径不存在时，回退到最近的已有上级，缺的部分记为「新建」
async function openInitial() {
  let path = clean(props.initialPath || "/");
  if (!path.startsWith("/")) path = "/";
  const missing: string[] = [];
  for (;;) {
    try {
      listing.value = await browseDir(path);
      break;
    } catch (err) {
      if (path === "/" || !(err instanceof ApiError) || err.status !== 404) {
        listing.value = null;
        loadError.value = apiErrorMessage(err);
        break;
      }
      missing.unshift(path);
      path = parentOf(path);
    }
  }
  current.value = path;
  if (missing.length) {
    missing.forEach((p) => pending.value.add(p));
    await open(missing[missing.length - 1]);
  }
}

function startCreate() {
  creating.value = true;
  newName.value = "新建文件夹";
  newNameError.value = "";
  void nextTick(() => nameInput.value?.select());
}

function confirmCreate() {
  const name = newName.value.trim();
  if (!name) {
    newNameError.value = "请输入名称";
    return;
  }
  if (name === "." || name === ".." || name.includes("/")) {
    newNameError.value = "名称不能包含 / 或为 . ..";
    return;
  }
  if (entries.value.some((e) => e.name === name)) {
    newNameError.value = "已存在同名文件夹";
    return;
  }
  const path = join(current.value, name);
  pending.value.add(path);
  creating.value = false;
  selected.value = path;
}

function choose() {
  emit("select", target.value);
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.stopPropagation();
    if (creating.value) creating.value = false;
    else emit("close");
  }
}

onMounted(() => {
  void openInitial();
  window.addEventListener("keydown", onKeydown, true);
});
onBeforeUnmount(() => {
  controller?.abort();
  window.removeEventListener("keydown", onKeydown, true);
});
</script>

<template>
  <div class="fp-layer" @click.self="emit('close')">
    <div class="fp" role="dialog" aria-modal="true" :aria-label="title" @keydown.enter.stop>
      <aside class="fp__side">
        <span class="fp__side-title">位置</span>
        <button
          v-for="place in places"
          :key="place.path"
          type="button"
          class="fp__place"
          :class="{ 'is-on': activePlace === place.path }"
          @click="open(place.path)"
        >
          <Server v-if="place.path !== '/' && place.name === '管理器数据目录'" :size="15" />
          <Monitor v-else-if="place.path === '/'" :size="15" />
          <HardDrive v-else :size="15" />
          <span class="fp__place-text">
            <span>{{ place.name }}</span>
            <small v-if="place.freeBytes">{{ place.writable ? `可用 ${formatBytes(place.freeBytes)}` : "只读" }}</small>
          </span>
        </button>
      </aside>

      <section class="fp__main">
        <header class="fp__head">
          <button type="button" class="fp__nav" :disabled="current === '/'" aria-label="上一级" @click="open(parentOf(current))">
            <ChevronLeft :size="16" />
          </button>
          <nav class="fp__crumbs" aria-label="路径">
            <template v-for="(crumb, i) in crumbs" :key="crumb.path">
              <ChevronRight v-if="i > 1" :size="11" class="fp__sep" />
              <button type="button" :class="{ 'is-current': crumb.path === current }" @click="open(crumb.path)">{{ crumb.name }}</button>
            </template>
          </nav>
          <button type="button" class="fp__new" :disabled="loading || !!loadError" @click="startCreate">
            <FolderPlus :size="14" />新建文件夹
          </button>
        </header>

        <div class="fp__list" role="listbox" :aria-busy="loading">
          <div v-if="loading" class="fp__state"><LoaderCircle :size="16" class="fp__spin" />正在读取…</div>
          <div v-else-if="loadError" class="fp__state is-bad"><CircleAlert :size="16" />{{ loadError }}</div>
          <template v-else>
            <div v-if="creating" class="fp__row is-editing">
              <i class="fp__folder is-new" />
              <input
                ref="nameInput"
                v-model="newName"
                class="fp__name-input"
                spellcheck="false"
                aria-label="新文件夹名称"
                @keydown.enter.prevent.stop="confirmCreate"
                @blur="newName.trim() ? confirmCreate() : (creating = false)"
              />
              <small v-if="newNameError" class="is-bad">{{ newNameError }}</small>
            </div>
            <button
              v-for="(entry, i) in entries"
              :key="entry.path"
              type="button"
              role="option"
              class="fp__row"
              :class="{ 'is-on': selected === entry.path }"
              :style="{ animationDelay: Math.min(i, 12) * 18 + 'ms' }"
              :aria-selected="selected === entry.path"
              @click="selected = entry.path"
              @dblclick="open(entry.path)"
            >
              <i class="fp__folder" :class="{ 'is-new': entry.fresh }" />
              <span class="fp__name">{{ entry.name }}</span>
              <em v-if="entry.fresh" class="fp__tag">新建</em>
              <ChevronRight :size="14" class="fp__enter" @click.stop="open(entry.path)" />
            </button>
            <div v-if="!entries.length && !creating" class="fp__empty">
              <i class="fp__folder fp__folder--big" :class="{ 'is-new': isVirtual }" />
              <span>{{ isVirtual ? "新文件夹，完成设置时创建" : "这里没有子文件夹" }}</span>
            </div>
            <div v-if="listing?.truncated" class="fp__state">仅显示前 500 个文件夹</div>
          </template>
        </div>

        <footer class="fp__foot">
          <div class="fp__target" :class="{ 'is-warn': readOnly && !selected }">
            <small>{{ title }}</small>
            <code :title="target">{{ readOnly && !selected ? "当前文件夹只读，不能选择" : target }}</code>
          </div>
          <button type="button" class="fp__btn" @click="emit('close')">取消</button>
          <button type="button" class="fp__btn fp__btn--primary" :disabled="(readOnly && !selected) || !!loadError" @click="choose">选择</button>
        </footer>
      </section>
    </div>
  </div>
</template>

<style scoped>
.fp-layer {
  position: absolute;
  inset: 0;
  z-index: 5;
  display: grid;
  place-items: center;
  padding: 18px;
  background: rgba(0, 0, 0, 0.38);
  backdrop-filter: blur(6px);
  -webkit-backdrop-filter: blur(6px);
  animation: fp-fade 0.22s ease both;
}
.fp {
  display: flex;
  width: min(600px, 100%);
  height: min(440px, 100%);
  border: 0.5px solid rgba(255, 255, 255, 0.16);
  border-radius: 14px;
  background: #242428;
  box-shadow: inset 0 0.5px 0 rgba(255, 255, 255, 0.1), 0 30px 80px rgba(0, 0, 0, 0.6);
  color: #f5f5f7;
  font-size: 13px;
  text-align: left;
  overflow: hidden;
  animation: fp-in 0.34s cubic-bezier(0.2, 0.9, 0.25, 1.1) both;
}
@keyframes fp-fade { from { opacity: 0; } }
@keyframes fp-in { from { opacity: 0; transform: translateY(10px) scale(0.96); } }

/* 侧边栏 */
.fp__side { display: flex; flex: none; width: 168px; flex-direction: column; gap: 2px; border-right: 0.5px solid rgba(255, 255, 255, 0.07); background: rgba(255, 255, 255, 0.035); padding: 14px 8px; overflow-y: auto; }
.fp__side-title { margin: 0 8px 6px; color: rgba(235, 235, 245, 0.4); font-size: 11px; font-weight: 600; }
.fp__place { display: flex; align-items: center; gap: 9px; border: 0; border-radius: 7px; background: none; padding: 6px 8px; color: rgba(245, 245, 247, 0.86); font: inherit; text-align: left; cursor: pointer; transition: background 0.15s ease; }
.fp__place svg { flex: none; color: #409cff; }
.fp__place:hover { background: rgba(255, 255, 255, 0.06); }
.fp__place.is-on { background: rgba(255, 255, 255, 0.11); }
.fp__place-text { display: flex; min-width: 0; flex-direction: column; }
.fp__place-text span { overflow: hidden; font-size: 12.5px; text-overflow: ellipsis; white-space: nowrap; }
.fp__place-text small { color: rgba(235, 235, 245, 0.42); font-size: 10.5px; }

/* 主区 */
.fp__main { display: flex; flex: 1; min-width: 0; flex-direction: column; }
.fp__head { display: flex; align-items: center; gap: 8px; height: 46px; box-sizing: border-box; border-bottom: 0.5px solid rgba(255, 255, 255, 0.07); padding: 0 10px; }
.fp__nav { display: grid; flex: none; width: 26px; height: 26px; place-items: center; border: 0; border-radius: 6px; background: none; color: rgba(245, 245, 247, 0.8); cursor: pointer; }
.fp__nav:hover:not(:disabled) { background: rgba(255, 255, 255, 0.08); }
.fp__nav:disabled { opacity: 0.3; cursor: default; }
.fp__crumbs { display: flex; flex: 1; min-width: 0; align-items: center; gap: 1px; overflow: hidden; white-space: nowrap; }
.fp__crumbs button { flex: none; border: 0; border-radius: 5px; background: none; padding: 3px 5px; color: rgba(235, 235, 245, 0.55); font: inherit; font-size: 12.5px; cursor: pointer; }
.fp__crumbs button:hover { background: rgba(255, 255, 255, 0.07); color: #f5f5f7; }
.fp__crumbs button.is-current { color: #f5f5f7; font-weight: 600; }
.fp__sep { flex: none; color: rgba(235, 235, 245, 0.28); }
.fp__new { display: inline-flex; flex: none; align-items: center; gap: 5px; height: 26px; border: 0; border-radius: 6px; background: rgba(10, 132, 255, 0.16); padding: 0 10px; color: #6cb6ff; font: inherit; font-size: 12px; font-weight: 500; cursor: pointer; transition: background 0.15s ease; }
.fp__new:hover:not(:disabled) { background: rgba(10, 132, 255, 0.26); }
.fp__new:disabled { opacity: 0.4; cursor: default; }

.fp__list { flex: 1; overflow-y: auto; padding: 6px 8px; }
.fp__row {
  display: flex;
  width: 100%;
  align-items: center;
  gap: 10px;
  min-height: 30px;
  border: 0;
  border-radius: 6px;
  background: none;
  padding: 0 8px;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: default;
  animation: fp-row 0.26s ease both;
}
.fp__row:nth-child(even):not(.is-on) { background: rgba(255, 255, 255, 0.022); }
@keyframes fp-row { from { opacity: 0; transform: translateX(-4px); } }
.fp__row:hover:not(.is-on) { background: rgba(255, 255, 255, 0.06); }
.fp__row.is-on { background: #0a6dff; }
.fp__row.is-on .fp__tag { background: rgba(255, 255, 255, 0.24); color: #fff; }
.fp__row.is-on .fp__enter { color: rgba(255, 255, 255, 0.85); }
.fp__name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.fp__enter { flex: none; border-radius: 4px; color: rgba(235, 235, 245, 0.35); cursor: pointer; }
.fp__enter:hover { background: rgba(255, 255, 255, 0.14); color: #fff; }
.fp__tag { flex: none; border-radius: 4px; background: rgba(48, 209, 88, 0.16); padding: 0 6px; color: #30d158; font-size: 10.5px; font-style: normal; font-weight: 600; line-height: 17px; }
.fp__folder { position: relative; flex: none; width: 18px; height: 13px; margin-top: 2px; border-radius: 2.5px; background: linear-gradient(180deg, #74c6ff, #2f8fff); box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.3); }
.fp__folder::before { position: absolute; top: -3px; left: 0; width: 7px; height: 4px; border-radius: 2px 2px 0 0; background: #74c6ff; content: ""; }
.fp__folder.is-new { background: linear-gradient(180deg, #7ee2b8, #26b36f); }
.fp__folder.is-new::before { background: #7ee2b8; }
.fp__folder--big { width: 46px; height: 34px; border-radius: 6px; transform-origin: bottom; animation: fp-bob 2.6s ease-in-out infinite; }
.fp__folder--big::before { top: -7px; width: 18px; height: 8px; border-radius: 4px 4px 0 0; }
@keyframes fp-bob { 50% { transform: translateY(-3px); } }
.fp__row.is-editing { background: rgba(10, 132, 255, 0.12); }
.fp__name-input { flex: 1; height: 22px; border: 0.5px solid rgb(10 132 255 / 0.9); border-radius: 5px; background: rgba(0, 0, 0, 0.3); box-shadow: 0 0 0 3px rgb(10 132 255 / 0.35); padding: 0 7px; color: #f5f5f7; font: inherit; outline: none; }
.fp__row small { flex: none; font-size: 11px; }
.is-bad { color: #ff8a82; }
.fp__state { display: flex; align-items: center; justify-content: center; gap: 8px; min-height: 80px; color: rgba(235, 235, 245, 0.45); font-size: 12px; }
.fp__empty { display: flex; height: 100%; min-height: 160px; flex-direction: column; align-items: center; justify-content: center; gap: 16px; color: rgba(235, 235, 245, 0.45); font-size: 12px; animation: fp-fade 0.3s ease both; }
.fp__spin { animation: fp-spin 0.9s linear infinite; }
@keyframes fp-spin { to { transform: rotate(360deg); } }

.fp__foot { display: flex; align-items: center; gap: 8px; border-top: 0.5px solid rgba(255, 255, 255, 0.07); padding: 10px 12px; }
.fp__target { display: flex; flex: 1; min-width: 0; flex-direction: column; gap: 1px; }
.fp__target small { color: rgba(235, 235, 245, 0.4); font-size: 10.5px; }
.fp__target code { overflow: hidden; color: rgba(245, 245, 247, 0.88); font-family: var(--font-mono); font-size: 11.5px; text-overflow: ellipsis; white-space: nowrap; }
.fp__target.is-warn code { color: #ffb340; font-family: inherit; }
.fp__btn { flex: none; height: 28px; border: 0.5px solid rgba(255, 255, 255, 0.12); border-radius: 7px; background: rgba(255, 255, 255, 0.1); padding: 0 14px; color: #f5f5f7; font: inherit; font-size: 12.5px; cursor: pointer; }
.fp__btn:hover { background: rgba(255, 255, 255, 0.15); }
.fp__btn:disabled { opacity: 0.4; cursor: default; }
.fp__btn--primary { border-color: transparent; background: linear-gradient(180deg, #3a95ff, #0a7aff); box-shadow: inset 0 0.5px 0 rgba(255, 255, 255, 0.3); }
.fp__btn--primary:hover { background: linear-gradient(180deg, #4ea0ff, #1d85ff); }

@media (max-width: 560px) {
  .fp__side { display: none; }
}
@media (prefers-reduced-motion: reduce) {
  .fp-layer, .fp, .fp__row, .fp__empty, .fp__folder--big { animation: none; }
}
</style>
