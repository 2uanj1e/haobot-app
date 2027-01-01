import type { DeviceStatus, DeviceVoice, Status, VoiceLine } from "./api";
import type { Tone } from "./format.ts";

// restarting tells whether a device is gone only because its owner changed its
// line, which restarts the module. That is no fault.
export function restarting(d: DeviceStatus): boolean {
  return d.voice.state === "switching" && !(d.online && d.connected);
}

// deviceHealth summarises one device for dots and badges.
export function deviceHealth(d: DeviceStatus): { tone: Tone; label: string } {
  const { tone, label } = voiceState(d.voice);
  const line = { tone, label };
  if (restarting(d)) return line;
  if (!d.online) return { tone: "muted", label: "没找到模组" };
  if (!d.connected) return { tone: "bad", label: "模组断开了" };
  if (!d.enabled) return { tone: "muted", label: "已停用" };
  if (d.modem.sim === "SIM PIN") return { tone: "bad", label: "需要 PIN" };
  if (d.modem.sim === "SIM PUK") return { tone: "bad", label: "需要 PUK" };
  if (d.modem.sim === "NOT INSERTED") return { tone: "bad", label: "未插卡" };
  if (d.modem.functionality === 4) return { tone: "bad", label: "飞行模式" };
  if (d.health.level === "bad") return { tone: "bad", label: d.health.suspended ? "自动修不好" : d.health.pingFailures >= 2 ? "模组没反应" : "短信收发不正常" };
  if (d.voice.state === "switching") return line;
  if (d.modem.sim !== "READY" || !d.smsReady) return { tone: "warn", label: "准备中" };
  if (!d.modem.registered) return { tone: "bad", label: "无服务" };
  if (d.voice.state !== "ok") return line;
  if (d.health.level === "warn") return { tone: "warn", label: d.health.summary || "需要留意" };
  return { tone: "ok", label: "正常" };
}

export const lineName: Record<VoiceLine | "", string> = { host: "走主机", module: "走模组", "": "" };

// voiceState says in words whether calls can come in on a device.
export function voiceState(v: DeviceVoice): { tone: Tone; label: string; text: string } {
  switch (v.state) {
    case "ok":
      if (v.using !== v.line) return { tone: "warn", label: "暂走模组", text: v.detail };
      if (v.detail) return { tone: "warn", label: "可能接不到电话", text: v.detail };
      return { tone: "ok", label: "正常", text: v.line === "host" ? "主机已经登记，电话由主机接打" : "电话由模组接打" };
    case "switching":
      return { tone: "info", label: "切换中", text: `正在改成${lineName[v.line]}，一般要一两分钟` };
    case "starting":
      return { tone: "warn", label: "准备中", text: v.detail };
    case "off":
      return { tone: "muted", label: "已关闭", text: v.detail };
    default:
      return { tone: "bad", label: "接不到电话", text: v.detail };
  }
}

// knownDevices are devices with an id (the port has answered).
export function knownDevices(status: Status | undefined): DeviceStatus[] {
  return (status?.devices ?? []).filter((d) => d.id);
}

// inService tells whether a card is on its network, which is when a phone shows
// its signal.
export function inService(d: DeviceStatus): boolean {
  return d.online && d.connected && d.modem.registered && d.modem.functionality !== 4;
}

// lineFault says what is wrong with the line a card's calls and texts go
// through, once the card itself is ready.
function lineFault(d: DeviceStatus): string {
  const ready = d.online && d.connected && d.enabled && d.modem.sim === "READY" && d.modem.functionality !== 4;
  const { using, state } = d.voice;
  if (!ready) return "";
  if (state === "switching") return "切换中";
  if (!d.modem.registered) return "";
  if (using === "host" && (state === "down" || state === "starting")) return "主机还没登记上";
  if (using === "module" && state === "down") return "模组自带的 VoLTE 关着";
  return "";
}

// mendPath is the page where what keeps a card from sending or calling is mended.
export function mendPath(d: DeviceStatus): string {
  return `/device?d=${encodeURIComponent(d.id)}${lineFault(d) ? "&tab=calls" : ""}`;
}

// sendState tells whether a card can send right now, and why not.
export function sendState(d: DeviceStatus | undefined): { ok: boolean; reason: string } {
  if (!d) return { ok: false, reason: "这张卡已移除" };
  if (d.online && d.connected && d.enabled && d.modem.sim === "READY" && d.modem.functionality !== 4 && d.smsReady) {
    const reason = lineFault(d) || (d.voice.using === "host" && d.voice.state === "down" ? deviceHealth(d).label : "");
    return { ok: !reason, reason };
  }
  return { ok: false, reason: deviceHealth(d).label };
}

// callProblem says why a card cannot call right now; empty when it can.
export function callProblem(d: DeviceStatus | undefined): string {
  if (!d) return "没有可用的 SIM 卡";
  if (!d.enabled) return "这张卡停用了，打不出去";
  if (!d.online || !d.connected) return "这张卡没连上，打不出去";
  if (d.modem.sim === "SIM PIN") return "这张卡要先输 PIN 解锁";
  if (d.modem.sim === "SIM PUK") return "SIM 卡锁住了，要用 PUK 解锁";
  if (d.modem.sim === "NOT INSERTED") return "没插 SIM 卡";
  if (d.modem.functionality === 4) return "开着飞行模式，打不出去";
  if (d.modem.sim !== "READY") return "这张卡还没准备好";
  if (d.voice.state === "switching") return "正在切换线路，打不出去";
  if (!d.modem.registered) return "无服务，打不出去";
  // The module may still place a call over 2G without its VoLTE.
  const fault = d.voice.using === "host" ? lineFault(d) : "";
  return fault && `${fault}，打不出去`;
}

// CardColor tells SIM cards apart at a glance; classes are listed in full so
// the build keeps them.
export interface CardColor {
  disc: string;
  line: string; // the outline of a .sim
}

const palette: CardColor[] = [
  { disc: "bg-card-1", line: "[--sim-line:var(--card-1)]" },
  { disc: "bg-card-2", line: "[--sim-line:var(--card-2)]" },
  { disc: "bg-card-3", line: "[--sim-line:var(--card-3)]" },
  { disc: "bg-card-4", line: "[--sim-line:var(--card-4)]" },
];

// cardMark is a card's number and colour. Both follow the gateway's order, as
// in the iPhone app, so a card looks the same in both places.
export function cardMark(status: Status | undefined, id: string): { number: number; color: CardColor } | null {
  const i = knownDevices(status).findIndex((d) => d.id === id);
  return i < 0 ? null : { number: i + 1, color: palette[i % palette.length] };
}
