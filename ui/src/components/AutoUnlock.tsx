import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type DeviceStatus, type SIMSettings } from "../lib/api";
import { usePrefs } from "../lib/prefs";
import { Alert, Button, Field, PinInput, Spinner, Switch, useToast } from "./ui";

// AutoUnlock edits one device's saved SIM PIN and automatic unlocking.
export function AutoUnlock({ d }: { d: DeviceStatus }) {
  const toast = useToast();
  const qc = useQueryClient();
  const key = ["sim-settings", d.id];
  const { data: sim } = useQuery({ queryKey: key, queryFn: () => api.get<SIMSettings>(`/api/devices/${encodeURIComponent(d.id)}/sim-settings`) });
  const [pin, setPin] = useState("");
  const [busy, setBusy] = useState(false);

  const save = async (body: { autoUnlock: boolean; pin?: string | null }, done: string) => {
    setBusy(true);
    try {
      const next = await api.put<SIMSettings>(`/api/devices/${encodeURIComponent(d.id)}/sim-settings`, body);
      qc.setQueryData(key, next);
      qc.invalidateQueries({ queryKey: ["status"] });
      toast.ok(`${d.name}：${done}`);
      setPin("");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  if (!sim) return <Spinner />;
  if (d.modem.pinLock === 0 && !sim.hasPin) return <p className="text-[13px] text-muted">这张卡没开 PIN 锁，用不着设</p>;
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between gap-4">
        <p className="text-sm">{sim.hasPin ? "用保存的 PIN 自动解锁" : "先保存 PIN 才能打开"}</p>
        <Switch checked={sim.autoUnlock} disabled={busy || (!sim.hasPin && !sim.autoUnlock)} onChange={(v) => save({ autoUnlock: v }, v ? "已开启自动解锁" : "已关闭自动解锁")} label={`${d.name} 自动解锁`} />
      </div>
      <Field label={sim.hasPin ? "更换保存的 PIN" : "保存 PIN"} hint="加密存在本机，页面上不会显示。3 次机会都在时才会自动试，错一次就停，不会锁卡。">
        <div className="flex gap-2">
          <PinInput value={pin} onChange={setPin} placeholder="4～8 位数字" />
          <Button disabled={pin.length < 4 || busy} onClick={() => save({ autoUnlock: true, pin }, "PIN 已保存，自动解锁已开启")}>
            保存
          </Button>
          {sim.hasPin && (
            <Button variant="danger" className="px-3" disabled={busy} onClick={() => save({ autoUnlock: false, pin: "" }, "已删除保存的 PIN")}>
              删除
            </Button>
          )}
        </div>
      </Field>
      {d.pinBlocked && (
        <Alert tone="warn" title="自动解锁停了">
          上次自动输 PIN 没成功，怕锁卡所以不再试。保存新的 PIN 或手动解锁就会恢复。
        </Alert>
      )}
    </div>
  );
}

// PinFlagsNote tells who runs the gateway by hand what overrides a saved PIN.
export function PinFlagsNote() {
  const { pro } = usePrefs();
  if (!pro) return null;
  return (
    <p className="mt-3 text-[13px] leading-relaxed text-muted">
      命令行参数 <code className="font-mono text-xs">-sim-pin-file</code>、<code className="font-mono text-xs">-sim-pin-keychain</code> 和环境变量 <code className="font-mono text-xs">HAOBOT_SIM_PIN</code> 对所有设备生效，优先于这里。
    </p>
  );
}
