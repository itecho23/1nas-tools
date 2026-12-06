<script setup lang="ts">
/**
 * AppIcon —— 统一的「应用图标」渲染。
 *
 * 解析顺序（全部内置应用与自定义应用共用）：
 *  1. 调用方显式传入 `src`（例如后端返回的图标地址）。
 *  2. 应用中心内置应用：`GET /api/v1/catalog/apps/{id}/icon`（目录中的 icon.svg）。
 *     自定义部署实例：`GET /api/v1/instances/{id}/icon`（按部署时选择的配色生成的徽章）。
 *  3. 系统入口（应用商城、文件、设置等）使用打包的 /apps/{id}.svg。
 *  4. 都不存在时渲染优雅的首字母徽章（渐变 squircle + 字符），不会出现破图。
 *
 * 与亮/暗主题完全兼容：徽章使用主题 token 派生颜色，并带上同心圆角与内描边。
 */
import { computed, nextTick, onMounted, ref, watch } from "vue";
import { catalogIconUrl, instanceIconUrl } from "@/api/client";

const props = withDefaults(
  defineProps<{
    id: string;
    size?: number;
    alt?: string;
    /** 显式图片地址（实例列表返回的 iconUrl）。 */
    src?: string;
    /** 内置应用使用目录图标接口解析，默认 true。 */
    catalog?: boolean;
    /** 实例图标：自定义部署实例使用 /instances/{id}/icon。 */
    instance?: string;
    /** 自定义应用可指定徽章底色（#RRGGBB）。 */
    color?: string;
    /** 打开应用图标的原始 SVG（详情页展示）。 */
    linkable?: boolean;
  }>(),
  { size: 64, alt: "", src: "", catalog: true, instance: "", color: "", linkable: false },
);

/** 已打包的系统入口图标：不访问后端，避免无谓的 401/404。 */
const SYSTEM_ICONS: Record<string, string> = {
  "app-store": "/apps/app-store.svg",
  files: "/apps/files.svg",
  "my-apps": "/apps/my-apps.svg",
  settings: "/apps/settings.svg",
  backup: "/apps/backup.svg",
  suite: "/apps/suite.svg",
  alist: "/apps/alist.svg",
};

/** 随前端打包的静态兜底应用图标（仅列出真实存在于 public/apps/ 的文件，避免无意义的 404）。 */
const BUNDLED_APP_ICONS = new Set([
  "adguard-home",
  "home-assistant",
  "jellyfin",
  "moviepilot",
  "openlist",
  "qbittorrent",
  "uptime-kuma",
  "vaultwarden",
]);

// 清理旧版本残留在 localStorage 的永久失败黑名单，避免面板重启或会话过期导致图标永久失效。
try {
  window.localStorage.removeItem("1nas.icon-missing");
} catch {
  /* 忽略隐私模式等存储限制 */
}

const sources = computed<string[]>(() => {
  const list: string[] = [];
  if (props.src) list.push(props.src);
  if (SYSTEM_ICONS[props.id] && !props.instance) {
    list.push(SYSTEM_ICONS[props.id]);
  } else if (props.instance) {
    list.push(instanceIconUrl(props.instance));
  } else if (props.catalog && props.id) {
    list.push(catalogIconUrl(props.id));
  }
  if (!SYSTEM_ICONS[props.id] && BUNDLED_APP_ICONS.has(props.id) && !props.instance) {
    list.push(`/apps/${props.id}.svg`);
  }
  return [...new Set(list)];
});

const attempt = ref(0);
const failed = ref(false);
const loaded = ref(false);
const imgRef = ref<HTMLImageElement | null>(null);

const resolvedSources = computed(() => {
  const list = [...sources.value];
  const fallback = BUNDLED_APP_ICONS.has(props.id) ? `/apps/${props.id}.svg` : "";
  if (fallback && !list.includes(fallback)) list.push(fallback);
  return list;
});

watch(
  () => sources.value.join("|"),
  () => {
    attempt.value = 0;
    failed.value = false;
  },
);

const current = computed(() => resolvedSources.value[Math.min(attempt.value, resolvedSources.value.length - 1)] ?? "");

function syncCachedLoaded() {
  const el = imgRef.value;
  if (el && el.complete && el.naturalWidth > 0) {
    loaded.value = true;
  }
}

watch(
  current,
  () => {
    loaded.value = false;
    void nextTick(syncCachedLoaded);
  },
  { immediate: true },
);

onMounted(syncCachedLoaded);

function handleLoad() {
  loaded.value = true;
}

function handleError() {
  if (attempt.value < resolvedSources.value.length - 1) {
    attempt.value += 1;
    return;
  }
  loaded.value = true;
  failed.value = true;
}

const palette = ["#2f6fed", "#5b7cfa", "#8b5cf6", "#c060a1", "#e2574c", "#e8862e", "#2f9e6e", "#0f9fa8", "#596174"];

const badgeColor = computed(() => {
  if (/^#[0-9a-fA-F]{6}$/.test(props.color)) return props.color;
  let sum = 0;
  for (const ch of props.id || "app") sum = (sum * 31 + ch.charCodeAt(0)) % 1_000_003;
  return palette[sum % palette.length];
});

/** 首字母徽章：拉丁字符取 2 个字符，中文取 1 个字。 */
const glyph = computed(() => {
  const name = (props.alt || props.id || "A").trim();
  const chars = Array.from(name);
  if (!chars.length) return "A";
  if (chars[0].charCodeAt(0) < 128) {
    const second = chars[1] && chars[1].charCodeAt(0) < 128 ? chars[1].toLowerCase() : "";
    return (chars[0] + second).toUpperCase();
  }
  return chars[0];
});

const radius = computed(() => Math.max(6, Math.round(props.size * 0.22)));
const fontSize = computed(() => Math.max(9, Math.round(props.size * (glyph.value.length > 1 ? 0.36 : 0.44))));
const boxStyle = computed(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
  borderRadius: `${radius.value}px`,
}));

function openOriginal() {
  if (!props.linkable || !current.value || failed.value) return;
  window.open(current.value, "_blank", "noopener,noreferrer");
}
</script>

<template>
  <img
    v-if="!failed && current"
    ref="imgRef"
    class="casa-app-icon"
    :class="{ 'is-loaded': loaded }"
    :src="current"
    :style="boxStyle"
    :alt="alt"
    loading="lazy"
    decoding="async"
    draggable="false"
    :tabindex="linkable ? 0 : undefined"
    :role="linkable ? 'button' : undefined"
    @load="handleLoad"
    @error="handleError"
    @click="openOriginal"
    @keydown.enter="openOriginal"
  />
  <span
    v-else
    class="casa-app-icon casa-app-icon--badge"
    :style="{
      ...boxStyle,
      background: `linear-gradient(160deg, color-mix(in srgb, ${badgeColor} 82%, #ffffff) 0%, ${badgeColor} 100%)`,
      fontSize: `${fontSize}px`,
    }"
    :aria-label="alt || id"
    role="img"
  >
    {{ glyph }}
  </span>
</template>

<style scoped>
.casa-app-icon {
  display: block;
  flex: 0 0 auto;
  object-fit: contain;
  filter: drop-shadow(0 4px 12px rgba(0, 0, 0, 0.22));
  opacity: 0;
  transform: scale(0.94);
  transition: opacity 220ms var(--ease-out), transform var(--dur-base) var(--ease-apple);
}

.casa-app-icon.is-loaded,
.casa-app-icon--badge {
  opacity: 1;
  transform: none;
}

@media (prefers-reduced-motion: reduce) {
  .casa-app-icon {
    opacity: 1;
    transform: none;
    transition: none;
  }
}

.casa-app-icon[role="button"] {
  cursor: zoom-in;
}

.casa-app-icon--badge {
  display: inline-grid;
  place-items: center;
  border: 1px solid rgb(255 255 255 / 0.22);
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.28),
    0 4px 12px rgba(0, 0, 0, 0.22);
  color: #ffffff;
  font-family: var(--font-display, system-ui, -apple-system, "PingFang SC", sans-serif);
  font-weight: 650;
  letter-spacing: -0.01em;
  line-height: 1;
  user-select: none;
}

:global([data-theme="white"]) .casa-app-icon {
  filter: drop-shadow(0 3px 10px rgba(15, 23, 42, 0.14));
}

:global([data-theme="white"]) .casa-app-icon--badge {
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.32),
    0 3px 10px rgba(15, 23, 42, 0.14);
}
</style>
