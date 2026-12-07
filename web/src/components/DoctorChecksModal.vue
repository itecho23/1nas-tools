<script setup lang="ts">
import { computed, watch } from "vue";
import { NButton, NModal } from "naive-ui";
import {
  AlertTriangle,
  CheckCircle2,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  X,
  XCircle,
} from "lucide-vue-next";
import type { DoctorStatus } from "@/api/client";
import { formatRelativeTime } from "@/lib/widgets";
import { hostState, refreshDoctorReport } from "@/stores/host";

const props = defineProps<{
  show: boolean;
}>();

const emit = defineEmits<{
  "update:show": [value: boolean];
}>();

const report = computed(() => hostState.doctor);
const checks = computed(() => report.value?.checks ?? []);

const overallTone = computed<"ok" | "warn" | "danger">(() => {
  const s = report.value?.summary;
  if (!s) return "ok";
  if (s.failed > 0 || s.status === "fail") return "danger";
  if (s.warnings > 0 || s.status === "warn") return "warn";
  return "ok";
});

const summarySubtitle = computed(() => {
  const r = report.value;
  if (!r) return hostState.doctorLoading ? "正在检测运行环境…" : "检查 Docker、宿主挂载与数据盘状态";
  const s = r.summary;
  const parts: string[] = [];
  if (s.failed > 0) parts.push(`${s.failed} 项异常`);
  if (s.warnings > 0) parts.push(`${s.warnings} 项需关注`);
  if (parts.length === 0) {
    parts.push(`全部 ${s.passed} 项检查正常`);
  } else if (s.passed > 0) {
    parts.push(`${s.passed} 项通过`);
  }
  const rel = formatRelativeTime(r.checkedAt);
  if (rel) parts.push(`${rel}检测`);
  return parts.join(" · ");
});

function statusBadgeText(status: DoctorStatus): string {
  switch (status) {
    case "pass":
      return "正常";
    case "warn":
      return "需关注";
    case "fail":
      return "异常";
  }
}

function statusTone(status: DoctorStatus): "ok" | "warn" | "danger" {
  if (status === "fail") return "danger";
  if (status === "warn") return "warn";
  return "ok";
}

function formatDuration(ms: number | undefined): string {
  if (typeof ms !== "number" || !Number.isFinite(ms) || ms < 0) return "";
  return ms < 1 ? "<1ms" : `${Math.round(ms)}ms`;
}

watch(
  () => props.show,
  (open) => {
    if (open && !hostState.doctor && !hostState.doctorLoading) {
      void refreshDoctorReport();
    }
  },
);

function runChecks() {
  void refreshDoctorReport();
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
    <section class="doctor-modal" role="dialog" aria-modal="true" aria-labelledby="doctor-modal-title">
      <header class="doctor-modal__head">
        <div class="doctor-modal__title-wrap">
          <span
            class="doctor-modal__icon"
            :class="`is-${overallTone}`"
            aria-hidden="true"
          >
            <ShieldAlert v-if="overallTone !== 'ok'" :size="15" :stroke-width="2.1" />
            <ShieldCheck v-else :size="15" :stroke-width="2.1" />
          </span>
          <div class="doctor-modal__heading">
            <h3 id="doctor-modal-title">系统体检</h3>
            <p>{{ summarySubtitle }}</p>
          </div>
        </div>
        <button class="widget-editor-modal__close" type="button" aria-label="关闭" @click="close">
          <X :size="15" />
        </button>
      </header>

      <div class="doctor-modal__body">
        <div v-if="hostState.doctorError" class="doctor-modal__error" role="alert">
          <span>检测失败：{{ hostState.doctorError }}</span>
        </div>

        <ul v-if="checks.length > 0" class="doctor-check-list">
          <li
            v-for="item in checks"
            :key="item.id"
            class="doctor-check-item"
            :class="`is-${statusTone(item.status)}`"
          >
            <div class="doctor-check-item__top">
              <span class="doctor-check-item__icon" aria-hidden="true">
                <CheckCircle2 v-if="item.status === 'pass'" :size="15" :stroke-width="2.2" />
                <AlertTriangle v-else-if="item.status === 'warn'" :size="15" :stroke-width="2.2" />
                <XCircle v-else :size="15" :stroke-width="2.2" />
              </span>
              <strong class="doctor-check-item__title">{{ item.title }}</strong>
              <span v-if="formatDuration(item.durationMs)" class="doctor-check-item__ms">
                {{ formatDuration(item.durationMs) }}
              </span>
              <span class="doctor-check-item__badge" :class="`is-${statusTone(item.status)}`">
                {{ statusBadgeText(item.status) }}
              </span>
            </div>
            <p class="doctor-check-item__msg">{{ item.message }}</p>
            <p v-if="item.remediation" class="doctor-check-item__fix">
              <span>建议：</span>{{ item.remediation }}
            </p>
          </li>
        </ul>

        <div v-else-if="hostState.doctorLoading" class="doctor-check-list" aria-hidden="true">
          <div v-for="idx in 4" :key="idx" class="doctor-check-item doctor-check-item--skel">
            <span class="widget-skel widget-skel--caption" />
          </div>
        </div>

        <div v-else class="doctor-modal__empty">
          暂无体检记录，点击下方按钮立即检测。
        </div>
      </div>

      <footer class="doctor-modal__foot">
        <button
          type="button"
          class="doctor-rerun-btn"
          :disabled="hostState.doctorLoading"
          @click="runChecks"
        >
          <RefreshCw :size="12.5" :class="{ spin: hostState.doctorLoading }" />
          <span>{{ hostState.doctorLoading ? "检测中…" : "重新体检" }}</span>
        </button>
        <NButton type="primary" size="small" @click="close">完成</NButton>
      </footer>
    </section>
  </NModal>
</template>
