<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import { AlertTriangle, Check, CircleDashed, LoaderCircle, X } from "lucide-vue-next";
import type { Task, TaskStep } from "@/api/client";
import { isTerminalStatus, useTaskStream } from "@/composables/useTaskStream";

const props = defineProps<{
  taskId: string;
  title?: string;
}>();

const emit = defineEmits<{
  finished: [payload: { status: string; task: Task | null }];
}>();

const logRef = ref<HTMLElement | null>(null);
const { state, open } = useTaskStream((task) => {
  emit("finished", { status: task?.status ?? "unknown", task });
});

watch(
  () => props.taskId,
  (taskId) => {
    if (taskId) open(taskId);
  },
  { immediate: true },
);

const statusLabels: Record<string, string> = {
  queued: "排队中",
  running: "执行中",
  succeeded: "已完成",
  failed: "失败",
  canceled: "已取消",
  interrupted: "已中断",
};

const statusClass = computed(() => {
  const status = state.task?.status;
  if (status === "succeeded") return "is-success";
  if (status === "failed") return "is-danger";
  if (status === "running" || status === "queued") return "is-running";
  return "is-neutral";
});

const statusLabel = computed(() => statusLabels[state.task?.status ?? ""] ?? (state.connection === "connecting" ? "连接中" : "等待任务"));

const stepLabels: Record<string, string> = {
  validate: "预检主机与参数",
  pull: "拉取镜像",
  prepare: "准备配置与目录",
  apply: "创建并启动容器",
  health: "健康检查",
  finalize: "写入实例记录",
};

const visibleSteps = computed<TaskStep[]>(() => state.task?.steps ?? []);

function stepLabel(step: TaskStep): string {
  return stepLabels[step.step] ?? step.step;
}

function stepStateLabel(step: TaskStep): string {
  switch (step.state) {
    case "succeeded": return "完成";
    case "running": return "进行中";
    case "failed": return "失败";
    case "skipped": return "跳过";
    case "canceled": return "已取消";
    case "interrupted": return "已中断";
    default: return "等待";
  }
}

function stepIcon(step: TaskStep) {
  if (step.state === "succeeded") return Check;
  if (step.state === "running") return LoaderCircle;
  if (step.state === "failed") return X;
  return CircleDashed;
}

const progress = computed(() => {
  const value = state.task?.progress ?? 0;
  return Math.max(0, Math.min(100, Math.round(value)));
});

const logs = computed(() => state.logs.slice(-200));

/** 用户向上翻阅日志时暂停自动跟随；回到底部后恢复，避免与用户抢滚动条。 */
const followTail = ref(true);

function onLogScroll() {
  const el = logRef.value;
  if (!el) return;
  followTail.value = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
}

watch(
  () => state.logs.length,
  async () => {
    await nextTick();
    const el = logRef.value;
    if (!el || !followTail.value) return;
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
  },
);

const finished = computed(() => isTerminalStatus(state.task?.status));
</script>

<template>
  <section class="task-panel">
    <header class="task-panel__head">
      <div>
        <span class="task-panel__eyebrow">任务 · {{ taskId }}</span>
        <h3>{{ title || "部署任务" }}</h3>
      </div>
      <span class="task-status" :class="statusClass">
        <LoaderCircle v-if="!finished" :size="13" class="spin" />
        <Check v-else-if="state.task?.status === 'succeeded'" :size="13" />
        <AlertTriangle v-else :size="13" />
        {{ statusLabel }}
      </span>
    </header>

    <div class="task-progress">
      <div class="task-progress__bar" role="progressbar" :aria-valuenow="progress" aria-valuemin="0" aria-valuemax="100">
        <i :style="{ width: `${progress}%` }" />
      </div>
      <span>{{ progress }}%</span>
    </div>

    <div v-if="state.task?.errorCode || state.task?.errorMessage" class="task-error">
      <strong>{{ state.task?.errorCode || "任务失败" }}</strong>
      <p>{{ state.task?.errorMessage || "未知错误" }}</p>
    </div>
    <p v-else-if="state.error" class="task-stream-note">{{ state.error }}</p>

    <TransitionGroup v-if="visibleSteps.length" tag="ol" name="task-step" class="task-steps">
      <li v-for="step in visibleSteps" :key="step.step" :class="`is-${step.state}`">
        <span class="task-step__icon">
          <Transition name="icon-swap" mode="out-in">
            <component :is="stepIcon(step)" :key="step.state" :size="12" />
          </Transition>
        </span>
        <span class="task-step__label">{{ stepLabel(step) }}</span>
        <span class="task-step__state">{{ stepStateLabel(step) }}</span>
      </li>
    </TransitionGroup>
    <p v-else class="task-stream-note">等待任务开始…</p>

    <div ref="logRef" class="task-logs" @scroll.passive="onLogScroll">
      <p v-if="!logs.length" class="task-logs__empty">暂无日志</p>
      <p v-for="log in logs" :key="log.seq">
        <time>{{ new Date(log.ts).toLocaleTimeString("zh-CN", { hour12: false }) }}</time>
        <em :class="`log-${log.level}`">{{ log.level }}</em>
        <span>{{ log.line }}</span>
      </p>
    </div>
  </section>
</template>
