<script setup lang="ts">
import { computed, ref } from "vue";
import { NButton, NModal, NSwitch } from "naive-ui";
import {
  Activity,
  ChevronDown,
  ChevronUp,
  Clock,
  Cpu,
  GripVertical,
  HardDrive,
  ListChecks,
  RotateCcw,
  Wifi,
  X,
} from "lucide-vue-next";
import {
  WIDGET_DEFINITIONS,
  createDefaultWidgetPrefs,
  moveWidgetPref,
  resetWidgetPrefs,
  toggleWidgetPref,
  widgetPrefsState,
  type WidgetDefinition,
  type WidgetId,
} from "@/lib/widgets";

const props = defineProps<{
  show: boolean;
}>();

const emit = defineEmits<{
  "update:show": [value: boolean];
}>();

const defMap = new Map<WidgetId, WidgetDefinition>(WIDGET_DEFINITIONS.map((item) => [item.id, item]));

const orderedDefs = computed<WidgetDefinition[]>(() =>
  widgetPrefsState.order.map((id) => defMap.get(id)).filter((item): item is WidgetDefinition => Boolean(item)),
);

const enabledSet = computed(() => new Set<WidgetId>(widgetPrefsState.enabled));
const enabledCount = computed(() => widgetPrefsState.enabled.length);

const isDefault = computed(() => {
  const def = createDefaultWidgetPrefs();
  return (
    widgetPrefsState.order.length === def.order.length &&
    widgetPrefsState.order.every((id, idx) => id === def.order[idx]) &&
    widgetPrefsState.enabled.length === def.enabled.length &&
    def.enabled.every((id) => enabledSet.value.has(id))
  );
});

const iconMap: Record<WidgetId, typeof Clock> = {
  clock: Clock,
  system: Cpu,
  storage: HardDrive,
  network: Wifi,
  health: Activity,
  tasks: ListChecks,
};

const dragFromIndex = ref<number | null>(null);
const dragOverIndex = ref<number | null>(null);

function onDragStart(index: number, event: DragEvent) {
  dragFromIndex.value = index;
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData("text/plain", String(index));
  }
}

function onDragOver(index: number, event: DragEvent) {
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
  if (dragOverIndex.value !== index) dragOverIndex.value = index;
}

function onDrop(index: number, event: DragEvent) {
  event.preventDefault();
  if (dragFromIndex.value !== null && dragFromIndex.value !== index) {
    moveWidgetPref(dragFromIndex.value, index);
  }
  dragFromIndex.value = null;
  dragOverIndex.value = null;
}

function onDragEnd() {
  dragFromIndex.value = null;
  dragOverIndex.value = null;
}

function close() {
  emit("update:show", false);
}
</script>

<template>
  <NModal
    :show="props.show"
    :mask-closable="true"
    :auto-focus="false"
    transform-origin="center"
    @update:show="(val) => emit('update:show', val)"
  >
    <section class="widget-editor-modal" role="dialog" aria-modal="true" aria-labelledby="widget-editor-title">
      <header class="widget-editor-modal__head">
        <div>
          <h3 id="widget-editor-title">编辑桌面小组件</h3>
          <p>勾选显示或拖动调整顺序；默认精选 4 张卡片适配一屏展示</p>
        </div>
        <button class="widget-editor-modal__close" type="button" aria-label="关闭" @click="close">
          <X :size="15" />
        </button>
      </header>

      <ul class="widget-editor-list">
        <li
          v-for="(item, index) in orderedDefs"
          :key="item.id"
          class="widget-editor-item"
          :class="{
            'is-enabled': enabledSet.has(item.id),
            'is-dragging': dragFromIndex === index,
            'is-drag-over': dragOverIndex === index && dragFromIndex !== index,
          }"
          draggable="true"
          @dragstart="onDragStart(index, $event)"
          @dragover="onDragOver(index, $event)"
          @drop="onDrop(index, $event)"
          @dragend="onDragEnd"
        >
          <span class="widget-editor-item__grip" title="按住拖动排序" aria-hidden="true">
            <GripVertical :size="14" />
          </span>

          <span class="widget-head__icon" :class="`widget-head__icon--${item.accent}`" aria-hidden="true">
            <component :is="iconMap[item.id]" :size="13" :stroke-width="2.2" />
          </span>

          <div class="widget-editor-item__info">
            <div class="widget-editor-item__name">
              <strong>{{ item.name }}</strong>
              <span v-if="!item.defaultEnabled" class="widget-editor-item__tag">扩展</span>
            </div>
            <p>{{ item.description }}</p>
          </div>

          <div class="widget-editor-item__actions">
            <div class="widget-editor-item__move">
              <button
                type="button"
                class="widget-move-btn"
                :disabled="index === 0"
                aria-label="上移"
                title="上移"
                @click="moveWidgetPref(index, index - 1)"
              >
                <ChevronUp :size="13" />
              </button>
              <button
                type="button"
                class="widget-move-btn"
                :disabled="index === orderedDefs.length - 1"
                aria-label="下移"
                title="下移"
                @click="moveWidgetPref(index, index + 1)"
              >
                <ChevronDown :size="13" />
              </button>
            </div>
            <NSwitch
              size="small"
              :value="enabledSet.has(item.id)"
              :disabled="enabledSet.has(item.id) && enabledCount <= 1"
              @update:value="toggleWidgetPref(item.id)"
            />
          </div>
        </li>
      </ul>

      <footer class="widget-editor-modal__foot">
        <div class="widget-editor-modal__meta">
          <span>已启用 {{ enabledCount }} / {{ orderedDefs.length }}</span>
          <button
            type="button"
            class="widget-reset-btn"
            :disabled="isDefault"
            @click="resetWidgetPrefs"
          >
            <RotateCcw :size="12" />
            恢复默认
          </button>
        </div>
        <NButton type="primary" size="small" @click="close">完成</NButton>
      </footer>
    </section>
  </NModal>
</template>
