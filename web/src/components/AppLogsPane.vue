<script setup lang="ts">
// 应用日志面板：嵌在应用详情窗口的「日志」标签页里（仿 macOS「控制台」的过滤栏 + 日志区 + 状态栏）。
// 数据来自 GET /instances/{id}/logs；实时模式每 3 秒刷新一次，视图停在底部时自动滚到最新。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { ArrowDown, Check, ChevronsUpDown, Copy, LoaderCircle, RefreshCw, Search } from "lucide-vue-next";
import { apiErrorMessage, getInstanceLogs, type InstanceLogLine } from "@/api/client";

const props = defineProps<{ instanceId: string }>();

const TAILS = [100, 200, 500, 1000];
const lines = ref<InstanceLogLine[]>([]);
const services = ref<string[]>([]);
const service = ref("");
const tail = ref(200);
const query = ref("");
const follow = ref(true);
const loading = ref(false);
const error = ref("");
const fetchedAt = ref<Date | null>(null);
const copied = ref(false);
const pinned = ref(true); // 视图在底部
const body = ref<HTMLElement | null>(null);
let timer: number | undefined;
let controller: AbortController | null = null;

const containerTone = computed(() => {
  const names = [...new Set(lines.value.map((l) => l.container).filter(Boolean))] as string[];
  return Object.fromEntries(names.map((n, i) => [n, i % 6]));
});
const showContainer = computed(() => Object.keys(containerTone.value).length > 1);

const ERROR_RE = /\b(error|err|fatal|panic|exception|failed|failure)\b|\[(e|error|fatal)\]|level=(error|fatal)/i;
const WARN_RE = /\b(warn|warning|deprecated)\b|\[(w|warn)\]|level=warn/i;
function level(text: string): "error" | "warn" | "" {
  if (ERROR_RE.test(text)) return "error";
  if (WARN_RE.test(text)) return "warn";
  return "";
}

const needle = computed(() => query.value.trim().toLowerCase());
const visible = computed(() => {
  const q = needle.value;
  return lines.value
    .map((line, index) => ({ ...line, index, level: level(line.text) }))
    .filter((line) => !q || line.text.toLowerCase().includes(q) || (line.container ?? "").toLowerCase().includes(q));
});
const counts = computed(() => ({
  error: visible.value.filter((l) => l.level === "error").length,
  warn: visible.value.filter((l) => l.level === "warn").length,
}));

function shortName(container?: string): string {
  if (!container) return "";
  // inst_xxx-web-1 → web
  const parts = container.split("-");
  return parts.length >= 3 ? parts.slice(1, -1).join("-") : container;
}

function formatTime(value?: string): string {
  if (!value) return "";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  const pad = (n: number, w = 2) => String(n).padStart(w, "0");
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

/** 搜索命中处高亮：返回片段数组，模板里逐段渲染，不使用 v-html。 */
function pieces(text: string): { text: string; hit: boolean }[] {
  const q = needle.value;
  if (!q) return [{ text, hit: false }];
  const out: { text: string; hit: boolean }[] = [];
  const lower = text.toLowerCase();
  let from = 0;
  for (let i = lower.indexOf(q); i !== -1; i = lower.indexOf(q, from)) {
    if (i > from) out.push({ text: text.slice(from, i), hit: false });
    out.push({ text: text.slice(i, i + q.length), hit: true });
    from = i + q.length;
  }
  if (from < text.length) out.push({ text: text.slice(from), hit: false });
  return out;
}

async function load(quiet = false) {
  controller?.abort();
  controller = new AbortController();
  if (!quiet) loading.value = true;
  try {
    const result = await getInstanceLogs(props.instanceId, { service: service.value, tail: tail.value, signal: controller.signal });
    services.value = result.services;
    lines.value = result.lines;
    fetchedAt.value = new Date(result.fetchedAt);
    error.value = "";
    if (pinned.value) {
      await nextTick();
      scrollToBottom();
    }
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") return;
    error.value = apiErrorMessage(err);
  } finally {
    loading.value = false;
  }
}

function scrollToBottom() {
  const el = body.value;
  if (el) el.scrollTop = el.scrollHeight;
  pinned.value = true;
}
function onScroll() {
  const el = body.value;
  if (el) pinned.value = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
}

function schedule() {
  window.clearInterval(timer);
  if (follow.value) timer = window.setInterval(() => void load(true), 3000);
}

async function copyAll() {
  const text = visible.value.map((l) => [l.time, l.container, l.text].filter(Boolean).join(" ")).join("\n");
  try {
    await navigator.clipboard.writeText(text);
    copied.value = true;
    window.setTimeout(() => (copied.value = false), 1400);
  } catch {
    error.value = "复制失败：浏览器不允许访问剪贴板";
  }
}

watch(() => props.instanceId, () => {
  service.value = "";
  lines.value = [];
  void load();
});
watch([service, tail], () => {
  pinned.value = true;
  void load();
});
watch(follow, schedule);

onMounted(() => {
  void load();
  schedule();
});
onBeforeUnmount(() => {
  window.clearInterval(timer);
  controller?.abort();
});
</script>

<template>
  <div class="lg">
    <!-- 过滤栏：服务 / 行数弹出按钮、搜索框，右侧实时开关与无边框工具按钮 -->
    <div class="lg__bar">
      <label class="lg-pop" title="服务">
        <select v-model="service" aria-label="服务">
          <option value="">全部服务</option>
          <option v-for="svc in services" :key="svc" :value="svc">{{ svc }}</option>
        </select>
        <ChevronsUpDown :size="11" aria-hidden="true" />
      </label>
      <label class="lg-pop" title="显示行数">
        <select v-model.number="tail" aria-label="显示行数">
          <option v-for="n in TAILS" :key="n" :value="n">最近 {{ n }} 行</option>
        </select>
        <ChevronsUpDown :size="11" aria-hidden="true" />
      </label>
      <label class="lg-search">
        <Search :size="12" aria-hidden="true" />
        <input v-model="query" type="search" placeholder="搜索" spellcheck="false" aria-label="搜索日志" />
      </label>
      <span class="lg__spacer" />
      <label class="lg-switch" :class="{ 'is-on': follow }" title="每 3 秒刷新并跟随最新日志">
        <input v-model="follow" type="checkbox" />
        <i />实时
      </label>
      <button class="lg-tool" type="button" :disabled="loading" title="刷新" aria-label="刷新" @click="load()">
        <RefreshCw :size="14" :class="{ 'lg-spin': loading }" />
      </button>
      <button class="lg-tool" type="button" :disabled="!visible.length" :title="copied ? '已复制' : '复制全部'" aria-label="复制日志" @click="copyAll">
        <Check v-if="copied" :size="14" /><Copy v-else :size="14" />
      </button>
    </div>

    <div ref="body" class="lg__body" role="log" aria-live="off" @scroll="onScroll">
      <div v-if="loading && !lines.length" class="lg__state"><LoaderCircle :size="16" class="lg-spin" />正在读取日志…</div>
      <div v-else-if="error && !lines.length" class="lg__state is-bad">{{ error }}</div>
      <div v-else-if="!visible.length" class="lg__state">{{ needle ? "没有匹配的日志" : "暂无日志" }}</div>
      <template v-else>
        <div v-for="line in visible" :key="line.index" class="lg-line" :class="'is-' + (line.level || 'info')">
          <span class="lg-line__time">{{ formatTime(line.time) }}</span>
          <span v-if="showContainer && line.container" class="lg-line__src" :class="'tone-' + containerTone[line.container]">{{ shortName(line.container) }}</span>
          <span class="lg-line__text"><template v-for="(p, i) in pieces(line.text)" :key="i"><mark v-if="p.hit">{{ p.text }}</mark><template v-else>{{ p.text }}</template></template></span>
        </div>
      </template>
    </div>

    <Transition name="lg-fade">
      <button v-if="!pinned && visible.length" class="lg__jump" type="button" @click="scrollToBottom"><ArrowDown :size="12" />最新</button>
    </Transition>

    <footer class="lg__status">
      <span>{{ visible.length }} 行<template v-if="needle"> · 共 {{ lines.length }} 行</template></span>
      <span v-if="counts.error" class="is-error">{{ counts.error }} 错误</span>
      <span v-if="counts.warn" class="is-warn">{{ counts.warn }} 警告</span>
      <span class="lg__spacer" />
      <span v-if="error && lines.length" class="is-error">{{ error }}</span>
      <span v-else-if="fetchedAt">{{ follow ? "实时 · " : "" }}更新于 {{ fetchedAt.toLocaleTimeString() }}</span>
    </footer>
  </div>
</template>

<style scoped>
.lg { position: relative; display: flex; flex: 1 1 auto; min-height: 0; flex-direction: column; color: #f5f5f7; font-size: 13px; }

.lg__bar { display: flex; flex: none; align-items: center; gap: 6px; border-bottom: 0.5px solid rgba(0, 0, 0, 0.55); box-shadow: 0 0.5px 0 rgba(255, 255, 255, 0.04); padding: 7px 10px; }
.lg__spacer { flex: 1; }

/* 弹出按钮（NSPopUpButton）：推按钮外观 + 右侧上下箭头 */
.lg-pop { position: relative; display: inline-flex; align-items: center; }
.lg-pop select { height: 22px; appearance: none; border: 0.5px solid rgba(255, 255, 255, 0.08); border-radius: 5px; background: rgba(255, 255, 255, 0.13); box-shadow: 0 0.5px 1px rgba(0, 0, 0, 0.35), inset 0 0.5px 0 rgba(255, 255, 255, 0.07); padding: 0 22px 0 8px; color: #f5f5f7; font: inherit; font-size: 12px; outline: none; cursor: pointer; }
.lg-pop select:hover { background: rgba(255, 255, 255, 0.17); }
.lg-pop select:focus-visible { box-shadow: 0 0 0 3px rgb(10 132 255 / 0.5); }
.lg-pop svg { position: absolute; right: 6px; color: rgba(235, 235, 245, 0.6); pointer-events: none; }

.lg-search { display: inline-flex; width: 170px; align-items: center; gap: 5px; height: 22px; box-sizing: border-box; border: 0.5px solid rgba(255, 255, 255, 0.1); border-radius: 6px; background: rgba(0, 0, 0, 0.22); padding: 0 7px; color: rgba(235, 235, 245, 0.45); }
.lg-search:focus-within { border-color: rgb(10 132 255 / 0.9); box-shadow: 0 0 0 3px rgb(10 132 255 / 0.35); }
.lg-search input { flex: 1; min-width: 0; border: 0; background: none; color: #f5f5f7; font: inherit; font-size: 12px; outline: none; }

/* 迷你开关（NSSwitch .mini） */
.lg-switch { display: inline-flex; align-items: center; gap: 6px; margin-right: 4px; color: rgba(235, 235, 245, 0.75); font-size: 12px; cursor: pointer; user-select: none; }
.lg-switch input { position: absolute; opacity: 0; pointer-events: none; }
.lg-switch i { position: relative; width: 26px; height: 15px; border-radius: 8px; background: rgba(255, 255, 255, 0.18); transition: background 0.18s ease; }
.lg-switch i::after { position: absolute; top: 1.5px; left: 1.5px; width: 12px; height: 12px; border-radius: 50%; background: #fff; box-shadow: 0 1px 2px rgba(0, 0, 0, 0.4); content: ""; transition: transform 0.18s ease; }
.lg-switch.is-on i { background: #0a84ff; }
.lg-switch.is-on i::after { transform: translateX(11px); }
.lg-switch:has(input:focus-visible) i { box-shadow: 0 0 0 3px rgb(10 132 255 / 0.5); }

/* 无边框工具栏按钮：静止时只有图标，悬停出现浅底 */
.lg-tool { display: grid; width: 26px; height: 22px; place-items: center; border: 0; border-radius: 5px; background: transparent; color: rgba(235, 235, 245, 0.7); cursor: pointer; }
.lg-tool:hover:not(:disabled) { background: rgba(255, 255, 255, 0.08); color: #f5f5f7; }
.lg-tool:active:not(:disabled) { background: rgba(255, 255, 255, 0.14); }
.lg-tool:disabled { opacity: 0.35; cursor: default; }
.lg-tool:focus-visible { outline: none; box-shadow: 0 0 0 3px rgb(10 132 255 / 0.5); }

.lg__body { flex: 1; min-height: 0; overflow: auto; background: rgba(0, 0, 0, 0.28); padding: 6px 0; font-family: var(--font-mono); font-size: 11.5px; line-height: 1.6; }
.lg__state { display: flex; height: 100%; align-items: center; justify-content: center; gap: 8px; color: rgba(235, 235, 245, 0.45); font-family: var(--font-sans); font-size: 12.5px; }
.lg__state.is-bad { color: #ff8a82; }
.lg-line { display: flex; gap: 10px; padding: 0 12px; }
.lg-line:hover { background: rgba(255, 255, 255, 0.04); }
.lg-line.is-error { background: rgba(255, 69, 58, 0.08); }
.lg-line.is-error .lg-line__text { color: #ff8a82; }
.lg-line.is-warn .lg-line__text { color: #ffcc66; }
.lg-line__time { flex: none; color: rgba(235, 235, 245, 0.35); font-variant-numeric: tabular-nums; }
.lg-line__src { flex: none; min-width: 48px; font-weight: 600; }
.lg-line__text { min-width: 0; color: rgba(245, 245, 247, 0.88); white-space: pre-wrap; word-break: break-word; }
.lg-line mark { border-radius: 2px; background: rgba(255, 214, 10, 0.4); color: #fff; }
.tone-0 { color: #64d2ff; }
.tone-1 { color: #bf8bff; }
.tone-2 { color: #30d158; }
.tone-3 { color: #ff9f0a; }
.tone-4 { color: #ff6ab0; }
.tone-5 { color: #a2e05a; }

.lg__jump { position: absolute; right: 18px; bottom: 38px; display: inline-flex; align-items: center; gap: 4px; height: 24px; border: 0.5px solid rgba(255, 255, 255, 0.14); border-radius: 12px; background: rgba(50, 50, 55, 0.95); box-shadow: 0 4px 14px rgba(0, 0, 0, 0.45); padding: 0 10px; color: #f5f5f7; font: inherit; font-size: 12px; cursor: pointer; }
.lg-fade-enter-active, .lg-fade-leave-active { transition: opacity 0.18s ease, transform 0.18s ease; }
.lg-fade-enter-from, .lg-fade-leave-to { opacity: 0; transform: translateY(4px); }

.lg__status { display: flex; flex: none; align-items: center; gap: 10px; height: 26px; border-top: 0.5px solid rgba(255, 255, 255, 0.06); padding: 0 12px; color: rgba(235, 235, 245, 0.5); font-size: 11px; font-variant-numeric: tabular-nums; }
.lg__status .is-error { color: #ff6961; }
.lg__status .is-warn { color: #ffb340; }
.lg-spin { animation: lg-spin 0.9s linear infinite; }
@keyframes lg-spin { to { transform: rotate(360deg); } }
</style>
