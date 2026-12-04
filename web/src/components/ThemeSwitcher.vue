<script setup lang="ts">
import { computed, h } from "vue";
import { NDropdown } from "naive-ui";
import { Monitor, Moon, Sun } from "lucide-vue-next";
import { THEME_LABELS, VISIBLE_THEME_MODES, setThemeMode, themeMode, type ThemeMode } from "@/theme-mode";

const iconMap = { black: Moon, white: Sun, system: Monitor } as const;
const activeIcon = computed(() => (themeMode.value === "system" ? Monitor : themeMode.value === "black" ? Moon : Sun));

const options = computed(() =>
  VISIBLE_THEME_MODES.map((key) => ({
    key,
    label: `${THEME_LABELS[key]}${themeMode.value === key ? " · 当前" : ""}`,
    icon: () => h(iconMap[key], { size: 15 }),
  })),
);

function handleSelect(key: string) {
  setThemeMode(key as ThemeMode);
}
</script>

<template>
  <NDropdown :options="options" trigger="click" placement="bottom-end" @select="handleSelect">
    <button
      class="topbar-icon theme-switcher"
      type="button"
      :aria-label="`切换主题（当前：${THEME_LABELS[themeMode]}）`"
      :title="`主题：${THEME_LABELS[themeMode]}`"
    >
      <component :is="activeIcon" :size="17" />
      <span class="theme-switcher__sr">{{ THEME_LABELS[themeMode] }}</span>
    </button>
  </NDropdown>
</template>

<style scoped>
.theme-switcher__sr {
  position: absolute;
  overflow: hidden;
  width: 1px;
  height: 1px;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}
</style>
