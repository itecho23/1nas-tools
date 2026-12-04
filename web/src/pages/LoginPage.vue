<script setup lang="ts">
import { computed, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NButton, NInput } from "naive-ui";
import { ArrowRight, Eye, EyeOff, LockKeyhole, UserRound } from "lucide-vue-next";
import { apiErrorMessage } from "@/api/client";
import { authState, login } from "@/stores/auth";
import BrandMark from "@/components/BrandMark.vue";

const route = useRoute();
const router = useRouter();

const form = reactive({
  username: typeof route.query.username === "string" ? route.query.username : "admin",
  password: "",
});
const error = ref("");
const showPassword = ref(false);
const submitting = ref(false);

const versionLabel = computed(() => (authState.version ? `管理器 v${authState.version}` : "本机管理器"));

async function submit() {
  error.value = "";
  if (!form.username.trim() || !form.password) {
    error.value = "请输入用户名和密码";
    return;
  }
  submitting.value = true;
  try {
    await login(form.username.trim(), form.password);
    const redirect = typeof route.query.redirect === "string" && route.query.redirect.startsWith("/") ? route.query.redirect : "/";
    await router.replace(redirect);
  } catch (err) {
    error.value = apiErrorMessage(err);
  } finally {
    submitting.value = false;
  }
}
</script>

<template>
  <div class="login-screen">
    <header class="login-topbar">
      <div class="login-brand">
        <BrandMark />
        <span><strong>1NAS-TOOLS</strong></span>
      </div>
      <span class="login-topbar__meta">{{ versionLabel }}</span>
    </header>

    <main class="login-main">
      <section class="login-card glass-card">
        <div class="login-symbol"><LockKeyhole :size="24" /></div>
        <h1>登录到 1NAS-TOOLS</h1>
        <p class="login-lead">使用本机管理员账户进入个人云桌面。会话保存在 HttpOnly Cookie 中。</p>
        <form class="login-form" @submit.prevent="submit">
          <label class="login-field">
            <span>管理员用户名</span>
            <NInput v-model:value="form.username" placeholder="admin" autofocus>
              <template #prefix><UserRound :size="14" /></template>
            </NInput>
          </label>
          <label class="login-field">
            <span>密码</span>
            <div class="login-password">
              <NInput v-model:value="form.password" :type="showPassword ? 'text' : 'password'" placeholder="输入管理员密码" @keyup.enter="submit">
                <template #prefix><LockKeyhole :size="14" /></template>
              </NInput>
              <button type="button" class="login-eye" :aria-label="showPassword ? '隐藏密码' : '显示密码'" @click="showPassword = !showPassword">
                <EyeOff v-if="showPassword" :size="15" />
                <Eye v-else :size="15" />
              </button>
            </div>
          </label>
          <p v-if="error" class="login-error">{{ error }}</p>
          <NButton type="primary" size="large" block attr-type="submit" :loading="submitting">
            登录 <template #icon><ArrowRight :size="16" /></template>
          </NButton>
        </form>
        <p class="login-note">还没有初始化？<RouterLink to="/setup">返回首次设置</RouterLink></p>
      </section>
    </main>

    <footer class="login-footer">
      <span>1NAS-TOOLS · 本地优先</span>
      <span>{{ versionLabel }}</span>
    </footer>
  </div>
</template>

<style scoped>
.login-screen {
  min-height: 100vh;
  color: var(--on-glass);
  background: var(--desktop-backdrop);
}
.login-topbar { display: flex; height: 48px; align-items: center; justify-content: space-between; padding: 0 20px; background: var(--topbar); color: var(--topbar-text); }
.login-brand { display: flex; align-items: center; gap: 9px; }
.login-brand > span:last-child { display: flex; flex-direction: column; }
.login-brand strong { font-size: 14px; font-weight: 700; }
.login-brand small { color: var(--topbar-muted); font-family: var(--font-mono); font-size: 9px; letter-spacing: 0.1em; }
.login-topbar__meta { color: var(--topbar-muted); font-size: 11px; }
.login-main { display: grid; min-height: calc(100vh - 88px); place-items: center; padding: 32px 20px; }
.login-card { width: min(420px, 100%); border: 1px solid var(--glass-border); border-radius: 20px; background: var(--glass-strong); box-shadow: 0 32px 80px rgb(var(--shadow-rgb) / 0.4); padding: 30px 32px 26px; backdrop-filter: blur(28px) saturate(135%); -webkit-backdrop-filter: blur(28px) saturate(135%); }
.login-symbol { display: grid; width: 52px; height: 52px; margin-bottom: 15px; place-items: center; border-radius: 15px; background: rgb(var(--blue-rgb) / 0.24); color: var(--accent-text); }
h1 { margin: 0 0 7px; color: var(--on-glass); font-size: 25px; font-weight: 650; letter-spacing: -0.03em; }
.login-lead { margin: 0 0 20px; color: var(--on-glass-2); font-size: 12.5px; line-height: 1.65; }
.login-form { display: flex; flex-direction: column; gap: 14px; }
.login-field { display: flex; flex-direction: column; gap: 6px; color: var(--on-glass-2); font-size: 12px; }
.login-password { position: relative; }
.login-eye { position: absolute; top: 50%; right: 8px; display: grid; width: 28px; height: 28px; place-items: center; border: 0; border-radius: 6px; background: transparent; color: var(--on-glass-3); transform: translateY(-50%); cursor: pointer; }
.login-error { margin: 0; color: var(--danger-text); font-size: 11px; }
.login-note { margin: 16px 0 0; color: var(--on-glass-3); font-size: 11px; text-align: center; }
.login-note a { color: var(--accent-text); }
.login-footer { display: flex; justify-content: space-between; padding: 0 20px 14px; color: rgb(var(--overlay-rgb) / 0.5); font-size: 10px; }
@media (max-width: 640px) {
  .login-main { align-items: start; padding: 18px 12px 40px; }
  .login-card { border-radius: 16px; padding: 22px 20px; }
  .login-topbar__meta, .login-footer { display: none; }
}
</style>
