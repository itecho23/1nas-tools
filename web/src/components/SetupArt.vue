<script setup lang="ts">
// 设置助理各步骤的动画插图。纯 SVG + CSS 动画，prefers-reduced-motion 时静止。
//  device：服务器机架，读取时扫描光带移动、指示灯依次闪烁，读取完成后弹出状态角标
//  account：头像外圈随密码强度填充
//  storage：硬盘组，容量条依次充满
//  folder：文件夹打开，文件依次放入
//  installing：品牌标的三个盘位依次点亮
//  done：品牌标弹入 + 光晕扩散 + 勾选角标
import { computed } from "vue";
import BrandMark from "@/components/BrandMark.vue";

const props = withDefaults(
  defineProps<{
    kind: "device" | "account" | "storage" | "folder" | "installing" | "done";
    /** device：是否正在读取 */
    busy?: boolean;
    /** device：读取结果 */
    status?: "ok" | "warn" | "bad" | null;
    /** account：首字母 */
    letter?: string;
    /** account：0-4 */
    level?: number;
  }>(),
  { busy: false, status: null, letter: "A", level: 0 },
);

const RING = 2 * Math.PI * 46;
const ringOffset = computed(() => RING * (1 - Math.min(4, Math.max(0, props.level)) / 4));
const ringColor = computed(() => ["#ff453a", "#ff453a", "#ff9f0a", "#0a84ff", "#30d158"][props.level] ?? "#0a84ff");
</script>

<template>
  <div class="art" :class="['art--' + kind, { 'is-busy': busy }]" aria-hidden="true">
    <!-- 设备 -->
    <template v-if="kind === 'device'">
      <div class="art__tile art__tile--blue">
        <svg viewBox="0 0 80 80" class="art__svg">
          <g v-for="i in 3" :key="i" class="rack" :style="{ '--i': i }">
            <rect x="16" :y="11 + (i - 1) * 20" width="48" height="16" rx="4.5" />
            <circle class="led" cx="25" :cy="19 + (i - 1) * 20" r="2.2" />
            <circle class="led led--2" cx="32" :cy="19 + (i - 1) * 20" r="2.2" />
            <rect class="slot" x="42" :y="17.5 + (i - 1) * 20" width="15" height="3" rx="1.5" />
          </g>
        </svg>
        <i class="art__scan" />
        <i class="art__shine" />
      </div>
      <Transition name="art-pop">
        <span v-if="!busy && status" :key="status" class="art__badge" :class="'is-' + status">
          <svg viewBox="0 0 20 20">
            <path v-if="status === 'ok'" class="draw" d="M5.5 10.5l3 3 6-7" />
            <path v-else class="draw" d="M10 5.5v5.5M10 14.2v.3" />
          </svg>
        </span>
      </Transition>
    </template>

    <!-- 管理员 -->
    <template v-else-if="kind === 'account'">
      <div class="art__avatar">
        <svg viewBox="0 0 100 100" class="art__ring">
          <circle cx="50" cy="50" r="46" class="track" />
          <circle
            cx="50"
            cy="50"
            r="46"
            class="fill"
            :stroke="ringColor"
            :stroke-dasharray="RING"
            :stroke-dashoffset="ringOffset"
          />
        </svg>
        <Transition name="art-letter" mode="out-in">
          <span :key="letter" class="art__letter">{{ letter }}</span>
        </Transition>
      </div>
    </template>

    <!-- 存储 -->
    <template v-else-if="kind === 'storage'">
      <div class="art__tile art__tile--teal">
        <svg viewBox="0 0 80 80" class="art__svg">
          <g v-for="i in 3" :key="i" class="disk" :style="{ '--i': i }">
            <rect x="14" :y="13 + (i - 1) * 19" width="52" height="15" rx="4.5" />
            <rect class="bar-bg" x="21" :y="19 + (i - 1) * 19" width="28" height="3" rx="1.5" />
            <rect class="bar" x="21" :y="19 + (i - 1) * 19" width="28" height="3" rx="1.5" />
            <circle class="led" cx="58" :cy="20.5 + (i - 1) * 19" r="2" />
          </g>
        </svg>
        <i class="art__shine" />
      </div>
    </template>

    <!-- 目录 -->
    <template v-else-if="kind === 'folder'">
      <div class="art__tile art__tile--amber">
        <svg viewBox="0 0 80 80" class="art__svg">
          <path class="folder-back" d="M14 24a5 5 0 0 1 5-5h13l5 5h24a5 5 0 0 1 5 5v28a5 5 0 0 1-5 5H19a5 5 0 0 1-5-5Z" />
          <g v-for="i in 3" :key="i" class="sheet" :style="{ '--i': i }">
            <rect :x="22 + (i - 1) * 11" y="22" width="14" height="20" rx="2.5" />
            <rect class="sheet-line" :x="25 + (i - 1) * 11" y="27" width="8" height="2" rx="1" />
            <rect class="sheet-line" :x="25 + (i - 1) * 11" y="31" width="6" height="2" rx="1" />
          </g>
          <path class="folder-front" d="M12 35a5 5 0 0 1 5-5h46a5 5 0 0 1 5 5l-2 22a5 5 0 0 1-5 5H19a5 5 0 0 1-5-5Z" />
        </svg>
        <i class="art__shine" />
      </div>
    </template>

    <!-- 品牌：正在设置 / 完成 -->
    <template v-else>
      <i v-if="kind === 'done'" class="art__halo" />
      <i v-if="kind === 'done'" class="art__halo art__halo--late" />
      <div class="art__brand"><BrandMark /></div>
      <span v-if="kind === 'done'" class="art__badge art__badge--late is-ok">
        <svg viewBox="0 0 20 20"><path class="draw" d="M5.5 10.5l3 3 6-7" /></svg>
      </span>
    </template>
  </div>
</template>

<style scoped>
.art { position: relative; display: grid; width: 76px; height: 76px; margin-bottom: 22px; place-items: center; animation: art-in 0.6s cubic-bezier(0.2, 0.9, 0.25, 1.2) both; }
.art--done { width: 104px; height: 104px; }
.art--installing { width: 84px; height: 84px; }
@keyframes art-in { from { opacity: 0; transform: translateY(8px) scale(0.86); } }

/* squircle 底板：渐变 + 顶部高光 + 投影，并缓慢上下浮动 */
.art__tile {
  position: relative;
  width: 100%;
  height: 100%;
  border-radius: 19px;
  overflow: hidden;
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.32), inset 0 -1px 0 rgba(0, 0, 0, 0.14), 0 10px 28px rgba(0, 0, 0, 0.34);
  animation: art-float 5s ease-in-out 0.6s infinite;
}
.art__tile--blue { background: linear-gradient(160deg, #5ab4ff 0%, #1a7dff 55%, #0a5ce0 100%); }
.art__tile--teal { background: linear-gradient(160deg, #6ee0d2 0%, #19a8c7 50%, #0d6fb8 100%); }
@keyframes art-float { 50% { transform: translateY(-3px); } }
.art__svg { position: absolute; inset: 0; width: 100%; height: 100%; }

/* 入场时扫过一道高光 */
.art__shine {
  position: absolute;
  inset: -40% auto -40% -60%;
  width: 40%;
  background: linear-gradient(90deg, transparent, rgba(255, 255, 255, 0.38), transparent);
  transform: skewX(-18deg);
  animation: art-shine 1.1s ease 0.35s both;
}
@keyframes art-shine { from { left: -60%; } to { left: 140%; } }

/* 设备：机架 */
.rack rect:first-child { fill: rgba(255, 255, 255, 0.95); }
.rack { animation: art-rise 0.5s cubic-bezier(0.2, 0.8, 0.2, 1) both; animation-delay: calc(0.12s + var(--i) * 0.08s); }
.rack .slot { fill: rgba(10, 92, 224, 0.22); }
.rack .led { fill: #30d158; animation: art-blink 1.6s steps(1) infinite; animation-delay: calc(var(--i) * 0.27s); }
.rack .led--2 { fill: #64d2ff; animation-delay: calc(var(--i) * 0.27s + 0.5s); }
@keyframes art-rise { from { opacity: 0; transform: translateY(6px); } }
@keyframes art-blink { 0%, 60% { opacity: 1; } 61%, 100% { opacity: 0.25; } }
.art__scan {
  position: absolute;
  left: 0;
  right: 0;
  top: 0;
  height: 18px;
  background: linear-gradient(180deg, transparent, rgba(180, 230, 255, 0.55), transparent);
  opacity: 0;
  mix-blend-mode: screen;
}
.is-busy .art__scan { opacity: 1; animation: art-scan 1.3s ease-in-out infinite; }
.is-busy .rack .led { animation-duration: 0.5s; }
@keyframes art-scan { from { transform: translateY(-18px); } to { transform: translateY(76px); } }

/* 状态角标 */
.art__badge {
  position: absolute;
  right: -7px;
  bottom: -7px;
  display: grid;
  width: 28px;
  height: 28px;
  place-items: center;
  border: 2.5px solid #222327;
  border-radius: 50%;
  box-shadow: 0 3px 10px rgba(0, 0, 0, 0.35);
}
.art__badge svg { width: 18px; height: 18px; fill: none; stroke: #fff; stroke-width: 2.4; stroke-linecap: round; stroke-linejoin: round; }
.art__badge.is-ok { background: #30d158; }
.art__badge.is-warn { background: #ff9f0a; }
.art__badge.is-bad { background: #ff453a; }
.draw { stroke-dasharray: 20; stroke-dashoffset: 20; animation: art-draw 0.4s ease 0.18s forwards; }
@keyframes art-draw { to { stroke-dashoffset: 0; } }
.art-pop-enter-active { animation: art-pop 0.45s cubic-bezier(0.2, 0.9, 0.3, 1.5) both; }
.art-pop-leave-active { transition: opacity 0.15s ease; }
.art-pop-leave-to { opacity: 0; }
@keyframes art-pop { from { opacity: 0; transform: scale(0.3); } }

/* 管理员：头像 + 强度圆环 */
.art__avatar {
  position: relative;
  display: grid;
  width: 100%;
  height: 100%;
  place-items: center;
  border-radius: 50%;
  background: radial-gradient(circle at 50% 30%, #b6b6bb, #6e6e73 70%);
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.32), 0 10px 28px rgba(0, 0, 0, 0.34);
}
.art__ring { position: absolute; inset: -7px; width: calc(100% + 14px); height: calc(100% + 14px); transform: rotate(-90deg); }
.art__ring circle { fill: none; stroke-width: 3; }
.art__ring .track { stroke: rgba(255, 255, 255, 0.1); }
.art__ring .fill { stroke-linecap: round; transition: stroke-dashoffset 0.5s cubic-bezier(0.2, 0.8, 0.2, 1), stroke 0.3s ease; }
.art__letter { color: #fff; font-family: var(--font-display); font-size: 34px; font-weight: 500; text-shadow: 0 1px 2px rgba(0, 0, 0, 0.2); }
.art-letter-enter-active, .art-letter-leave-active { transition: opacity 0.16s ease, transform 0.2s ease; }
.art-letter-enter-from { opacity: 0; transform: translateY(6px) scale(0.85); }
.art-letter-leave-to { opacity: 0; transform: translateY(-6px) scale(0.85); }

/* 存储：硬盘与容量条 */
.disk rect:first-child { fill: rgba(255, 255, 255, 0.95); }
.disk { animation: art-rise 0.5s cubic-bezier(0.2, 0.8, 0.2, 1) both; animation-delay: calc(0.12s + var(--i) * 0.08s); }
.disk .bar-bg { fill: rgba(13, 111, 184, 0.16); }
.disk .bar { fill: #19a8c7; transform-box: fill-box; transform-origin: left; animation: art-fill 2.8s cubic-bezier(0.4, 0, 0.2, 1) infinite; animation-delay: calc(0.4s + var(--i) * 0.25s); }
.disk .led { fill: #30d158; animation: art-blink 1.4s steps(1) infinite; animation-delay: calc(var(--i) * 0.35s); }
@keyframes art-fill { 0% { transform: scaleX(0.15); } 55%, 80% { transform: scaleX(var(--to, 0.85)); } 100% { transform: scaleX(0.15); } }
.disk:nth-child(1) .bar { --to: 0.65; }
.disk:nth-child(2) .bar { --to: 0.9; }
.disk:nth-child(3) .bar { --to: 0.4; }

/* 目录：文件依次落入文件夹，前片轻微开合 */
.art__tile--amber { background: linear-gradient(160deg, #ffd36b 0%, #ffaa2b 55%, #f2801b 100%); }
.folder-back { fill: rgba(255, 255, 255, 0.55); }
.folder-front { fill: #fff; transform-box: fill-box; transform-origin: bottom; animation: art-lid 3.2s ease-in-out 0.6s infinite; }
.sheet rect:first-child { fill: #fff6e0; stroke: rgba(242, 128, 27, 0.35); stroke-width: 0.8; }
.sheet .sheet-line { fill: rgba(242, 128, 27, 0.45); }
.sheet { animation: art-drop 3.2s cubic-bezier(0.3, 0.7, 0.3, 1) infinite; animation-delay: calc(0.3s + var(--i) * 0.22s); }
@keyframes art-drop { 0% { opacity: 0; transform: translateY(-16px); } 18%, 75% { opacity: 1; transform: translateY(0); } 100% { opacity: 0; transform: translateY(0); } }
@keyframes art-lid { 0%, 100% { transform: skewX(0) scaleY(1); } 20%, 60% { transform: skewX(-4deg) scaleY(0.94); } }

/* 品牌标 */
.art__brand { position: relative; z-index: 1; width: 100%; height: 100%; filter: drop-shadow(0 10px 24px rgba(0, 0, 0, 0.38)); }
.art__brand :deep(.casa-brand__mark) { display: block; width: 100%; height: 100%; }
.art__brand :deep(svg) { width: 100%; height: 100%; }
/* 正在设置：三个盘位与指示灯依次点亮 */
.art--installing .art__brand { animation: art-float 3s ease-in-out infinite; }
.art--installing .art__brand :deep(g:nth-of-type(1) rect) { animation: art-bay 1.8s ease-in-out infinite; }
.art--installing .art__brand :deep(g:nth-of-type(1) rect:nth-child(2)) { animation-delay: 0.3s; }
.art--installing .art__brand :deep(g:nth-of-type(1) rect:nth-child(3)) { animation-delay: 0.6s; }
.art--installing .art__brand :deep(g:nth-of-type(3) circle) { animation: art-dot 1.8s ease-in-out infinite; }
.art--installing .art__brand :deep(g:nth-of-type(3) circle:nth-child(2)) { animation-delay: 0.3s; }
@keyframes art-bay { 0%, 100% { fill: #d6d2ca; } 35% { fill: #ffb08f; } }
@keyframes art-dot { 0%, 100% { fill: #b9b4ab; } 35% { fill: #ff5a1f; } }

/* 完成：弹入 + 光晕 */
.art--done { animation: art-in-big 0.8s cubic-bezier(0.2, 0.9, 0.25, 1.25) both; }
@keyframes art-in-big { from { opacity: 0; transform: scale(0.6) rotate(-6deg); } }
.art__halo {
  position: absolute;
  inset: 0;
  border-radius: 28%;
  background: radial-gradient(circle, rgba(255, 120, 60, 0.45), transparent 70%);
  animation: art-halo 1.6s ease-out 0.3s both;
}
.art__halo--late { animation-delay: 0.65s; }
@keyframes art-halo { from { opacity: 0.9; transform: scale(0.8); } to { opacity: 0; transform: scale(2.1); } }
.art__badge--late { z-index: 2; right: -6px; bottom: -6px; animation: art-pop 0.5s cubic-bezier(0.2, 0.9, 0.3, 1.5) 0.55s both; }
.art__badge--late .draw { animation-delay: 0.8s; }

@media (prefers-reduced-motion: reduce) {
  .art, .art *, .art :deep(*) { animation: none !important; transition: none !important; }
  .draw { stroke-dashoffset: 0; }
  .art__scan, .art__halo, .art__shine { display: none; }
}
</style>
