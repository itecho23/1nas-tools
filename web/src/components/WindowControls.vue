<script setup lang="ts">
/**
 * 应用窗口控件。
 *  - traffic（默认）：macOS 红黄绿交通灯，只在 ≥900px 出现；
 *    关闭 / 最小化都回到桌面，绿色按钮切换铺满菜单栏下方的缩放窗口（状态持久化）。
 *  - back：iOS 导航栏的「‹ 桌面」返回按钮，只在 ≤899px 出现。
 * 悬停整组或键盘聚焦任一按钮时才显示交通灯里的符号，与 macOS 一致。
 */
import { useRouter } from "vue-router";
import { ChevronLeft } from "lucide-vue-next";
import { useWindowZoom } from "@/composables/useWindowZoom";

const props = withDefaults(defineProps<{ variant?: "traffic" | "back" }>(), { variant: "traffic" });

const router = useRouter();
const { zoomed, toggleZoom } = useWindowZoom();

function goDesktop() {
  void router.push("/");
}
</script>

<template>
  <div v-if="props.variant === 'traffic'" class="window-controls" role="group" aria-label="窗口控制">
    <button
      class="window-controls__btn window-controls__btn--close"
      type="button"
      aria-label="关闭窗口"
      title="关闭"
      @click="goDesktop"
    >
      <svg class="window-controls__glyph" viewBox="0 0 8 8" aria-hidden="true">
        <path d="M2.2 2.2l3.6 3.6M5.8 2.2L2.2 5.8" />
      </svg>
    </button>
    <button
      class="window-controls__btn window-controls__btn--minimize"
      type="button"
      aria-label="最小化到桌面"
      title="最小化"
      @click="goDesktop"
    >
      <svg class="window-controls__glyph" viewBox="0 0 8 8" aria-hidden="true">
        <path d="M1.6 4h4.8" />
      </svg>
    </button>
    <button
      class="window-controls__btn window-controls__btn--zoom"
      type="button"
      :aria-label="zoomed ? '还原窗口大小' : '缩放窗口'"
      :aria-pressed="zoomed"
      :title="zoomed ? '还原' : '缩放'"
      @click="toggleZoom"
    >
      <!-- 两枚对角三角：未缩放时指向窗口外角，缩放后指向中心 -->
      <svg class="window-controls__glyph window-controls__glyph--fill" viewBox="0 0 8 8" aria-hidden="true">
        <path v-if="zoomed" d="M3.6 3.6V1L1 3.6zM4.4 4.4V7L7 4.4z" />
        <path v-else d="M1.7 1.7h3.5L1.7 5.2zM6.3 6.3H2.8l3.5-3.5z" />
      </svg>
    </button>
  </div>

  <button v-else class="window-back" type="button" aria-label="返回桌面" @click="goDesktop">
    <ChevronLeft :size="22" :stroke-width="2.2" aria-hidden="true" />
    <span>桌面</span>
  </button>
</template>
