import { createRouter, createWebHistory } from "vue-router";
import { setPageTitle } from "./theme-mode";
import BackupsPage from "@/pages/BackupsPage.vue";
import DesktopLayout from "@/components/DesktopLayout.vue";
import DesktopPage from "@/pages/DesktopPage.vue";
import FilesPage from "@/pages/FilesPage.vue";
import InstancesPage from "@/pages/InstancesPage.vue";
import LoginPage from "@/pages/LoginPage.vue";
import SettingsPage from "@/pages/SettingsPage.vue";
import SetupWizard from "@/pages/SetupWizard.vue";
import StorePage from "@/pages/StorePage.vue";
import { authState, bootstrapAuth } from "@/stores/auth";

const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: "/setup",
      name: "setup",
      component: SetupWizard,
      meta: { title: "首次设置", public: true, shell: "boot" },
    },
    { path: "/login", name: "login", component: LoginPage, meta: { title: "登录", public: true, shell: "boot" } },
    {
      path: "/",
      name: "root",
      component: DesktopLayout,
      children: [
        { path: "", name: "desktop", component: DesktopPage, meta: { title: "桌面", auth: true } },
        {
          path: "store",
          name: "store",
          component: StorePage,
          meta: { title: "App Store", auth: true, windowed: true },
        },
        {
          path: "apps",
          name: "apps",
          component: InstancesPage,
          meta: { title: "启动台", auth: true, windowed: true },
        },
        {
          path: "files",
          name: "files",
          component: FilesPage,
          meta: { title: "访达", auth: true, windowed: true },
        },
        {
          path: "backups",
          name: "backups",
          component: BackupsPage,
          meta: { title: "备份", auth: true, windowed: true },
        },
        {
          path: "settings",
          name: "settings",
          component: SettingsPage,
          meta: { title: "设置", auth: true, windowed: true },
        },
      ],
    },
    { path: "/:pathMatch(.*)*", redirect: "/" },
  ],
  scrollBehavior(_to, _from, savedPosition) {
    return savedPosition ?? { top: 0 };
  },
});

router.beforeEach(async (to) => {
  await bootstrapAuth();
  const initialized = authState.initialized;

  if (to.name === "setup") {
    if (!initialized) return true;
    return authState.user ? { path: "/" } : { path: "/login" };
  }
  if (!initialized) return { path: "/setup" };
  if (to.name === "login") {
    return authState.user ? { path: "/" } : true;
  }
  const requiresAuth = to.matched.some((record) => record.meta.auth);
  if (requiresAuth && !authState.user) {
    const redirect = to.fullPath && to.fullPath !== "/" ? to.fullPath : undefined;
    return { path: "/login", query: redirect ? { redirect } : {} };
  }
  return true;
});

router.afterEach((to) => {
  const title = typeof to.meta.title === "string" ? to.meta.title : "1NAS-TOOLS";
  setPageTitle(title);
});

export default router;