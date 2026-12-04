/**
 * 1NAS-TOOLS 三主题核心（web 与 casaos-demo 共用同一逻辑）
 *
 * 模式：black（黑色）/ white（白色）/ system（跟随系统）
 * 持久化：localStorage key "1nas.theme"
 * 解析结果：data-theme 挂在 <html>，可选值 black / white
 */
import { computed, readonly, ref } from "vue";

export type ThemeMode = "black" | "white" | "system";
export type ResolvedTheme = "black" | "white";

export const THEME_STORAGE_KEY = "1nas.theme";
export const THEME_MODES: ThemeMode[] = ["black", "white", "system"];

/** 当前开放给用户选择的主题。白色与跟随系统暂且隐藏，待恢复时改回 THEME_MODES 即可。 */
export const VISIBLE_THEME_MODES: ThemeMode[] = ["black"];

/** 当前唯一启用的主题：所有入口在此统一落回黑色，避免旧偏好或系统浅色切到白色。 */
export const LOCKED_THEME_MODE: ThemeMode = "black";

export const THEME_LABELS: Record<ThemeMode, string> = {
  black: "黑色",
  white: "白色",
  system: "跟随系统",
};

export const RESOLVED_LABELS: Record<ResolvedTheme, string> = {
  black: "黑色主题",
  white: "白色主题",
};

function isThemeMode(value: unknown): value is ThemeMode {
  return value === "black" || value === "white" || value === "system";
}

function readStoredMode(): ThemeMode {
  if (typeof window === "undefined") return LOCKED_THEME_MODE;
  try {
    const stored = window.localStorage.getItem(THEME_STORAGE_KEY);
    // 旧的 white / system 偏好一并落回黑色。
    return isThemeMode(stored) && VISIBLE_THEME_MODES.includes(stored) ? stored : LOCKED_THEME_MODE;
  } catch {
    return LOCKED_THEME_MODE;
  }
}

function getSystemQuery(): MediaQueryList | null {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return null;
  return window.matchMedia("(prefers-color-scheme: dark)");
}

const systemQuery = getSystemQuery();
const systemPrefersDark = ref(systemQuery ? systemQuery.matches : true);
const mode = ref<ThemeMode>(readStoredMode());

const resolvedTheme = computed<ResolvedTheme>(() =>
  !VISIBLE_THEME_MODES.includes(mode.value)
    ? "black"
    : mode.value === "system"
      ? (systemPrefersDark.value ? "black" : "white")
      : mode.value,
);

/** 主题切换时的暗场过渡时长（需与 base.css 的 --dur-sheet 对齐）。 */
const THEME_SWITCH_MS = 320;
let themeSwitchTimer: ReturnType<typeof setTimeout> | undefined;

function prefersReducedMotion(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return false;
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/**
 * 在 <html> 上叠加一次极短的背景遮罩，让明暗主题切换像 macOS 一样淡入淡出，
 * 而不是整页硬切（纯 CSS token 无法直接过渡）。
 */
let revealFrame = 0;

function beginThemeSwitch() {
  if (typeof document === "undefined" || prefersReducedMotion()) return;
  const root = document.documentElement;
  root.classList.remove("is-theme-revealing");
  root.classList.add("is-theme-switching");
  if (themeSwitchTimer) clearTimeout(themeSwitchTimer);
  if (revealFrame) cancelAnimationFrame(revealFrame);
  // 先让遮罩压暗生效，再由下一帧开始揭示新主题，避免合成器合并两次样式变更。
  revealFrame = requestAnimationFrame(() => {
    revealFrame = requestAnimationFrame(() => {
      const current = document.documentElement;
      current.classList.remove("is-theme-switching");
      current.classList.add("is-theme-revealing");
      revealFrame = 0;
    });
  });
  themeSwitchTimer = setTimeout(() => {
    root.classList.remove("is-theme-revealing");
    themeSwitchTimer = undefined;
  }, THEME_SWITCH_MS + 120);
}

function applyTheme(theme: ResolvedTheme) {
  if (typeof document === "undefined") return;
  const root = document.documentElement;
  root.setAttribute("data-theme", theme);
  root.style.colorScheme = theme === "black" ? "dark" : "light";
  root.dataset.themeMode = mode.value;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) {
    meta.setAttribute("content", theme === "black" ? "#0b0c0f" : "#f3f5f8");
  }
  syncDocumentTitle();
}

/** 保留路由标题，附加当前主题名。 */
export function setPageTitle(title: string) {
  if (typeof document === "undefined") return;
  document.title = `${title} · 1NAS-TOOLS · ${RESOLVED_LABELS[resolvedTheme.value]}`;
}

function syncDocumentTitle() {
  if (typeof document === "undefined") return;
  document.title = document.title.replace(/ · (?:黑色|白色)主题$/, "");
  document.title = `${document.title} · ${RESOLVED_LABELS[resolvedTheme.value]}`;
}

export function setThemeMode(next: ThemeMode) {
  if (!isThemeMode(next) || !VISIBLE_THEME_MODES.includes(next)) return;
  const previous = resolvedTheme.value;
  mode.value = next;
  if (resolvedTheme.value !== previous) beginThemeSwitch();
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, next);
  } catch {
    /* private mode: theme still applies for this session */
  }
  applyTheme(resolvedTheme.value);
}

export function cycleThemeMode() {
  const index = VISIBLE_THEME_MODES.indexOf(mode.value);
  setThemeMode(VISIBLE_THEME_MODES[(index + 1) % VISIBLE_THEME_MODES.length]);
}

/** 在 app 挂载前调用，避免首帧闪白/闪黑。 */
export function initTheme() {
  if (systemQuery) {
    systemPrefersDark.value = systemQuery.matches;
    const onChange = (event: MediaQueryListEvent) => {
      const previous = resolvedTheme.value;
      systemPrefersDark.value = event.matches;
      if (mode.value === "system") {
        if (resolvedTheme.value !== previous) beginThemeSwitch();
        applyTheme(resolvedTheme.value);
      }
    };
    if (typeof systemQuery.addEventListener === "function") {
      systemQuery.addEventListener("change", onChange);
    } else {
      // Safari < 14
      (systemQuery as MediaQueryList & { addListener?: (cb: (e: MediaQueryListEvent) => void) => void }).addListener?.(onChange);
    }
  }

  if (typeof window !== "undefined") {
    window.addEventListener("storage", (event) => {
      if (event.key !== THEME_STORAGE_KEY) return;
      if (!isThemeMode(event.newValue) || !VISIBLE_THEME_MODES.includes(event.newValue)) return;
      const previous = resolvedTheme.value;
      mode.value = event.newValue;
      if (resolvedTheme.value !== previous) beginThemeSwitch();
      applyTheme(resolvedTheme.value);
    });
  }

  // 旧 localStorage 值（white / system）在初始化时强制写回黑色。
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, mode.value);
  } catch {
    /* private mode: ignore */
  }
  applyTheme(resolvedTheme.value);
}

export const themeMode = readonly(mode);
export const themeResolved = readonly(resolvedTheme);

export function useTheme() {
  return {
    mode,
    resolvedTheme,
    setThemeMode,
    cycleThemeMode,
    labels: THEME_LABELS,
  };
}
