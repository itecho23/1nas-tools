<script setup lang="ts">
import { computed, h, onBeforeUnmount, onMounted, ref } from "vue";
import { RouterView, useRoute, useRouter } from "vue-router";
import { Bell, LogOut, RefreshCw } from "lucide-vue-next";
import { NDropdown, NPopover, useMessage } from "naive-ui";
import BrandMark from "@/components/BrandMark.vue";
import { VISIBLE_THEME_MODES } from "@/theme-mode";
// 白色与跟随系统暂且隐藏；仅剩一种主题时不再渲染顶栏切换按钮，恢复时把可见列表加回来即可。
import ThemeSwitcher from "@/components/ThemeSwitcher.vue";
import { useWindowZoom } from "@/composables/useWindowZoom";
import {
  getPanelUpdate,
  getUpdateHistory,
  listInstanceUpdates,
  markUpdatesSeen,
  type InstanceUpdateItem,
  type PanelUpdateStatus,
  type UpdateRecord,
} from "@/api/client";
import { authState, logout } from "@/stores/auth";
import { hostState, refreshHostData, refreshHostMetrics, resetHostState } from "@/stores/host";
import { formatMenuBarDate, formatTime } from "@/utils/format";

const route = useRoute();
const router = useRouter();
const message = useMessage();

const now = ref(new Date());
let clockTimer: ReturnType<typeof setTimeout> | undefined;
let refreshTimer: ReturnType<typeof setInterval> | undefined;
let metricsTimer: ReturnType<typeof setInterval> | undefined;
let updateTimer: ReturnType<typeof setInterval> | undefined;

const timeText = computed(() => formatTime(now.value));
const dateText = computed(() => formatMenuBarDate(now.value));
const pageTitle = computed(() => String(route.meta.title ?? "桌面"));
const isWindowed = computed(() => route.meta.windowed === true);
/** 绿色交通灯的缩放状态：窗口路由上铺满菜单栏下方区域（≤899px 时窗口本就全屏）。 */
const { zoomed: windowZoomed } = useWindowZoom();
/** 桌面 ↔ 应用窗口使用窗口式过渡，窗口之间使用轻量交叉淡化。 */
const routeTransition = computed(() => (isWindowed.value ? "desktop-view" : "page-view"));

/** 面板新版本（来自 GET /system/update 的缓存结果，后台每几小时检查一次）。 */
const panelUpdate = ref<PanelUpdateStatus | null>(null);

const appUpdates = ref<InstanceUpdateItem[]>([]);

/** 管理员未查看过的自动更新记录（history 中 seenAt 为空）。 */
const unseenAutoUpdates = ref<UpdateRecord[]>([]);
const notificationsOpen = ref(false);
let autoNoticeOpened = false;

async function loadPanelUpdate() {
  const [panel, apps] = await Promise.allSettled([getPanelUpdate(), listInstanceUpdates()]);
  panelUpdate.value = panel.status === "fulfilled" ? panel.value : null;
  appUpdates.value = apps.status === "fulfilled" ? apps.value : [];
}

async function loadAutoUpdateNotices() {
  try {
    const page = await getUpdateHistory(20);
    unseenAutoUpdates.value = (page.records ?? []).filter((item) => item.trigger === "auto" && !item.seenAt);
  } catch {
    unseenAutoUpdates.value = [];
  }
  // 登录后第一次发现未查看的自动更新记录时展开右上角通知面板（一次性提示）。
  if (!autoNoticeOpened && unseenAutoUpdates.value.length) {
    autoNoticeOpened = true;
    notificationsOpen.value = true;
  }
}

async function openNotification(notification: { to?: string; seenIds?: string[] }) {
  notificationsOpen.value = false;
  if (notification.seenIds?.length) {
    try {
      await markUpdatesSeen(notification.seenIds, authState.csrfToken);
    } catch {
      // 标记失败时保留提示，下次登录后再显示。
    }
    const seen = new Set(notification.seenIds);
    unseenAutoUpdates.value = unseenAutoUpdates.value.filter((item) => !seen.has(item.id));
  }
  if (notification.to) void router.push(notification.to);
}

const notifications = computed(() => {
  const items: {
    id: string;
    title: string;
    detail: string;
    tone: "warning" | "danger" | "info";
    to?: string;
    seenIds?: string[];
  }[] = [];
  if (unseenAutoUpdates.value.length) {
    const latest = unseenAutoUpdates.value[0];
    const failed = latest.result !== "succeeded";
    items.push({
      id: "auto-update-result",
      title: failed ? `自动更新到 ${latest.to} 失败` : `面板已自动更新到 ${latest.to}`,
      detail: latest.error || "点击查看「软件更新」并标记为已查看。",
      tone: failed ? "danger" : "info",
      to: "/settings?section=updates",
      seenIds: unseenAutoUpdates.value.map((item) => item.id),
    });
  }
  if (panelUpdate.value?.available && panelUpdate.value.latest) {
    items.push({
      id: "panel-update",
      title: `1NAS-TOOLS ${panelUpdate.value.latest.version} 可用`,
      detail: `当前 ${panelUpdate.value.currentVersion}，前往「设置 › 软件更新」查看。`,
      tone: "info",
      to: "/settings?section=updates",
    });
  }
  if (appUpdates.value.length) {
    const names = appUpdates.value.slice(0, 3).map((item) => item.name).join("、");
    items.push({
      id: "app-updates",
      title: `${appUpdates.value.length} 个应用可以更新`,
      detail: `${names}${appUpdates.value.length > 3 ? " 等" : ""}，在「我的应用」查看变更。`,
      tone: "info",
      to: "/apps",
    });
  }
  for (const warning of hostState.host?.warnings ?? []) {
    items.push({ id: `w-${warning.code}`, title: "主机能力降级", detail: warning.message, tone: "warning" });
  }
  return items;
});

const userOptions = computed(() => [
  { label: `${authState.user?.username ?? "admin"} · 管理员`, key: "profile", disabled: true },
  { type: "divider", key: "d1" },
  { label: "退出登录", key: "logout", icon: () => h(LogOut, { size: 15 }) },
]);

async function handleUserCommand(key: string) {
  if (key !== "logout") return;
  try {
    await logout();
  } catch (error) {
    message.warning(error instanceof Error ? error.message : "退出登录失败");
  } finally {
    resetHostState();
    await router.replace({ path: "/login" });
  }
}

/** 与系统分钟边界对齐，让菜单栏时钟与 macOS 一样在整分时跳变。 */
function scheduleClock() {
  const delay = 60_000 - (Date.now() % 60_000) + 20;
  clockTimer = setTimeout(() => {
    now.value = new Date();
    scheduleClock();
  }, delay);
}

/** macOS 标准快捷键：⌘,（或 Ctrl+,）打开系统设置（settings.md › Desktop）。 */
function onGlobalKeydown(event: KeyboardEvent) {
  if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey || event.key !== ",") return;
  const target = event.target as HTMLElement | null;
  if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable)) return;
  event.preventDefault();
  if (route.path !== "/settings") void router.push("/settings");
}

onMounted(() => {
  scheduleClock();
  window.addEventListener("keydown", onGlobalKeydown);
  void refreshHostData();
  void loadPanelUpdate();
  void loadAutoUpdateNotices();
  metricsTimer = setInterval(() => {
    if (typeof document !== "undefined" && document.hidden) return;
    void refreshHostMetrics();
  }, 5_000);
  refreshTimer = setInterval(() => {
    if (typeof document !== "undefined" && document.hidden) return;
    void refreshHostData();
  }, 30_000);
  updateTimer = setInterval(() => {
    void loadPanelUpdate();
    void loadAutoUpdateNotices();
  }, 30 * 60_000);
});

onBeforeUnmount(() => {
  window.removeEventListener("keydown", onGlobalKeydown);
  if (clockTimer) clearTimeout(clockTimer);
  if (metricsTimer) clearInterval(metricsTimer);
  if (refreshTimer) clearInterval(refreshTimer);
  if (updateTimer) clearInterval(updateTimer);
});
</script>

<template>
  <div class="casa-shell" :class="{ 'casa-shell--windowed': isWindowed, 'casa-shell--desktop': !isWindowed }">
    <header class="casa-topbar">
      <div class="topbar-left">
        <RouterLink to="/" class="casa-brand" :aria-label="isWindowed ? '返回桌面' : '1NAS-TOOLS 桌面'">
          <BrandMark />
          <span v-if="!isWindowed" class="casa-brand__copy">
            <span class="casa-brand__name">1NAS-TOOLS</span>
          </span>
        </RouterLink>
        <!-- 应用窗口打开时，像 macOS 一样在品牌符号后用粗体显示前台应用名 -->
        <span v-if="isWindowed" class="topbar-page-title">{{ pageTitle }}</span>
        <span v-else class="topbar-mobile-title">{{ pageTitle }}</span>
      </div>

      <div class="topbar-right">
        <ThemeSwitcher v-if="VISIBLE_THEME_MODES.length > 1" />
        <NPopover v-model:show="notificationsOpen" trigger="click" placement="bottom-end" :show-arrow="false" :style="{ padding: '0' }">
          <template #trigger>
            <button class="topbar-icon" type="button" aria-label="系统通知">
              <Bell :size="15" :stroke-width="2" />
              <span v-if="notifications.length" class="topbar-icon__dot" />
            </button>
          </template>
          <div class="notification-panel">
            <div class="notification-panel__head">
              <strong>系统通知</strong>
              <span>{{ notifications.length ? `${notifications.length} 项需要关注` : "没有需要关注的问题" }}</span>
            </div>
            <div v-if="notifications.length" class="notification-list">
              <component
                :is="notification.to ? 'button' : 'div'"
                v-for="notification in notifications"
                :key="notification.id"
                class="notification-item"
                :class="{ 'notification-item--static': !notification.to }"
                :type="notification.to ? 'button' : undefined"
                @click="openNotification(notification)"
              >
                <span class="notification-dot" :class="`notification-dot--${notification.tone}`" />
                <span class="notification-copy">
                  <strong>{{ notification.title }}</strong>
                  <span>{{ notification.detail }}</span>
                </span>
              </component>
            </div>
            <button class="notification-more" type="button" :disabled="hostState.loading" @click="refreshHostData">
              <RefreshCw :size="13" />
              {{ hostState.loading ? "正在刷新主机状态…" : "刷新主机状态" }}
            </button>
          </div>
        </NPopover>

        <NDropdown :options="userOptions" trigger="click" @select="handleUserCommand">
          <button class="topbar-avatar" type="button" aria-label="用户菜单">
            <span>{{ (authState.user?.username ?? "A").slice(0, 1).toUpperCase() }}</span>
          </button>
        </NDropdown>
        <!-- macOS 菜单栏时钟：日期 + 时间，位于最右侧 -->
        <span class="topbar-clock" :title="now.toLocaleString('zh-CN', { hour12: false })">
          <span class="topbar-clock__date">{{ dateText }}</span>
          <span class="topbar-clock__time">{{ timeText }}</span>
        </span>
      </div>
    </header>

    <main
      class="casa-main"
      :class="{ 'casa-main--windowed': isWindowed, 'casa-main--zoomed': isWindowed && windowZoomed }"
    >
      <RouterView v-slot="{ Component }">
        <Transition :name="routeTransition" mode="out-in">
          <component :is="Component" :key="route.name" />
        </Transition>
      </RouterView>
    </main>
  </div>
</template>
