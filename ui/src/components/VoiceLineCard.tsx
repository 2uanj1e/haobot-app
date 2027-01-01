import clsx from "clsx";
import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Loader2 } from "lucide-react";
import { api, type DeviceStatus, type VoiceLine } from "../lib/api";
import { ago } from "../lib/format";
import { lineName, voiceState } from "../lib/devices";
import { Button, Card, CardBody, CardHeader, ConfirmModal, Radio, toneText, useToast } from "./ui";

const lines: { id: VoiceLine; hint: string }[] = [
  { id: "host", hint: "声音更清楚" },
  { id: "module", hint: "主机登记不上时先用它" },
];

const cost: Record<VoiceLine, string> = {
  host: "模组要重启一次，这张卡约 30 秒收不到电话和短信；主机登记还要一两分钟，这段时间电话也打不进来。",
  module: "模组要重启一次，这张卡约 30 秒收不到电话和短信。",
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

  return (
    <Card>
      <CardHeader title="电话由谁接打" />
      <CardBody className="pt-2">
        {now.tone !== "ok" && (
          <div role="status" className="flex items-center gap-3 py-2">
            <div className="min-w-0 flex-1">
              <p className={clsx("flex items-center gap-2 text-sm font-medium", toneText[now.tone])}>
                {now.tone === "info" && <Loader2 className="size-4 shrink-0 animate-spin" />}
                {now.text}
              </p>
              {v.since && <p className="text-[13px] text-muted">{ago(v.since)}开始的</p>}
            </div>
            {/* A line of the host that did not register starts afresh; otherwise the module has to restart. */}
            {v.retry && v.line && (
              <Button size="sm" disabled={blocked} onClick={() => v.line && (v.using === "host" ? change(v.line) : setConfirm(v.line))}>
                再试一次
              </Button>
            )}
          </div>
        )}
        <div role="radiogroup" aria-label="通话线路" className="divide-y divide-line">
          {lines.map((l) => {
            const on = l.id === v.line;
            return (
              <button key={l.id} type="button" role="radio" aria-checked={on} disabled={!on && blocked} onClick={() => !on && setConfirm(l.id)} className="group flex w-full items-center gap-3 py-3 text-left disabled:opacity-50">
                <Radio on={on} />
                <span className="text-[15px] font-medium group-enabled:group-hover:text-accent">{lineName[l.id]}</span>
                <span className="ml-auto text-[13px] text-muted">{l.hint}</span>
              </button>
            );
          })}
        </div>
        {v.blocked && <p className="pt-1 text-[13px] text-muted">{v.blocked}。</p>}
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
