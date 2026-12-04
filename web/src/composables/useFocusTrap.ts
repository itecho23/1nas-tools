import { onBeforeUnmount, onMounted, type Ref } from "vue";

const FOCUSABLE = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled]):not([type='hidden'])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  "[tabindex]:not([tabindex='-1'])",
].join(",");

/**
 * 轻量的模态键盘处理：
 * - 挂载时把焦点移入容器（与 macOS 表单弹窗一致）
 * - Esc 触发 onEscape
 * - Tab / Shift+Tab 在容器内首尾循环，焦点不会跑到背景页面
 * 不依赖额外组件，避免改动 Naive UI 的既有行为。
 */
export function useModalKeyboard(container: Ref<HTMLElement | null>, onEscape: () => void) {
  let previous: HTMLElement | null = null;

  function focusables(): HTMLElement[] {
    const root = container.value;
    if (!root) return [];
    return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
      (element) => element.offsetParent !== null || element === document.activeElement,
    );
  }

  function handleKeydown(event: KeyboardEvent) {
    // 监听在组件挂载时注册；弹窗未渲染（容器为空）时不拦截任何按键，
    // 否则 Esc 会被吞掉，页面自己的 Esc 处理（如清空搜索）永远收不到。
    if (!container.value) return;
    if (event.key === "Escape") {
      event.stopPropagation();
      onEscape();
      return;
    }
    if (event.key !== "Tab") return;
    const items = focusables();
    if (!items.length) return;
    const first = items[0];
    const last = items[items.length - 1];
    const active = document.activeElement as HTMLElement | null;
    if (!active || !container.value?.contains(active)) {
      event.preventDefault();
      first.focus();
      return;
    }
    if (event.shiftKey && active === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && active === last) {
      event.preventDefault();
      first.focus();
    }
  }

  onMounted(() => {
    previous = document.activeElement as HTMLElement | null;
    window.addEventListener("keydown", handleKeydown, true);
    // 弹窗内容整体替换（如确认框叠在废纸篓之上）时会在下一帧再次触发 mounted，
    // 这里在首次聚焦后再补一帧：元素尚未可见（Transition 起始帧）时重试一次。
    const focusOnce = (retry: boolean) => {
      const root = container.value;
      if (!root) return;
      const target = root.querySelector<HTMLElement>("input:not([disabled])") ?? focusables()[0];
      if (!target) {
        if (retry) requestAnimationFrame(() => focusOnce(false));
        return;
      }
      target.focus({ preventScroll: true });
      if (retry && document.activeElement !== target) requestAnimationFrame(() => focusOnce(false));
    };
    requestAnimationFrame(() => focusOnce(true));
  });

  onBeforeUnmount(() => {
    window.removeEventListener("keydown", handleKeydown, true);
    previous?.focus?.({ preventScroll: true });
  });
}
