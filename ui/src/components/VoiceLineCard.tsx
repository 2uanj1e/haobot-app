import clsx from "clsx";
import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, CheckCircle2, Cpu, Loader2, Phone, PhoneOff, RotateCcw, Server } from "lucide-react";
import { api, type DeviceStatus, type VoiceLine } from "../lib/api";
import { ago } from "../lib/format";
import { lineName, voiceState } from "../lib/devices";
import { Badge, Button, Card, CardBody, CardHeader, ConfirmModal, useToast } from "./ui";

const lines: { id: VoiceLine; icon: typeof Cpu; hint: string }[] = [
  { id: "host", icon: Server, hint: "主机自己向运营商登记，模组只管上网。声音更清楚。" },
  { id: "module", icon: Cpu, hint: "用模组自带的 VoLTE 接打电话。主机登记不上时可以先用它。" },
];

const cost: Record<VoiceLine, string> = {
  host: "模组会重启一次，这张卡大约 30 秒收不到电话和短信；之后主机还要一两分钟登记，这段时间电话也打不进来。",
  module: "模组会重启一次，这张卡大约 30 秒收不到电话和短信，之后电话由模组接打。",
};

// VoiceLineCard shows which way a device's calls go, whether they can come
// in, and switches it.
export function VoiceLineCard({ d }: { d: DeviceStatus }) {
  const v = d.voice;
  const now = voiceState(v);
  const toast = useToast();
  const qc = useQueryClient();
  const [confirm, setConfirm] = useState<VoiceLine | null>(null);
  const [busy, setBusy] = useState(false);
  const blocked = v.blocked !== "" || busy;

  const change = async (line: VoiceLine) => {
    setBusy(true);
    try {
      await api.put(`/api/devices/${encodeURIComponent(d.id)}/voice-line`, { line });
      toast.ok(line === v.line ? "正在重试" : `正在改成${lineName[line]}`);
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
      setConfirm(null);
    }
  };

  const StateIcon = { ok: CheckCircle2, info: Loader2, warn: AlertTriangle, bad: PhoneOff, muted: PhoneOff }[now.tone];
  return (
    <Card glow={now.tone === "bad"}>
      <CardHeader icon={Phone} title="通话线路" subtitle="这张卡的电话由主机接打，还是由模组接打" action={<Badge tone={now.tone}>{now.label}</Badge>} />
      <CardBody className="space-y-4 pt-3">
        <div
          role="status"
          className={clsx(
            "flex items-start gap-3 rounded-2xl px-4 py-3 ring-1",
            { ok: "bg-ok/8 ring-ok/20", info: "bg-info/8 ring-info/20", warn: "bg-warn/8 ring-warn/20", bad: "bg-bad/8 ring-bad/20", muted: "bg-panel-2 ring-line" }[now.tone],
          )}
        >
          <StateIcon className={clsx("mt-0.5 size-5 shrink-0", now.tone === "info" && "animate-spin", { ok: "text-ok", info: "text-info", warn: "text-warn", bad: "text-bad", muted: "text-muted" }[now.tone])} />
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium">{now.text}</p>
            {v.since && <p className="mt-0.5 text-xs text-muted">{ago(v.since)}开始的</p>}
          </div>
          {/* A line of the host that did not register starts afresh; otherwise the module has to restart. */}
          {v.retry && v.line && (
            <Button size="sm" icon={RotateCcw} disabled={blocked} onClick={() => v.line && (v.using === "host" ? change(v.line) : setConfirm(v.line))}>
              再试一次
            </Button>
          )}
        </div>
        <div role="radiogroup" aria-label="通话线路" className="grid gap-2">
          {lines.map((l) => {
            const on = l.id === v.line;
            return (
              <button
                key={l.id}
                type="button"
                role="radio"
                aria-checked={on}
                disabled={!on && blocked}
                onClick={() => !on && setConfirm(l.id)}
                className={clsx(
                  "flex items-start gap-3 rounded-2xl px-4 py-3.5 text-left ring-1 transition disabled:opacity-50",
                  on ? "bg-accent/8 ring-accent/40" : "bg-panel-2 ring-line hover:ring-line-strong",
                )}
              >
                <l.icon className={clsx("mt-0.5 size-5 shrink-0", on ? "text-accent" : "text-muted")} />
                <span className="min-w-0 flex-1">
                  <span className="block text-sm font-medium">{lineName[l.id]}</span>
                  <span className="block text-xs text-muted">{l.hint}</span>
                </span>
                {on && <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-accent" />}
              </button>
            );
          })}
        </div>
        <p className="text-xs text-muted">{v.blocked ? `${v.blocked}。` : "每次切换模组都要重启一次，会断开大约 30 秒。"}</p>
      </CardBody>
      <ConfirmModal
        open={confirm !== null}
        onClose={() => setConfirm(null)}
        loading={busy}
        title={`${confirm === v.line ? "再试一次" : "改成"}${lineName[confirm ?? ""]}？`}
        description={confirm ? cost[confirm] : ""}
        confirmLabel={confirm === v.line ? "再试一次" : "切换"}
        onConfirm={() => confirm && change(confirm)}
      />
    </Card>
  );
}
