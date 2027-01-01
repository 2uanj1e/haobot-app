import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type DeviceStatus, type SIMSettings } from "../lib/api";
import { usePrefs } from "../lib/prefs";
import { Alert, Button, ConfirmModal, Field, LoadError, PinInput, Spinner, Switch, useToast } from "./ui";

const settingsKey = (id: string) => ["sim-settings", id];

// useSimSettings tells whether a card's PIN is saved, and used at start.
export function useSimSettings(id: string, enabled = true) {
  return useQuery({ queryKey: settingsKey(id), queryFn: () => api.get<SIMSettings>(`/api/devices/${encodeURIComponent(id)}/sim-settings`), enabled });
}

// AutoUnlock edits one device's saved SIM PIN and automatic unlocking.
export function AutoUnlock({ d }: { d: DeviceStatus }) {
  const toast = useToast();
  const qc = useQueryClient();
  const settings = useSimSettings(d.id);
  const sim = settings.data;
  const [pin, setPin] = useState("");
  const [busy, setBusy] = useState(false);
  const [removing, setRemoving] = useState(false);

  const save = async (body: { autoUnlock: boolean; pin?: string | null }, done: string) => {
    setBusy(true);
    try {
      const next = await api.put<SIMSettings>(`/api/devices/${encodeURIComponent(d.id)}/sim-settings`, body);
      qc.setQueryData(settingsKey(d.id), next);
      qc.invalidateQueries({ queryKey: ["status"] });
      toast.ok(`${d.name}：${done}`);
      setPin("");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  if (!sim) return settings.isError ? <LoadError query={settings} /> : <Spinner />;
  // The lock is not known while the card waits for its PIN.
  if (d.modem.pinLock === 0 && !sim.hasPin && !/^SIM P[IU][NK]$/.test(d.modem.sim)) return <p className="text-[13px] text-muted">没开 PIN 锁，不用设</p>;
  return (
    <div className="space-y-3">
      {(sim.hasPin || sim.autoUnlock) && (
        <div className="flex items-center justify-between gap-4">
          <p className="text-sm">用保存的 PIN 自动解锁</p>
          <Switch checked={sim.autoUnlock} disabled={busy} onChange={(v) => save({ autoUnlock: v }, v ? "已开启自动解锁" : "已关闭自动解锁")} label={`${d.name} 自动解锁`} />
        </div>
      )}
      <Field label={sim.hasPin ? "更换保存的 PIN" : "SIM 卡的 PIN"} hint="加密保存，页面上不会显示。只自动试一次，错了就停，不会锁卡。">
        <div className="flex gap-2">
          <PinInput value={pin} onChange={setPin} placeholder="4～8 位数字" />
          <Button disabled={pin.length < 4 || busy} onClick={() => save({ autoUnlock: true, pin }, "PIN 已保存，自动解锁已开启")}>
            保存
          </Button>
        </div>
      </Field>
      {sim.hasPin && (
        <Button size="sm" variant="danger" className="-ml-3" disabled={busy} onClick={() => setRemoving(true)}>
          删除保存的 PIN
        </Button>
      )}
      {d.pinBlocked && (
        <Alert tone="warn" title="自动解锁停了">
          上次自动输 PIN 没成功，怕锁卡所以不再试。保存新的 PIN 或手动解锁就会恢复。
        </Alert>
      )}
      <ConfirmModal
        open={removing}
        onClose={() => setRemoving(false)}
        danger
        loading={busy}
        title="删除保存的 PIN？"
        description={d.modem.pinLock !== 0 && "下次重启要手动输 PIN，输之前收不到短信和电话"}
        confirmLabel="删除"
        onConfirm={async () => {
          await save({ autoUnlock: false, pin: "" }, "已删除保存的 PIN");
          setRemoving(false);
        }}
      />
    </div>
  );
}

// PinFlagsNote tells who runs the gateway by hand what overrides a saved PIN.
export function PinFlagsNote() {
  const { pro } = usePrefs();
  if (!pro) return null;
  return (
    <p className="mt-3 text-[13px] leading-relaxed text-muted">
      命令行参数 <code className="font-mono text-xs">-sim-pin-file</code>、<code className="font-mono text-xs">-sim-pin-keychain</code> 和环境变量 <code className="font-mono text-xs">HAOBOT_SIM_PIN</code> 对所有卡生效，优先于这里
    </p>
  );
}
