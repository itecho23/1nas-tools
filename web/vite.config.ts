import { fileURLToPath, URL } from "node:url";
import vue from "@vitejs/plugin-vue";
import { defineConfig } from "vite";

const panelTarget = process.env.VITE_PANEL_PROXY || "http://127.0.0.1:19081";

export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  server: {
    host: "127.0.0.1",
    port: 3055,
    proxy: {
      "/api": {
        target: panelTarget,
        changeOrigin: true,
      },
    },
  },
  preview: {
    host: "127.0.0.1",
    port: 3055,
    proxy: {
      "/api": {
        target: panelTarget,
        changeOrigin: true,
      },
    },
  },
});
