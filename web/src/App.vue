<script setup lang="ts">
import { computed } from "vue";
import { useRoute } from "vue-router";
import { NConfigProvider, NMessageProvider, darkTheme, lightTheme } from "naive-ui";
import { themeResolved } from "@/theme-mode";
import { blackThemeOverrides, whiteThemeOverrides } from "@/theme";

const naiveTheme = computed(() => (themeResolved.value === "black" ? darkTheme : lightTheme));
const themeOverrides = computed(() => (themeResolved.value === "black" ? blackThemeOverrides : whiteThemeOverrides));

/** 跨壳层跳转（登录 / 首次设置 ↔ 桌面）与壳层内部的路由切换使用不同的过渡。 */
const route = useRoute();
const transitionName = computed(() => (route.meta.shell === "boot" ? "auth-view" : "route-view"));
</script>

<template>
  <NConfigProvider :theme="naiveTheme" :theme-overrides="themeOverrides">
    <NMessageProvider placement="top">
      <RouterView v-slot="{ Component, route: current }">
        <Transition :name="transitionName" mode="out-in">
          <component :is="Component" :key="current.matched[0]?.name === 'root' ? 'shell' : current.name" />
        </Transition>
      </RouterView>
    </NMessageProvider>
  </NConfigProvider>
</template>
