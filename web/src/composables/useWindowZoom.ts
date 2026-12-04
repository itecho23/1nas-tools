import { readonly, ref } from "vue";

/** 绿色交通灯的缩放状态：所有应用窗口共用一份，刷新页面后从本机存储恢复。 */
const STORAGE_KEY = "1nas.window-zoomed";

function readStoredZoom(): boolean {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(STORAGE_KEY) === "1";
  } catch {
    // 隐私模式 / 禁用存储时读取会抛错：按未缩放处理。
    return false;
  }
}

const zoomed = ref(readStoredZoom());

function setZoomed(value: boolean) {
  zoomed.value = value;
  try {
    if (value) localStorage.setItem(STORAGE_KEY, "1");
    else localStorage.removeItem(STORAGE_KEY);
  } catch {
    // 存储不可用时只保留本次会话内的状态。
  }
}

/**
 * 窗口缩放（macOS「缩放」）：铺满菜单栏下方的整块区域，取消外边距、最大宽度、圆角与投影。
 * ≤899px 时窗口本来就是全屏，缩放状态不产生视觉差异。
 */
export function useWindowZoom() {
  return {
    zoomed: readonly(zoomed),
    toggleZoom: () => setZoomed(!zoomed.value),
  };
}
