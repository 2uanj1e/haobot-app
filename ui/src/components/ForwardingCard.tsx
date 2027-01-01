import { useState, type FormEvent } from "react";
import { api, type DeviceStatus, type Forwarding } from "../lib/api";
import { phoneNumber } from "../lib/format";
import { Alert, Button, Card, CardBody, CardHeader, Input, Modal, Switch, useToast } from "./ui";

// names say when each reason applies, as the app does. The gateway's own names
// are the carriers' terms.
const names = ["所有来电", "占线时", "没人接时", "打不通时"];

// ForwardingCard reads and sets call forwarding on the network. Queries go
// to the carrier and take a few seconds, so they only run on request.
export function ForwardingCard({ d }: { d: DeviceStatus }) {
  const toast = useToast();
  const [items, setItems] = useState<Forwarding[] | null>(null);
  const [editing, setEditing] = useState<Forwarding | null>(null);
  const [busy, setBusy] = useState<number | "load" | null>(null);
  const [error, setError] = useState("");
  const base = `/api/devices/${encodeURIComponent(d.id)}/forwarding`;

  const load = async () => {
    setBusy("load");
    setError("");
    try {
      const r = await api.get<{ items: Forwarding[] }>(base);
      setItems(r.items);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const save = async (f: Forwarding, enabled: boolean, number = "") => {
    setBusy(f.reason);
    try {
      await api.put(base, { reason: f.reason, enabled, number });
      toast.ok(`${names[f.reason]}：${!enabled ? "转移已关闭" : f.enabled ? "号码换好了" : "转移已打开"}`);
      setEditing(null);
      setItems((list) => list && list.map((x) => (x.reason === f.reason ? { ...x, enabled, number } : x)));
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  return (
    <Card>
      <CardHeader
        title="呼叫转移"
        action={
          <Button size="sm" variant={items ? "ghost" : "secondary"} className={items ? "-mr-3" : undefined} loading={busy === "load"} disabled={!d.connected} onClick={load}>
            {items ? "刷新" : "查一下现在的设置"}
          </Button>
        }
      />
      <CardBody className="space-y-3">
        {error && (
          <Alert tone="warn" title="没查到">
            {error}。有的运营商不让模组设置呼叫转移，可以把卡插进手机拨 **21*号码#，或打客服电话。
          </Alert>
        )}
        {!items && busy === "load" && (
          <p role="status" className="text-[15px]">
            正在问运营商，要等一会儿
          </p>
        )}
        {items && (
          <ul className="divide-y divide-line">
            {items.map((f) => (
              <li key={f.reason} className="flex min-h-14 items-center gap-4 py-2">
                <div className="min-w-0 flex-1">
                  <p className="text-[15px]">{names[f.reason]}</p>
                  {f.enabled && (
                    <button type="button" disabled={busy !== null} onClick={() => setEditing(f)} className="text-[13px] text-accent tabular-nums hover:underline disabled:opacity-50">
                      {f.number ? `转到 ${phoneNumber(f.number)}` : "换号码"}
                    </button>
                  )}
                </div>
                <Switch checked={f.enabled} disabled={busy !== null} onChange={(on) => (on ? setEditing(f) : save(f, false))} label={names[f.reason]} />
              </li>
            ))}
          </ul>
        )}
        <p className="text-[13px] text-muted">转出去的电话，运营商按呼出收费。查询和设置可能用到这张卡的流量。</p>
      </CardBody>
      {editing && <NumberModal f={editing} busy={busy !== null} onClose={() => setEditing(null)} onSave={(number) => save(editing, true, number)} />}
    </Card>
  );
}

// NumberModal asks where the calls go, to turn forwarding on or to change it.
function NumberModal({ f, busy, onClose, onSave }: { f: Forwarding; busy: boolean; onClose: () => void; onSave: (number: string) => void }) {
  const [number, setNumber] = useState(f.number);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (number.trim() && !busy) onSave(number.trim());
  };
  return (
    <Modal
      open
      onClose={onClose}
      title="转到哪个号码？"
      description={names[f.reason]}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button type="submit" form="forward-to" variant="primary" loading={busy} disabled={!number.trim()}>
            {f.enabled ? "保存" : "打开"}
          </Button>
        </>
      }
    >
      <form id="forward-to" onSubmit={submit}>
        <Input value={number} onChange={(e) => setNumber(e.target.value)} inputMode="tel" autoComplete="tel" aria-label="号码" className="tabular-nums" />
      </form>
    </Modal>
  );
}
