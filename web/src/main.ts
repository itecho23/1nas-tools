import { createApp } from "vue";
import App from "./App.vue";
import router from "./router";
import { initTheme } from "./theme-mode";
import "./styles/theme.css";
import "./styles/base.css";
import "./styles/shell.css";
import "./styles/components.css";
import "./styles/pages.css";
import "./styles/responsive.css";
import "./styles/app.css";
import "./styles/store-apps.css";
import "./styles/settings-files.css";
import "./styles/motion.css";
import "./styles/window.css";
import "./styles/store.css";
import "./styles/home.css";

initTheme();

function dismissBootSplash() {
  const splash = document.getElementById("boot-splash");
  if (!splash || splash.classList.contains("is-leaving")) return;
  const remove = () => splash.remove();
  // 等一帧让目标页面完成首帧绘制，再柔和淡出启动层，避免露底闪烁。
  requestAnimationFrame(() => {
    splash.classList.add("is-leaving");
    splash.addEventListener("transitionend", remove, { once: true });
    window.setTimeout(remove, 480);
  });
}

const app = createApp(App).use(router);
app.mount("#app");

void router.isReady().finally(dismissBootSplash);
// 极端网络异常时的兜底移除，避免启动层永久遮挡。
window.setTimeout(dismissBootSplash, 6000);
