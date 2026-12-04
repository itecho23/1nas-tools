import { onBeforeUnmount, reactive } from "vue";
import { taskEventsUrl, type Task, type TaskDetail, type TaskLog, type TaskStep } from "@/api/client";

export type TaskConnectionState = "idle" | "connecting" | "open" | "reconnecting" | "closed";

export interface TaskStreamState {
  taskId: string;
  task: Task | null;
  logs: TaskLog[];
  connection: TaskConnectionState;
  error: string;
}

export function isTerminalStatus(status?: string): boolean {
  return status === "succeeded" || status === "failed" || status === "canceled" || status === "interrupted";
}

export function useTaskStream(onFinished?: (task: Task | null) => void) {
  const state = reactive<TaskStreamState>({
    taskId: "",
    task: null,
    logs: [],
    connection: "idle",
    error: "",
  });

  let source: EventSource | null = null;
  let finishedCalled = false;
  let terminalSeen = false;

  function close(): void {
    if (source) {
      source.close();
      source = null;
    }
    if (state.connection !== "idle") state.connection = "closed";
  }

  function finishIfTerminal(): void {
    if (!state.task || !isTerminalStatus(state.task.status) || finishedCalled) return;
    finishedCalled = true;
    terminalSeen = true;
    onFinished?.(state.task);
  }

  function applySnapshot(payload: Partial<TaskDetail> | null): void {
    if (!payload) return;
    const { logs, ...task } = payload;
    state.task = { ...(task as Task), steps: task.steps ?? state.task?.steps ?? [] };
    state.logs = Array.isArray(logs) ? [...logs] : state.logs;
    finishIfTerminal();
  }

  function applyTask(payload: Task | null): void {
    if (!payload) return;
    const steps = payload.steps && payload.steps.length ? payload.steps : state.task?.steps ?? [];
    state.task = { ...state.task, ...payload, steps };
    finishIfTerminal();
  }

  function applyStep(step: TaskStep): void {
    if (!state.task) return;
    const steps = [...(state.task.steps ?? [])];
    const index = steps.findIndex((item) => item.step === step.step);
    if (index >= 0) steps[index] = step;
    else steps.push(step);
    steps.sort((a, b) => {
      const order = ["validate", "pull", "prepare", "apply", "health", "finalize"];
      return order.indexOf(a.step) - order.indexOf(b.step);
    });
    state.task = { ...state.task, steps };
  }

  function applyLog(log: TaskLog): void {
    state.logs.push(log);
    if (state.logs.length > 500) state.logs.splice(0, state.logs.length - 500);
  }

  function open(taskId: string): void {
    close();
    state.taskId = taskId;
    state.task = null;
    state.logs = [];
    state.error = "";
    state.connection = "connecting";
    finishedCalled = false;
    terminalSeen = false;

    const stream = new EventSource(taskEventsUrl(taskId), { withCredentials: true });
    source = stream;
    stream.onopen = () => {
      state.connection = "open";
      state.error = "";
    };
    stream.onerror = () => {
      if (terminalSeen) return;
      state.connection = "reconnecting";
      state.error = "任务事件流中断，正在自动重连…";
    };
    stream.addEventListener("snapshot", (event) => {
      try {
        applySnapshot(JSON.parse((event as MessageEvent).data));
      } catch {
        /* ignore malformed frame */
      }
    });
    stream.addEventListener("task", (event) => {
      try {
        applyTask(JSON.parse((event as MessageEvent).data));
      } catch {
        /* ignore malformed frame */
      }
    });
    stream.addEventListener("step", (event) => {
      try {
        applyStep(JSON.parse((event as MessageEvent).data));
      } catch {
        /* ignore malformed frame */
      }
    });
    stream.addEventListener("log", (event) => {
      try {
        applyLog(JSON.parse((event as MessageEvent).data));
      } catch {
        /* ignore malformed frame */
      }
    });
  }

  onBeforeUnmount(close);

  return { state, open, close };
}
