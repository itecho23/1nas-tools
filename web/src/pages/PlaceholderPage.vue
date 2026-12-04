<script setup lang="ts">
import { computed } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NButton } from "naive-ui";
import { Check, X } from "lucide-vue-next";
import AppIcon from "@/components/AppIcon.vue";
import { API_BASE } from "@/api/client";
import { authState } from "@/stores/auth";

const route = useRoute();
const router = useRouter();

const title = computed(() => String(route.meta.title ?? "模块"));
const description = computed(() => String(route.meta.description ?? ""));
const icon = computed(() => String(route.meta.icon ?? "app-store"));
const planned = computed(() => (Array.isArray(route.meta.planned) ? (route.meta.planned as string[]) : []));
const isSettings = computed(() => route.name === "settings");
</script>

<template>
  <div class="casa-page placeholder-page">
    <section class="casa-window">
      <header class="window-head">
        <div class="window-head__copy">
          <span class="window-eyebrow">1NAS-TOOLS · 应用窗口</span>
          <h1 class="window-title">{{ title }}</h1>
          <p class="window-sub">{{ description }}</p>
        </div>
        <div class="window-actions">
          <NButton size="small" @click="router.push('/')">返回桌面</NButton>
          <button class="wizard-close" type="button" aria-label="关闭" @click="router.push('/')">
            <X :size="17" />
          </button>
        </div>
      </header>

      <div class="window-body placeholder-body">
        <div class="placeholder-icon"><AppIcon :id="icon" :size="84" :alt="title" /></div>
        <div class="placeholder-copy">
          <span class="status-pill status-pill--info">真实 API 已就绪 · 页面待接入</span>
          <h2>{{ title }}模块将在后续迭代接入</h2>
          <p>
            1NAS-TOOLS 的第一条真实链路已经打通：Setup → Login → Desktop。{{ title }}页面的数据模型与接口将按
            v1 功能方案逐步接入，当前不做任何假数据兜底。
          </p>

          <div v-if="isSettings" class="settings-account">
            <div><span>当前管理员</span><strong>{{ authState.user?.username ?? "—" }}</strong></div>
            <div><span>管理器版本</span><strong>v{{ authState.version || "—" }}</strong></div>
            <div><span>数据目录</span><strong>{{ authState.dataRoot || "由初始化时指定" }}</strong></div>
            <div><span>API Base</span><strong>{{ API_BASE }}</strong></div>
          </div>

          <div class="placeholder-planned">
            <div v-for="item in planned" :key="item" class="placeholder-plan-row">
              <span><Check :size="14" /></span>
              <strong>{{ item }}</strong>
              <em>规划中</em>
            </div>
          </div>
          <p class="placeholder-footnote">当前版本不会为未接入的模块展示虚构数据或虚构数量。</p>
        </div>
      </div>

      <footer class="window-foot">
        <span>1NAS-TOOLS v1.0 preview</span>
        <span>Setup → Login → Desktop 真实链路已接通</span>
      </footer>
    </section>
  </div>
</template>
