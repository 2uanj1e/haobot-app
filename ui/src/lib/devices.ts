import type { DeviceStatus, DeviceVoice, Status, VoiceLine } from "./api";
import type { Tone } from "./format";

// deviceHealth summarises one device for dots and badges.
export function deviceHealth(d: DeviceStatus): { tone: Tone; label: string } {
  if (!d.online) return { tone: "muted", label: "离线" };
  if (!d.connected) return { tone: "bad", label: "未连接" };
  if (!d.enabled) return { tone: "muted", label: "已停用" };
  if (d.modem.sim === "SIM PIN") return { tone: "warn", label: "需要 PIN" };
  if (d.modem.sim === "SIM PUK") return { tone: "bad", label: "SIM 已锁" };
  if (d.modem.sim === "NOT INSERTED") return { tone: "bad", label: "未插卡" };
  if (d.modem.functionality === 4) return { tone: "warn", label: "飞行模式" };
  if (d.health.level === "bad") return { tone: "bad", label: d.health.suspended ? "需要人工处理" : d.health.pingFailures >= 2 ? "疑似卡死" : "自检未通过" };
  if (!d.smsReady) return { tone: "warn", label: "准备中" };
  if (!d.modem.registered) return { tone: "warn", label: "未注册网络" };
  const voice = voiceState(d.voice);
  if (d.voice.state !== "ok" || d.voice.using !== d.voice.line) return { tone: voice.tone, label: voice.label };
  if (d.health.level === "warn") return { tone: "warn", label: "需要留意" };
  return { tone: "ok", label: "正常" };
}

export const lineName: Record<VoiceLine | "", string> = { host: "走主机", module: "走模组", "": "" };

// voiceState says in words whether calls can come in on a device.
export function voiceState(v: DeviceVoice): { tone: Tone; label: string; text: string } {
  switch (v.state) {
    case "ok":
      if (v.using !== v.line) return { tone: "warn", label: "暂走模组", text: v.detail };
      if (v.detail) return { tone: "warn", label: "留意", text: v.detail };
      return { tone: "ok", label: "正常", text: v.line === "host" ? "主机已经登记，电话由主机接打" : "电话由模组接打" };
    case "switching":
      return { tone: "info", label: "切换中", text: `正在改成${lineName[v.line]}，一般要一两分钟（${v.detail}）` };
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

export function deviceName(status: Status | undefined, id: string): string {
  return status?.devices.find((d) => d.id === id)?.name ?? (id ? `设备 ${id.slice(-4)}` : "未知设备");
}

// canSend tells whether a device can send right now, and why not.
export function sendState(d: DeviceStatus | undefined): { ok: boolean; reason: string } {
  if (!d) return { ok: false, reason: "设备不存在" };
  if (!d.online || !d.connected) return { ok: false, reason: "设备未连接" };
  if (!d.enabled) return { ok: false, reason: "设备已停用" };
  if (d.modem.sim !== "READY" || !d.smsReady) return { ok: false, reason: "SIM 卡未就绪" };
  return { ok: true, reason: "" };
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

// deviceSubtitle identifies a device by number, or by IMEI when the SIM
// does not report its number.
export function deviceSubtitle(d: DeviceStatus): string {
  const imei = d.imei || d.id;
  return d.identity.number || (imei ? `IMEI ··${imei.slice(-4)}` : "");
}
