import type { LiveCall } from "./api";

// The gateway waits only for the line to be ready. A new status record
// never causes this page to submit another dial request.
export function redialProgress(c: LiveCall): string {
  if (!c.redial || c.incoming || (c.state !== "dialing" && c.state !== "alerting")) return "";
  const { attempt, nextAt } = c.redial;
  return nextAt ? `第 ${attempt} 次未接通，线路空闲后立即重拨` : `自动重拨 · 第 ${attempt} 次`;
}

export function queueAlert(queue: LiveCall["queue"]): string {
  if (!queue) return "";
  switch (queue.state) {
    case "starting":
    case "waiting": return "";
    case "human": return "可能有人工客服接听，请接手";
    case "error": return "语音识别中断，请接手";
    default: return "需要你处理，请接手";
  }
}

export function queueProgress(queue: NonNullable<LiveCall["queue"]>): string {
  if (queue.state === "starting") return "正在连接语音识别…";
  if (!queue.presses) return "AI 正在帮你等人工客服";
  return `AI 正在排队 · 已按键 ${queue.presses} 次${queue.lastKey ? `，最近按了 ${queue.lastKey}` : ""}`;
}

export const greetingLine = "您好，我是机主的电话助手，正在通知本人接听，请稍等一下。";

// Start and takeover refer to the same turn. Only the gateway can advance it.
export function queueRequest(queued: boolean, supported: boolean | undefined, optedIn: boolean, revision?: number) {
  if (!supported) return { enabled: !queued };
  const queueRevision = revision ?? 0;
  return queued ? { enabled: false, queueRevision } : { enabled: true, queueRevision, speakOnHuman: optedIn };
}

export function greetingStatus(queue: LiveCall["queue"]): string {
  switch (queue?.greeting) {
    case "armed": return "确认人工接听后会请对方稍等。";
    case "playing": return "正在请对方稍等，接手会停止播报。";
    case "played": return "已播报请稍等。";
    case "interrupted": return "播报已中断。";
    default: return "";
  }
}
