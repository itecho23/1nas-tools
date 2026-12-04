<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { useMessage } from "naive-ui";
import {
  Activity,
  ArrowRight,
  Briefcase,
  ChevronsUpDown,
  Download,
  Film,
  Globe,
  Grid2X2,
  HardDrive,
  House,
  Info,
  LayoutGrid,
  List,
  LoaderCircle,
  Package,
  Plus,
  Search,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Workflow,
  Wrench,
  X,
} from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import CustomAppModal from "@/components/CustomAppModal.vue";
import DeployWizard from "@/components/DeployWizard.vue";
import WindowControls from "@/components/WindowControls.vue";
import { apiErrorMessage, type CatalogApp } from "@/api/client";
import { authState } from "@/stores/auth";
import { catalogState, refreshCatalog, refreshCatalogCategories } from "@/stores/catalog";
import { hostState, refreshInstances } from "@/stores/host";

/**
 * App Store（macOS App Store）：只陈列内置 Docker 应用商店（25 个）。
 * 侧栏 = 搜索 / 探索 / 类别 / 管理；内容区 = 大标题 + 精选编辑卡（仅探索）+ App Store 排行行。
 * 用户新增的自定义 Docker 应用会「直接部署到系统」，作为实例出现在桌面与
 * 「启动台」，不进入本列表；这里只保留新增入口与部署完成后的提示。
 */
const route = useRoute();
const router = useRouter();
const message = useMessage();

const category = ref("all");
const statusFilter = ref("all");
const keyword = ref("");
const viewMode = ref<"grid" | "list">("grid");
const loading = ref(false);
const loadError = ref("");

const modalOpen = ref(false);

const deployOpen = ref(false);
const deployApp = ref<CatalogApp | null>(null);
const scrolled = ref(false);
/** 大标题整个滚到工具栏下方之后，工具栏里的小标题才淡入（与 macOS App Store 一致）。 */
const titleTucked = ref(false);
const canvas = ref<HTMLElement | null>(null);
const heroTitle = ref<HTMLElement | null>(null);
/** 最近一次自定义部署：用于「已部署到系统」可返回的提示。 */
const lastDeploy = ref<{ name: string; instanceId: string; status: string } | null>(null);

/**
 * 画布滚动：超过 4px 时工具栏出现材质与发丝分隔（与 macOS 窗口工具栏一致）；
 * 大标题滚出画布顶部后，工具栏小标题淡入。画布是定位容器，offsetTop 以画布为基准。
 */
function onScroll(event: Event) {
  const target = event.target as HTMLElement;
  const next = target.scrollTop > 4;
  if (next !== scrolled.value) scrolled.value = next;
  const title = heroTitle.value;
  const tucked = title ? target.scrollTop > title.offsetTop + title.offsetHeight - 6 : next;
  if (tucked !== titleTucked.value) titleTucked.value = tucked;
}

/** 分类中文映射：覆盖后端允许的全部 10 个分类。 */
const categoryLabels: Record<string, string> = {
  all: "全部分类",
  media: "影音",
  downloads: "下载",
  network: "网络",
  storage: "存储",
  productivity: "效率",
  monitoring: "监控",
  automation: "自动化",
  home: "家庭",
  security: "安全",
  tools: "工具",
};

const categoryOrder = Object.keys(categoryLabels).filter((key) => key !== "all");

/** 侧栏类别的 16px 线性图标（访达家族）；后端新增的未知分类使用 Package。 */
const categoryIcons: Record<string, typeof Film> = {
  media: Film,
  downloads: Download,
  network: Globe,
  storage: HardDrive,
  productivity: Briefcase,
  monitoring: Activity,
  automation: Workflow,
  home: House,
  security: Shield,
  tools: Wrench,
};

const statusLabels: Record<string, string> = {
  compatible: "可部署",
  compatible_with_warnings: "有警告",
  incompatible: "不兼容",
};

const featuredApps = computed(() => {
  const preferred = ["moviepilot", "jellyfin", "home-assistant"];
  const picked = preferred
    .map((id) => catalogState.apps.find((item) => item.id === id))
    .filter((item): item is CatalogApp => Boolean(item));
  return (picked.length ? picked : catalogState.apps.slice(0, 3)).slice(0, 3);
});

const filteredApps = computed(() => {
  const needle = keyword.value.trim().toLowerCase();
  if (!needle) return catalogState.apps;
  return catalogState.apps.filter((app) =>
    `${app.name} ${app.id} ${app.category} ${categoryLabels[app.category] ?? ""} ${app.description} ${(app.tags ?? []).join(" ")}`
      .toLowerCase()
      .includes(needle),
  );
});

/**
 * 侧栏「类别」：来自 GET /catalog/categories 的完整列表与数量（onMounted 里 refreshCatalogCategories）。
 * 不能从 catalogState.apps 推导——那是按类别 / 状态在服务端筛选后的结果，选中一个类别后只剩它自己。
 * 接口不可用时回退到本地 categoryOrder / categoryLabels，此时不显示数量。
 */
const sidebarCategories = computed(() => {
  const source: { id: string; count: number | null }[] = catalogState.categories.length
    ? catalogState.categories.map((item) => ({ id: item.id, count: item.count }))
    : categoryOrder.map((id) => ({ id, count: null }));
  return source.map((item) => ({ ...item, label: categoryLabel(item.id), icon: categoryIcons[item.id] ?? Package }));
});

const trimmedKeyword = computed(() => keyword.value.trim());

/** 探索：未选类别、未搜索；只有这个视图出现精选编辑卡与「全部 App」分组标题。 */
const isExplore = computed(() => category.value === "all" && !trimmedKeyword.value);

/** 大标题（工具栏小标题同文）：探索 / 类别名 / “关键词”的结果。 */
const viewTitle = computed(() => {
  if (trimmedKeyword.value) return `“${trimmedKeyword.value}”的结果`;
  return category.value === "all" ? "探索" : categoryLabel(category.value);
});

/** 副标题：如实列出范围、数量与状态筛选；探索视图与首次读取时不显示。 */
const viewSubtitle = computed(() => {
  if (isExplore.value || (loading.value && !catalogState.apps.length)) return "";
  const parts: string[] = [];
  if (trimmedKeyword.value && category.value !== "all") parts.push(categoryLabel(category.value));
  parts.push(`${filteredApps.value.length} 个应用`);
  if (statusFilter.value !== "all") parts.push(statusLabels[statusFilter.value] ?? statusFilter.value);
  return parts.join(" · ");
});

/** 探索视图的列表分组标题：带状态筛选时标出筛选条件，避免把筛选结果称作「全部」。 */
const listHeading = computed(() =>
  statusFilter.value === "all" ? "全部 App" : `${statusLabels[statusFilter.value] ?? statusFilter.value}的 App`,
);

function categoryLabel(value: string): string {
  return categoryLabels[value] ?? catalogState.categories.find((item) => item.id === value)?.name ?? value;
}

function installedInstance(appId: string) {
  return hostState.instances.find((instance) => instance.appId === appId);
}

function appStatusLabel(app: CatalogApp): string {
  if (installedInstance(app.id)) return "已安装";
  return statusLabels[app.compatibility.status] ?? app.compatibility.status;
}

function appStatusClass(app: CatalogApp): string {
  if (installedInstance(app.id)) return "is-installed";
  if (app.compatibility.status === "compatible") return "is-good";
  if (app.compatibility.status === "compatible_with_warnings") return "is-warn";
  return "is-bad";
}

/**
 * App Store 胶囊按钮文案：已安装 → 打开；不兼容 → 不兼容（仍打开向导，Step 1 说明原因）；
 * 可部署 / 有警告 → 获取（有警告的行在胶囊下方另有橙色说明）。
 */
function capsuleLabel(app: CatalogApp): string {
  const tone = appStatusClass(app);
  if (tone === "is-installed") return "打开";
  if (tone === "is-bad") return "不兼容";
  return "获取";
}

function formatAppVersion(version: string): string {
  const v = version.trim();
  if (!v) return "";
  return /^v/i.test(v) ? v : `v${v}`;
}

/** 精选卡底部副信息：避免重复展示顶部已出现的应用名与分类，改为版本与部署状态。 */
function featuredSubline(app: CatalogApp): string {
  if (installedInstance(app.id)) return "已安装";
  if (app.compatibility.status === "compatible_with_warnings") return "部署前需确认提示";
  if (app.compatibility.status === "incompatible") return "当前环境不兼容";
  return "一键部署";
}

function isCustomInstance(item: { source?: string; custom?: unknown } | undefined | null): boolean {
  return item?.source === "custom" || Boolean(item?.custom);
}

/** 内置应用里已安装过的自定义实例数量（卡片上标注，便于区分同名服务）。 */
function customInstancesFor(appId: string) {
  return hostState.instances.filter((instance) => instance.appId === appId && isCustomInstance(instance));
}

/** 内置应用目录诊断文案：仅在目录不可用 / 为空时出现。 */
const catalogProblem = computed(() => {
  if (catalogState.unavailable) return catalogState.unavailable;
  if (catalogState.diagnostics?.error) return catalogState.diagnostics.error;
  // count === 0 means the unfiltered listing returned no apps at all.
  if (catalogState.count === 0 && !loading.value) return "内置应用目录为空：未找到 catalog/apps";
  return "";
});
const searchedPaths = computed(() => (catalogState.diagnostics?.searchPaths ?? []).join("、"));

async function loadApps() {
  loading.value = true;
  loadError.value = "";
  try {
    await Promise.all([
      refreshCatalog({
        category: category.value === "all" ? undefined : category.value,
        status: statusFilter.value === "all" ? undefined : statusFilter.value,
      }),
      refreshInstances(),
    ]);
  } catch (error) {
    loadError.value = apiErrorMessage(error);
  } finally {
    loading.value = false;
  }
}

watch([category, statusFilter], () => void loadApps());

/** 侧栏条目 / 手机范围胶囊：切换类别（上面的 watch 按服务端筛选重新读取），画布回到顶部露出新的大标题。 */
function selectCategory(id: string) {
  category.value = id;
  canvas.value?.scrollTo({ top: 0 });
}

function goApps() {
  void router.push("/apps");
}

/**
 * App Store 的统一左键入口：排行行、行内胶囊与精选卡片都走这里。
 * 已安装 → 跳到「启动台」并聚焦实例；未安装（含警告 / 不兼容）→ 直接打开居中 DeployWizard。
 * 兼容性与风险提示在向导 Step 1 中完整呈现，不再弹右侧侧边栏。
 */
function openApp(app: CatalogApp) {
  const instance = installedInstance(app.id);
  if (instance) {
    void router.push({ path: "/apps", query: { focus: instance.id } });
    return;
  }
  deployApp.value = app;
  deployOpen.value = true;
}

function openCreate() {
  modalOpen.value = true;
}

/** 自定义应用部署任务结束：刷新系统实例并提示结果。 */
async function handleCustomDeployed(payload: { status: string; instanceId: string; task: { targetId?: string } | null }) {
  await refreshInstances().catch(() => undefined);
  const instance = hostState.instances.find((item) => item.id === payload.instanceId);
  lastDeploy.value = {
    name: instance?.name ?? "自定义应用",
    instanceId: payload.instanceId,
    status: payload.status,
  };
  if (payload.status === "succeeded") {
    message.success(`「${lastDeploy.value.name}」已部署到系统，可在桌面与「启动台」中使用`, { duration: 6000 });
  }
}

function openLastDeploy() {
  if (!lastDeploy.value) return;
  const target = lastDeploy.value.instanceId;
  void router.push({ path: "/apps", query: target ? { focus: target } : undefined });
}

async function handleDeployed() {
  await refreshInstances().catch(() => undefined);
  await loadApps().catch(() => undefined);
}

/** 向导 Step 1 的「查看实例」：关闭弹窗后跳到「启动台」。 */
function openInstances() {
  deployOpen.value = false;
  void router.push("/apps");
}

function appById(id: string): CatalogApp | undefined {
  return catalogState.apps.find((item) => item.id === id);
}

/** ?app=<id> 与 ?deploy=<id> 统一打开对应的 DeployWizard 弹窗。 */
function openFromQuery() {
  const appId =
    (typeof route.query.app === "string" && route.query.app) ||
    (typeof route.query.deploy === "string" && route.query.deploy) ||
    "";
  if (!appId) return;
  const app = appById(appId);
  if (app) openApp(app);
}

onMounted(async () => {
  await Promise.all([loadApps(), refreshCatalogCategories()]);
  openFromQuery();
  if (route.query.new === "1") openCreate();
});

// 同一页面内再次点击「打开 App Store ?app=xxx」时，路由复用不会重新挂载。
watch(
  () => [route.query.app, route.query.deploy],
  () => openFromQuery(),
);

</script>

<template>
  <div class="ac-page">
    <h1 class="sr-only">App Store</h1>
    <div class="ac-panel window-split">
      <!-- 手机上的 iOS 导航栏「‹ 桌面 | App Store | +」（≥900px 隐藏，交通灯与工具栏取代整行标题栏） -->
      <header class="ac-header">
        <WindowControls variant="back" />
        <div class="ac-title">App Store</div>
        <button class="ac-header__add" type="button" aria-label="新增自定义应用" title="新增自定义应用" @click="openCreate">
          <Plus :size="22" :stroke-width="2.2" aria-hidden="true" />
        </button>
      </header>

      <!-- 左侧：App Store 侧栏——交通灯 + 搜索 + 探索 / 类别 + 管理 + 签名页脚 -->
      <aside class="ac-sidebar window-sidebar window-sidebar--finder" aria-label="App Store 导航">
        <div class="window-sidebar__top">
          <WindowControls />
        </div>

        <div class="window-sidebar__body">
          <label class="window-search ac-search">
            <Search :size="13" class="window-search__icon" aria-hidden="true" />
            <input
              v-model="keyword"
              class="window-search__input"
              type="search"
              placeholder="搜索应用"
              aria-label="搜索应用"
              enterkeyhint="search"
            />
            <button v-if="keyword" class="window-search__clear" type="button" aria-label="清空搜索" @click.prevent="keyword = ''">
              <X :size="10" :stroke-width="3" />
            </button>
          </label>

          <!-- 探索与类别同属一个 tablist：手机上合并成一行横向滚动的范围胶囊；「类别」标题只是视觉分组 -->
          <div class="window-sidebar__section">
            <div class="window-sidebar__list ac-scopes" role="tablist" aria-label="浏览应用">
              <button
                class="set-nav__item"
                :class="{ 'is-active': category === 'all' }"
                type="button"
                role="tab"
                :aria-selected="category === 'all'"
                @click="selectCategory('all')"
              >
                <Sparkles :size="16" :stroke-width="1.8" class="window-sidebar__glyph" aria-hidden="true" />
                <span class="set-nav__label">探索</span>
              </button>
              <div class="window-sidebar__heading" aria-hidden="true">类别</div>
              <button
                v-for="item in sidebarCategories"
                :key="item.id"
                class="set-nav__item"
                :class="{ 'is-active': category === item.id }"
                type="button"
                role="tab"
                :aria-selected="category === item.id"
                @click="selectCategory(item.id)"
              >
                <component :is="item.icon" :size="16" :stroke-width="1.8" class="window-sidebar__glyph" aria-hidden="true" />
                <span class="set-nav__label">{{ item.label }}</span>
                <span v-if="item.count !== null" class="set-nav__count">{{ item.count }}</span>
              </button>
            </div>
          </div>

          <div class="window-sidebar__section window-sidebar__section--links">
            <div class="window-sidebar__heading">前往</div>
            <div class="window-sidebar__list">
              <button class="set-nav__item" type="button" title="前往启动台" @click="goApps">
                <LayoutGrid :size="16" :stroke-width="1.8" class="window-sidebar__glyph" aria-hidden="true" />
                <span class="set-nav__label">启动台</span>
                <span v-if="hostState.instancesStatus === 'ready'" class="set-nav__count">{{ hostState.instances.length }}</span>
              </button>
            </div>
          </div>
        </div>
      </aside>

      <!-- 右侧：52px 统一工具栏 + 商店画布 -->
      <main class="ac-main window-pane">
        <header class="window-toolbar ac-toolbar" :class="{ 'is-scrolled': scrolled }">
          <div class="window-toolbar__lead">
            <!-- 读屏只读画布里的 h2 大标题，这里是滚动后淡入的视觉副本 -->
            <span class="window-toolbar__title ac-toolbar__title" :class="{ 'is-visible': titleTucked }" aria-hidden="true">
              {{ viewTitle }}
            </span>
          </div>
          <div class="window-toolbar__actions">
            <!-- macOS 弹出按钮：保留原生 <select>（键盘、读屏与系统菜单），只换外观 -->
            <div class="ac-popup" :class="{ 'is-filtered': statusFilter !== 'all' }">
              <select v-model="statusFilter" class="ac-popup__select" aria-label="兼容性筛选">
                <option value="all">全部状态</option>
                <option value="compatible">可部署</option>
                <option value="compatible_with_warnings">有警告</option>
                <option value="incompatible">不兼容</option>
              </select>
              <ChevronsUpDown :size="12" :stroke-width="2.2" class="ac-popup__glyph" aria-hidden="true" />
            </div>
            <div class="fm-seg" role="group" aria-label="视图切换">
              <span class="fm-seg__thumb" :class="viewMode === 'list' ? 'is-list' : ''" aria-hidden="true" />
              <button
                class="fm-seg__btn"
                :class="{ 'is-active': viewMode === 'grid' }"
                type="button"
                aria-label="网格视图"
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
                :aria-pressed="viewMode === 'list'"
                @click="viewMode = 'list'"
              >
                <List :size="14" />
              </button>
            </div>
            <button class="set-btn set-btn--primary ac-toolbar__create" type="button" aria-label="新增自定义应用" @click="openCreate">
              <Plus :size="14" :stroke-width="2.4" aria-hidden="true" />
              自定义应用
            </button>
          </div>
        </header>

        <div ref="canvas" class="ac-scroll" @scroll.passive="onScroll">
          <header class="ac-hero">
            <h2 ref="heroTitle" class="ac-hero__title">{{ viewTitle }}</h2>
            <p v-if="viewSubtitle" class="ac-hero__subtitle">{{ viewSubtitle }}</p>
          </header>

          <!-- 行内通知：彩色前导符号 + 标题 / 说明 + 尾部灰色按钮 -->
          <div v-if="loadError" class="ac-alert" role="alert">
            <ShieldAlert :size="16" class="ac-alert__glyph" aria-hidden="true" />
            <div class="ac-alert__copy">
              <strong>无法读取应用目录</strong>
              <p>{{ loadError }}</p>
            </div>
            <button class="set-btn set-btn--ghost" type="button" @click="loadApps">重试</button>
          </div>

          <div v-if="catalogProblem" class="ac-alert ac-alert--catalog" role="alert">
            <Info :size="16" class="ac-alert__glyph" aria-hidden="true" />
            <div class="ac-alert__copy">
              <strong>内置应用目录不可用</strong>
              <p>{{ catalogProblem }}</p>
              <p v-if="searchedPaths" class="ac-alert__hint">已尝试路径：{{ searchedPaths }}</p>
              <p class="ac-alert__hint">
                请确认面板镜像内包含 <code>/app/catalog/apps</code>，或通过环境变量
                <code>PANEL_CATALOG_DIR</code> 指向随镜像发布的 catalog 目录后重启面板。
              </p>
            </div>
            <button class="set-btn set-btn--ghost" type="button" @click="loadApps">重试</button>
          </div>

          <div
            v-if="lastDeploy"
            class="ac-alert ac-deploy-banner"
            :class="lastDeploy.status === 'succeeded' ? 'is-success' : 'is-warning'"
            role="status"
          >
            <ShieldCheck v-if="lastDeploy.status === 'succeeded'" :size="16" class="ac-alert__glyph" aria-hidden="true" />
            <ShieldAlert v-else :size="16" class="ac-alert__glyph" aria-hidden="true" />
            <div class="ac-alert__copy">
              <strong v-if="lastDeploy.status === 'succeeded'">「{{ lastDeploy.name }}」已部署到系统</strong>
              <strong v-else>「{{ lastDeploy.name }}」部署未完成</strong>
              <p v-if="lastDeploy.status === 'succeeded'">打开「启动台」查看 Web 入口、启停与卸载。</p>
              <p v-else>可在「启动台」查看任务日志后重试。</p>
            </div>
            <button class="set-btn set-btn--ghost" type="button" @click="openLastDeploy">
              查看启动台 <ArrowRight :size="13" aria-hidden="true" />
            </button>
            <button class="ac-alert__dismiss" type="button" aria-label="关闭提示" @click="lastDeploy = null">
              <X :size="13" :stroke-width="2.4" />
            </button>
          </div>

          <!-- 精选：编辑卡（只在探索视图）。底图是应用自己的图标放大 + 重度模糊，纯装饰 -->
          <section v-if="isExplore && featuredApps.length" class="ac-featured" aria-label="精选">
            <div class="ac-featured-grid">
              <button v-for="app in featuredApps" :key="app.id" class="ac-feature" type="button" @click="openApp(app)">
                <span class="ac-feature__art" aria-hidden="true">
                  <AppIcon :id="app.id" :size="280" alt="" />
                </span>
                <span class="ac-feature__copy">
                  <span class="ac-feature__eyebrow">精选 · {{ categoryLabel(app.category) }}</span>
                  <strong class="ac-feature__name">{{ app.name }}</strong>
                  <span class="ac-feature__desc">{{ app.description }}</span>
                </span>
                <span class="ac-feature__lockup">
                  <AppIcon :id="app.id" :size="40" alt="" aria-hidden="true" />
                  <span class="ac-feature__lockup-copy">
                    <strong>{{ formatAppVersion(app.version) || "内置应用" }}</strong>
                    <span>{{ featuredSubline(app) }}</span>
                  </span>
                  <span class="ac-install ac-install--on-art" :class="appStatusClass(app)">{{ capsuleLabel(app) }}</span>
                </span>
              </button>
            </div>
          </section>

          <div v-if="isExplore && filteredApps.length" class="ac-section-head">
            <h3>{{ listHeading }}</h3>
            <span>{{ filteredApps.length }} 个</span>
          </div>

          <div v-if="loading && !catalogState.apps.length" class="ac-empty" role="status">
            <LoaderCircle :size="22" class="ac-empty__glyph set-spin" aria-hidden="true" />
            <strong>正在读取应用目录…</strong>
          </div>
          <!-- App Store 排行行：整行与胶囊都调用 openApp -->
          <div
            v-else-if="filteredApps.length"
            :key="`${viewMode}-${category}-${statusFilter}`"
            class="ac-grid"
            :class="{ 'ac-grid--list': viewMode === 'list' }"
          >
            <div v-for="app in filteredApps" :key="app.id" class="ac-item" @click="openApp(app)">
              <span class="ac-item__icon"><AppIcon :id="app.id" :size="56" :alt="app.name" /></span>
              <div class="ac-item__main">
                <div class="ac-item__title">
                  <span class="ac-item__name">{{ app.name }}</span>
                  <span v-if="customInstancesFor(app.id).length" class="ac-badge">
                    自定义实例 {{ customInstancesFor(app.id).length }}
                  </span>
                </div>
                <div class="ac-item__desc">{{ app.description }}</div>
                <div class="ac-item__meta">{{ categoryLabel(app.category) }} · v{{ app.version }}</div>
              </div>
              <div class="ac-item__action">
                <button
                  class="ac-install"
                  :class="appStatusClass(app)"
                  type="button"
                  :aria-label="`${capsuleLabel(app)} ${app.name}`"
                  :title="appStatusLabel(app)"
                  @click.stop="openApp(app)"
                >
                  {{ capsuleLabel(app) }}
                </button>
                <span v-if="appStatusClass(app) === 'is-warn'" class="ac-item__warn">有警告</span>
              </div>
            </div>
          </div>
          <div v-else-if="!catalogProblem" :key="`empty-${keyword}`" class="ac-empty">
            <Search :size="30" :stroke-width="1.6" class="ac-empty__glyph" aria-hidden="true" />
            <strong>没有匹配的应用</strong>
            <span>换一个关键词或筛选条件</span>
          </div>
        </div>
      </main>
    </div>

    <CustomAppModal
      v-model:show="modalOpen"
      :defaults="{
        dataRoot: authState.dataRoot || undefined,
        puid: 1000,
        pgid: 1000,
        tz: 'Asia/Shanghai',
        hostIp: '127.0.0.1',
      }"
      @deployed="handleCustomDeployed"
    />

    <DeployWizard
      v-model:show="deployOpen"
      :app="deployApp"
      :custom-instance-count="deployApp ? customInstancesFor(deployApp.id).length : 0"
      @view-instances="openInstances"
      @deployed="handleDeployed"
    />
  </div>
</template>
