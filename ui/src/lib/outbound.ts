import type { LiveCall } from "./api";

// The gateway waits only for the line to be ready. A new status record
// never causes this page to submit another dial request.
export function redialProgress(c: LiveCall): string {
  if (!c.redial || c.incoming || (c.state !== "dialing" && c.state !== "alerting")) return "";
  const { attempt, nextAt } = c.redial;
  return nextAt ? `第 ${attempt} 次没打通，马上再拨` : `自动重拨 · 第 ${attempt} 次`;
}

export function queueAlert(queue: LiveCall["queue"]): string {
  if (!queue) return "";
  switch (queue.state) {
    case "starting":
    case "waiting": return "";
    case "human": return "可能已接通人工客服，请接手";
    default: return "AI 没法继续等了，请接手";
  }
}

export function queueProgress(queue: NonNullable<LiveCall["queue"]>): string {
  if (queue.state === "starting") return "正在交给 AI…";
  if (!queue.presses) return "AI 正在帮你排队";
  return `AI 正在帮你排队 · 已按 ${queue.presses} 次${queue.lastKey ? `，最近按了 ${queue.lastKey}` : ""}`;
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
    case "armed": return "接通后会请客服稍等";
    case "playing": return "正在请客服稍等";
    case "played": return "已请客服稍等";
    case "interrupted": return "请客服稍等的话没说完";
    default: return "";
  }
}
