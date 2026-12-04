<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { NButton, NInput, type InputInst } from "naive-ui";
import { Eye, EyeOff, LockKeyhole, ShieldAlert, UserRound } from "lucide-vue-next";
import { apiErrorMessage } from "@/api/client";
import { authState, login } from "@/stores/auth";
import BrandMark from "@/components/BrandMark.vue";
import { formatMenuBarDate, formatTime } from "@/utils/format";

const route = useRoute();
const router = useRouter();

const form = reactive({
  username: typeof route.query.username === "string" ? route.query.username : "admin",
  password: "",
});
const error = ref("");
const showPassword = ref(false);
const submitting = ref(false);
const usernameRef = ref<InputInst | null>(null);
const passwordRef = ref<InputInst | null>(null);

const now = ref(new Date());
let clockTimer: ReturnType<typeof setTimeout> | undefined;

const timeText = computed(() => formatTime(now.value));
const dateText = computed(() => formatMenuBarDate(now.value));
const versionText = computed(() => (authState.version ? `v${authState.version}` : ""));

function scheduleClock() {
  const delay = 60_000 - (Date.now() % 60_000) + 20;
  clockTimer = setTimeout(() => {
    now.value = new Date();
    scheduleClock();
  }, delay);
}

async function submit() {
  error.value = "";
  if (!form.username.trim() || !form.password) {
    error.value = "请输入管理员账户和密码";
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

onMounted(() => {
  scheduleClock();
  // 用户名已预填时直接聚焦密码框，打开登录页就能直接输入密码回车。
  void nextTick(() => {
    if (form.username.trim()) passwordRef.value?.focus();
    else usernameRef.value?.focus();
  });
});

onBeforeUnmount(() => {
  if (clockTimer) clearTimeout(clockTimer);
});
</script>

<template>
  <div class="login-screen">
    <!-- 与桌面一致的 30px 通透菜单栏，登录后视觉无缝衔接 -->
    <header class="casa-topbar login-topbar">
      <div class="topbar-left">
        <span class="casa-brand login-topbar__brand">
          <BrandMark />
          <span class="casa-brand__name">1NAS-TOOLS</span>
        </span>
      </div>
      <div class="topbar-right">
        <span class="topbar-clock" :title="now.toLocaleString('zh-CN', { hour12: false })">
          <span class="topbar-clock__date">{{ dateText }}</span>
          <span class="topbar-clock__time">{{ timeText }}</span>
        </span>
      </div>
    </header>

    <main class="login-main">
      <section class="login-card" aria-labelledby="login-heading">
        <div class="login-head">
          <img class="login-mark" src="/favicon.svg" alt="" aria-hidden="true" />
          <h1 id="login-heading">1NAS-TOOLS</h1>
          <p class="login-lead">输入管理员密码以进入桌面</p>
        </div>

        <form class="login-form" @submit.prevent="submit">
          <label class="login-field">
            <span>管理员账户</span>
            <NInput
              ref="usernameRef"
              v-model:value="form.username"
              size="large"
              placeholder="admin"
              :input-props="{ autocomplete: 'username', autocapitalize: 'off', spellcheck: 'false' }"
            >
              <template #prefix><UserRound :size="15" aria-hidden="true" /></template>
            </NInput>
          </label>

          <label class="login-field">
            <span>密码</span>
            <div class="login-password">
              <NInput
                ref="passwordRef"
                v-model:value="form.password"
                size="large"
                :type="showPassword ? 'text' : 'password'"
                placeholder="输入管理员密码"
                :input-props="{ autocomplete: 'current-password' }"
                @keyup.enter="submit"
              >
                <template #prefix><LockKeyhole :size="15" aria-hidden="true" /></template>
              </NInput>
              <button
                type="button"
                class="login-eye"
                :aria-label="showPassword ? '隐藏密码' : '显示密码'"
                :aria-pressed="showPassword"
                @click="showPassword = !showPassword"
              >
                <EyeOff v-if="showPassword" :size="15" aria-hidden="true" />
                <Eye v-else :size="15" aria-hidden="true" />
              </button>
            </div>
          </label>

          <p v-if="error" class="login-error" role="alert">
            <ShieldAlert :size="14" aria-hidden="true" />
            <span>{{ error }}</span>
          </p>

          <NButton class="login-submit" type="primary" size="large" block attr-type="submit" :loading="submitting">
            {{ submitting ? "正在登录…" : "登录" }}
          </NButton>
        </form>
      </section>

      <p class="login-meta">
        本机运行<template v-if="versionText"> · {{ versionText }}</template>
      </p>
    </main>
  </div>
</template>

<style scoped>
.login-screen {
  position: relative;
  display: flex;
  min-height: 100vh;
  min-height: 100dvh;
  flex-direction: column;
  color: var(--on-glass);
  background: var(--desktop-backdrop);
}

/* 轻微径向压暗，让壁纸与居中玻璃登录卡之间形成清晰层次 */
.login-screen::before {
  position: fixed;
  z-index: 0;
  inset: 0;
  background: radial-gradient(circle at 50% 42%, rgb(0 0 0 / 0.14) 0%, rgb(0 0 0 / 0.44) 100%);
  content: "";
  pointer-events: none;
}

.login-topbar__brand {
  cursor: default;
}

.login-topbar__brand:hover {
  background: transparent;
}

.login-main {
  position: relative;
  z-index: 1;
  display: flex;
  min-height: 100vh;
  min-height: 100dvh;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 16px;
  padding: calc(var(--menubar-h) + 24px) 20px 32px;
}

.login-card {
  width: min(380px, 100%);
  border: 1px solid rgb(255 255 255 / 0.13);
  border-radius: 20px;
  background: rgb(28 30 34 / 0.72);
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.14),
    0 28px 72px -12px rgb(0 0 0 / 0.56);
  padding: 32px 28px 28px;
  backdrop-filter: blur(36px) saturate(160%);
  -webkit-backdrop-filter: blur(36px) saturate(160%);
}

.login-head {
  display: flex;
  flex-direction: column;
  align-items: center;
  margin-bottom: 24px;
  text-align: center;
}

.login-mark {
  display: block;
  width: 64px;
  height: 64px;
  border-radius: 22.5%;
  box-shadow:
    0 2px 6px rgb(0 0 0 / 0.35),
    0 10px 24px -10px rgb(10 132 255 / 0.55);
  margin-bottom: 14px;
}

h1 {
  margin: 0 0 4px;
  color: var(--aw-text-strong);
  font-family: var(--font-display);
  font-size: 22px;
  font-weight: 650;
  letter-spacing: -0.02em;
  line-height: 1.2;
}

.login-lead {
  margin: 0;
  color: var(--aw-text-2);
  font-size: 13px;
  line-height: 1.45;
}

.login-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.login-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  color: var(--aw-text-2);
  font-size: 12px;
  font-weight: 500;
}

.login-password {
  position: relative;
}

/* 密码输入右侧给显隐按钮留出空间，避免文字被图标遮挡 */
.login-password :deep(.n-input__input-el) {
  padding-right: 34px;
}

.login-eye {
  position: absolute;
  top: 50%;
  right: 5px;
  display: grid;
  width: 30px;
  height: 30px;
  place-items: center;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--aw-text-2);
  transform: translateY(-50%);
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
  transition: background-color var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out);
}

.login-eye::after {
  position: absolute;
  inset: -7px;
  content: "";
}

.login-eye:hover {
  background: rgb(255 255 255 / 0.08);
  color: var(--aw-text-strong);
}

.login-eye:focus-visible {
  outline: none;
  box-shadow: 0 0 0 3px rgb(var(--blue-rgb) / 0.5);
}

.login-error {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  border-radius: 8px;
  background: var(--aw-danger-bg);
  padding: 8px 10px;
  color: var(--aw-danger-text);
  font-size: 12.5px;
  line-height: 1.45;
}

.login-error svg {
  flex: 0 0 auto;
}

.login-submit {
  margin-top: 4px;
  height: 40px;
  border-radius: 10px;
  font-weight: 600;
}

.login-meta {
  margin: 0;
  color: rgb(235 235 245 / 0.62);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  text-shadow: 0 1px 2px rgb(0 0 0 / 0.45);
}

@media (max-width: 640px) {
  .login-main {
    justify-content: flex-start;
    padding: calc(var(--menubar-h) + 32px) 16px 32px;
  }

  .login-card {
    border-radius: 18px;
    padding: 26px 20px 22px;
  }

  /* 防止 iOS Safari 聚焦输入框时自动缩放 */
  .login-form :deep(.n-input__input-el) {
    font-size: 16px;
  }

  .login-submit {
    height: 44px;
  }
}

@media (prefers-reduced-transparency: reduce) {
  .login-card {
    background: var(--aw-bg);
    backdrop-filter: none;
    -webkit-backdrop-filter: none;
  }
}
</style>
