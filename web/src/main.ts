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

createApp(App).use(router).mount("#app");
