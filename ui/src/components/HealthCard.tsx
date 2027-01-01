import clsx from "clsx";
import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Loader2 } from "lucide-react";
import { api, type DeviceStatus, type Status } from "../lib/api";
import { ago, dateTime } from "../lib/format";
import { knownDevices } from "../lib/devices";
import { usePrefs } from "../lib/prefs";
import { CardDot } from "./DeviceIdentity";
import { Alert, Button, Card, Field, Input, Modal, Switch, toneText, useToast } from "./ui";

// HealthCard shows heartbeat, network watchdog, automatic recovery and the
// manual send-and-receive self-test of one device.
export function HealthCard({ d, status }: { d: DeviceStatus; status: Status }) {
  const h = d.health;
  const { pro } = usePrefs();
  const toast = useToast();
  const qc = useQueryClient();
  const [testing, setTesting] = useState(false);
  const [busy, setBusy] = useState(false);
  const live = d.online && d.connected;
  // A lost connection and a suspension have a notice of their own.
  const trouble = live && !h.suspended && h.level !== "ok";

  const setRecovery = async (enabled: boolean) => {
    setBusy(true);
    try {
      await api.put(`/api/devices/${encodeURIComponent(d.id)}/recovery`, { enabled });
      toast.ok(enabled ? "自动修复已打开" : "自动修复已关闭");
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const st = h.selfTest;
  const searching = h.unregisteredSince && h.autoRecover && Date.now() - new Date(h.unregisteredSince).getTime() < 600000;

  return (
    <Card className="divide-y divide-line px-5">
      {(trouble || (pro && live && !h.suspended)) && (
        <div className="py-4 text-[13px] text-muted tabular-nums">
          {trouble && (
            <>
              <p className={clsx("text-[17px] font-semibold tracking-tight", toneText[h.level])}>{h.summary}</p>
              {h.pingFailures > 0 && (
                <p>
                  连续 {h.pingFailures} 次没回应，满 3 次算卡死
                </p>
              )}
              {h.unregisteredSince && (
                <p>
                  {ago(h.unregisteredSince)}断的网{searching && "，满 10 分钟会重新找网络"}
                </p>
              )}
            </>
          )}
          {pro && <p>{h.lastPing ? `${ago(h.lastPing)}检查过，${h.pingLatencyMs} 毫秒回应` : "还没检查过"}</p>}
        </div>
      )}

      {h.suspended && (
        <div className="py-4">
          <Alert
            tone="bad"
            title="1 小时内重启了 3 次还没好，不再自动重启"
            action={
              <Button size="sm" variant="primary" loading={busy} onClick={() => setRecovery(true)}>
                继续自动修复
              </Button>
            }
          >
            先检查 SIM 卡是不是欠费、天线和供电是否正常
          </Alert>
        </div>
      )}

      <div className="flex items-center justify-between gap-4 py-3.5">
        <div>
          <p className="text-[15px] font-medium">卡死时自动修复</p>
          <p className="text-[13px] text-muted">先重连，不行就重启，每小时最多 3 次</p>
        </div>
        <Switch checked={h.autoRecover} disabled={busy || !d.id} onChange={setRecovery} label="卡死时自动修复" />
      </div>

      <div className="flex items-center justify-between gap-4 py-3.5">
        <div className="min-w-0">
          <p className="text-[15px] font-medium">试发一条短信</p>
          {st ? (
            <p className={clsx("flex items-center gap-1.5 text-[13px]", st.state === "failed" ? "text-bad" : "text-muted")} title={`${dateTime(st.startedAt)}，发往 ${st.to}`}>
              {st.state === "running" && <Loader2 className="size-3.5 shrink-0 animate-spin" />}
              {st.state === "running" ? `发给 ${st.to} 了，等它回来，最多 3 分钟` : `${ago(st.startedAt)}：${st.detail}`}
            </p>
          ) : (
            <p className="text-[13px] text-muted">能查出欠费和停机</p>
          )}
        </div>
        <Button size="sm" disabled={!live || st?.state === "running"} onClick={() => setTesting(true)}>
          试一下
        </Button>
      </div>

      {h.recoveries.length > 0 && (
        <div className="py-3.5">
          <p className="text-[15px] font-medium">最近自动修复过</p>
          <ol className="mt-1.5 space-y-1.5">
            {h.recoveries.map((r, i) => (
              <li key={i} className="flex items-baseline gap-3 text-[13px]">
                <span className="w-20 shrink-0 text-subtle" title={dateTime(r.at)}>
                  {ago(r.at)}
                </span>
                <span className="min-w-0">
                  {r.action}
                  <span className="text-muted">，因为{r.reason}</span>
                  {r.error && <span className="text-bad">，没成功：{r.error}</span>}
                </span>
              </li>
            ))}
          </ol>
        </div>
      )}
      {testing && <SelfTestModal d={d} status={status} onClose={() => setTesting(false)} />}
    </Card>
  );
}

function SelfTestModal({ d, status, onClose }: { d: DeviceStatus; status: Status; onClose: () => void }) {
  const toast = useToast();
  const qc = useQueryClient();
  const [to, setTo] = useState(d.health.selfTestTarget || d.identity.number);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const others = knownDevices(status).filter((x) => x.id !== d.id && x.identity.number);

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      await api.post(`/api/devices/${encodeURIComponent(d.id)}/selftest`, { to });
      toast.info("已经发出，等它回来");
      qc.invalidateQueries({ queryKey: ["status"] });
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={`用“${d.name}”试发一条短信`}
      description="按一条普通短信计费，一般 0.1 元。收到后会自动删掉。"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" loading={busy} disabled={!/^\+?[0-9 -]{5,24}$/.test(to.trim())} onClick={start}>
            发送
          </Button>
        </>
      }
    >
      <Field label="发给" hint={d.identity.number ? undefined : "这张卡没存自己的号码，请填上"}>
        <Input value={to} onChange={(e) => setTo(e.target.value)} inputMode="tel" className="tabular-nums" />
      </Field>
      {others.length > 0 && (
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-[13px]">
          {[...(d.identity.number ? [d] : []), ...others].map((x) => (
            <button key={x.id} type="button" onClick={() => setTo(x.identity.number)} className="flex items-center gap-1.5 text-accent hover:underline">
              <CardDot id={x.id} size="sm" />
              {x.id === d.id ? "发给自己" : `发给${x.name}`}
            </button>
          ))}
        </div>
      )}
      {error && <p className="text-sm text-bad">{error}</p>}
    </Modal>
  );
}
