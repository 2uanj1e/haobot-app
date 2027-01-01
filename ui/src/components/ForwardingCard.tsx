import { useState } from "react";
import { api, type DeviceStatus, type Forwarding } from "../lib/api";
import { Alert, Button, Card, CardBody, CardHeader, Input, Switch, useToast } from "./ui";

// ForwardingCard reads and sets call forwarding on the network. Queries go
// to the carrier and take a few seconds, so they only run on request.
export function ForwardingCard({ d }: { d: DeviceStatus }) {
  const toast = useToast();
  const [items, setItems] = useState<Forwarding[] | null>(null);
  const [numbers, setNumbers] = useState<Record<number, string>>({});
  const [busy, setBusy] = useState<number | "load" | null>(null);
  const [error, setError] = useState("");
  const base = `/api/devices/${encodeURIComponent(d.id)}/forwarding`;

  const load = async () => {
    setBusy("load");
    setError("");
    try {
      const r = await api.get<{ items: Forwarding[] }>(base);
      setItems(r.items);
      setNumbers(Object.fromEntries(r.items.map((f) => [f.reason, f.number])));
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const save = async (f: Forwarding, enabled: boolean) => {
    setBusy(f.reason);
    try {
      await api.put(base, { reason: f.reason, enabled, number: numbers[f.reason] ?? "" });
      toast.ok(enabled ? `${f.name}已设置` : `${f.name}已关闭`);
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
          <Button size="sm" variant={items ? "ghost" : "secondary"} loading={busy === "load"} disabled={!d.connected} onClick={load}>
            {items ? "刷新" : "问运营商"}
          </Button>
        }
      />
      <CardBody className="pt-1">
        {error && (
          <Alert tone="warn" title="没查到">
            {error}。有的运营商不让模组设置呼叫转移，可以把卡插进手机拨 **21*号码#，或打客服电话。
          </Alert>
        )}
        {!items && !error && <p className="text-[13px] text-muted">号小助断电断网时也有效</p>}
        <ul className="divide-y divide-line">
          {items?.map((f) => (
            <li key={f.reason} className="flex flex-wrap items-center gap-3 py-2.5">
              <span className="w-24 shrink-0 text-[15px]">{f.name}</span>
              <Input value={numbers[f.reason] ?? ""} onChange={(e) => setNumbers({ ...numbers, [f.reason]: e.target.value })} placeholder="转到的号码" aria-label={`${f.name}转到的号码`} inputMode="tel" className="min-w-32 flex-1 tabular-nums" />
              <Switch checked={f.enabled} disabled={busy !== null || (!f.enabled && !(numbers[f.reason] ?? "").trim())} onChange={(v) => save(f, v)} label={f.name} />
            </li>
          ))}
        </ul>
      </CardBody>
    </Card>
  );
}
