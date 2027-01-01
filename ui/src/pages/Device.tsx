import { useRef, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router-dom";
import clsx from "clsx";
import { useQueryClient } from "@tanstack/react-query";
import { Loader2, Pencil, Usb } from "lucide-react";
import { api, type DeviceStatus } from "../lib/api";
import { cardMark, inService, restarting, voiceState } from "../lib/devices";
import { useStatus } from "../lib/hooks";
import { ago, generation, operatorName, phoneNumber, radioLabel, signal, simLabel, type Tone } from "../lib/format";
import { usePrefs } from "../lib/prefs";
import { Alert, Button, Card, CardBody, CardHeader, ConfirmModal, Dot, Empty, IconButton, Input, KV, LoadError, Segmented, Spinner, Switch, toneText, useToast } from "../components/ui";
import { Meter, Scale, SignalBars } from "../components/Visuals";
import { SimDialogs, type SimDialog } from "../components/SimDialogs";
import { HealthCard } from "../components/HealthCard";
import { ForwardingCard } from "../components/ForwardingCard";
import { VoiceLineCard } from "../components/VoiceLineCard";
import { CardDot, HealthText } from "../components/DeviceIdentity";
import { AutoUnlock, PinFlagsNote, useSimSettings } from "../components/AutoUnlock";

type DeviceTab = "status" | "sim" | "calls" | "maintain";

const deviceTabs: { id: DeviceTab; label: string }[] = [
  { id: "status", label: "状态" },
  { id: "sim", label: "PIN 和号码" },
  { id: "calls", label: "通话" },
  { id: "maintain", label: "维护" },
];

export function Device() {
  const gateway = useStatus();
  const { data: status } = gateway;
  const { pro } = usePrefs();
  const [params, setParams] = useSearchParams();
  if (!status) {
    if (gateway.isError) return <LoadError query={gateway} page />;
    return (
      <div className="flex h-64 items-center justify-center">
        <Spinner />
      </div>
    );
  }
  const devices = status.devices.filter((x) => x.id);
  const pending = status.devices.filter((x) => !x.id);
  const d = devices.find((x) => x.id === params.get("d")) ?? devices[0];
  const tabs = deviceTabs.filter((t) => pro || t.id !== "maintain");
  const tab = tabs.find((t) => t.id === params.get("tab"))?.id ?? "status";
  const select = (id: string, next: DeviceTab = tab) => setParams({ d: id, tab: next }, { replace: true });
  const multi = devices.length > 1 || pending.length > 0;

  return (
    <div className="space-y-5">
      <h1 className="text-[28px] font-semibold tracking-tight">SIM 卡</h1>
      {!d ? (
        <Card>
          <Empty icon={Usb} title={pending.length > 0 ? "正在连接新模组…" : "还没有找到模组"}>
            {pending.length > 0 ? <span className="font-mono text-xs">{pending.map((x) => x.endpoint).join("、")}</span> : "用 USB 插上模组，几秒后会出现在这里"}
          </Empty>
        </Card>
      ) : (
        <>
          {multi && <DevicePicker devices={devices} pending={pending} selected={d.id} onSelect={(id) => select(id)} />}
          <div key={d.id} className="min-w-0 space-y-5">
            {/* The picker, or a notice below, says the same. */}
            <DeviceHeader d={d} health={!multi && d.online && d.connected} />
            {status.orphans > 0 && <OrphansAlert d={d} count={status.orphans} several={devices.length > 1} />}
            {/* The tab with the line says it too. */}
            {restarting(d) && tab !== "calls" && <Alert tone="info" title={voiceState(d.voice).text} />}
            {!d.online && !restarting(d) && (
              <Alert tone="muted" title={`没找到模组，最后在线 ${ago(d.lastSeen)}`}>
                插回模组会自动连上
              </Alert>
            )}
            {d.online && !d.connected && !restarting(d) && (
              <Alert tone="bad" title="模组断开了，正在重连">
                下面的信息可能过期了。{d.lastError && `（${d.lastError}）`}
              </Alert>
            )}
            <nav aria-label="这张卡的设置" className="flex gap-6 border-b border-line">
              {tabs.map((t) => (
                <button
                  key={t.id}
                  type="button"
                  aria-current={tab === t.id ? "page" : undefined}
                  onClick={() => select(d.id, t.id)}
                  className={clsx("-mb-px flex items-center gap-1.5 border-b-2 pb-2 text-[15px] transition", tab === t.id ? "border-fg font-medium text-fg" : "border-transparent text-muted hover:text-fg")}
                >
                  {t.label}
                  {t.id === "sim" && d.modem.sim !== "READY" && d.online && <Dot tone={simLabel(d.modem.sim).tone} />}
                </button>
              ))}
            </nav>
            {tab === "status" && (
              <>
                {d.online && <HealthCard d={d} status={status} />}
                {d.online && <PowerCard d={d} />}
                <InfoCard d={d} />
                {pro && d.online && <LteCard d={d} />}
              </>
            )}
            {tab === "sim" && (
              <div className="grid gap-5 lg:grid-cols-2 lg:items-start">
                {d.online && <SimCard d={d} />}
                <Card>
                  <CardHeader title="开机自动解锁" />
                  <CardBody>
                    <AutoUnlock d={d} />
                    <PinFlagsNote />
                  </CardBody>
                </Card>
              </div>
            )}
            {tab === "calls" &&
              (d.online || restarting(d) ? (
                <div className="grid gap-5 lg:grid-cols-2 lg:items-start">
                  <VoiceLineCard d={d} />
                  <ForwardingCard d={d} />
                </div>
              ) : (
                <Empty icon={Usb} title="插回模组才能改通话设置" />
              ))}
            {tab === "maintain" && (
              <>
                <ScanModeCard d={d} scanModes={status.scanModes} />
                <ConsoleCard d={d} />
              </>
            )}
          </div>
        </>
      )}
    </div>
  );
}

// DevicePicker lays the SIM cards out to pick one, in a row that scrolls on
// phones.
function DevicePicker({ devices, pending, selected, onSelect }: { devices: DeviceStatus[]; pending: DeviceStatus[]; selected: string; onSelect: (id: string) => void }) {
  const { data: status } = useStatus();
  return (
    <nav aria-label="选择 SIM 卡" className="scroll-thin -mx-4 flex gap-3 overflow-x-auto px-4 pb-1 sm:mx-0 sm:px-0">
      {devices.map((x) => {
        const active = x.id === selected;
        const sig = signal(x.modem);
        return (
          <button
            key={x.id}
            type="button"
            aria-current={active ? "true" : undefined}
            onClick={() => onSelect(x.id)}
            className={clsx("sim w-56 shrink-0 px-3.5 pt-3 pb-2.5 text-left outline-none [--cut:1.375rem] hover:bg-panel-2 focus-visible:bg-panel-2", active && clsx("[--edge:2px]", cardMark(status, x.id)?.color.line))}
          >
            <span className="flex items-center gap-2 pr-5">
              <CardDot id={x.id} />
              <span className="truncate text-[15px] font-semibold">{x.name}</span>
              <HealthText d={x} className="text-xs" />
            </span>
            <span className="mt-2 flex items-center justify-between gap-2 text-[13px] text-muted tabular-nums">
              {phoneNumber(x.identity.number) || operatorName(x.modem.operator) || "—"}
              {inService(x) && <SignalBars bars={sig.bars} tone={sig.tone} label={`信号${sig.label}`} className="h-3" />}
            </span>
          </button>
        );
      })}
      {pending.map((x) => (
        <div key={x.endpoint} className="flex w-56 shrink-0 items-center gap-2.5 px-3.5 text-[13px] text-muted">
          <Loader2 className="size-4 shrink-0 animate-spin" />
          <div className="min-w-0">
            正在连接…
            <div className="truncate font-mono text-[11px] text-subtle">{x.endpoint}</div>
          </div>
        </div>
      ))}
    </nav>
  );
}

// OrphansAlert offers to attribute messages saved before multi-device
// support to this device.
function OrphansAlert({ d, count, several }: { d: DeviceStatus; count: number; several: boolean }) {
  const toast = useToast();
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const adopt = async () => {
    setBusy(true);
    try {
      const r = await api.post<{ affected: number }>(`/api/devices/${encodeURIComponent(d.id)}/adopt`);
      toast.ok(`${r.affected} 条短信归到“${d.name}”了`);
      qc.invalidateQueries({ queryKey: ["status"] });
      qc.invalidateQueries({ queryKey: ["conversations"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
      setConfirm(false);
    }
  };
  return (
    <>
      <Alert
        tone="info"
        title={`${count} 条旧短信不知道是哪张卡收的`}
        action={
          <Button size="sm" loading={busy} onClick={() => (several ? setConfirm(true) : adopt())}>
            是“{d.name}”收的
          </Button>
        }
      >
        认领之后才能在会话里回复
      </Alert>
      <ConfirmModal
        open={confirm}
        onClose={() => setConfirm(false)}
        loading={busy}
        title={`${count} 条旧短信都归到“${d.name}”？`}
        description="归错了改不回来"
        confirmLabel={`归到${d.name}`}
        onConfirm={adopt}
      />
    </>
  );
}

// DeviceHeader names the card. With health it also says what is wrong with it.
function DeviceHeader({ d, health }: { d: DeviceStatus; health: boolean }) {
  const toast = useToast();
  const qc = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(d.name);
  const [confirm, setConfirm] = useState<"disable" | "forget" | null>(null);
  const patch = async (body: { name?: string; enabled?: boolean }, done: string) => {
    try {
      await api.patch(`/api/devices/${encodeURIComponent(d.id)}`, body);
      toast.ok(done);
      qc.invalidateQueries({ queryKey: ["status"] });
      setEditing(false);
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
        <div className="min-w-0 flex-1">
          {editing ? (
            <form
              className="flex gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                patch({ name }, "已改名");
              }}
            >
              <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={24} autoFocus aria-label="名字" className="max-w-xs" />
              <Button type="submit" variant="primary" disabled={!name.trim()}>
                保存
              </Button>
              <Button variant="ghost" onClick={() => (setEditing(false), setName(d.name))}>
                取消
              </Button>
            </form>
          ) : (
            <div className="flex items-center gap-1">
              <h2 className="truncate text-xl font-semibold tracking-tight">{d.name}</h2>
              <IconButton icon={Pencil} label="改名" onClick={() => setEditing(true)} className="size-8" />
              {health && <HealthText d={d} />}
            </div>
          )}
        </div>
        <div className="flex items-center gap-4">
          {!d.online && (
            <Button size="sm" variant="danger" onClick={() => setConfirm("forget")}>
              移除
            </Button>
          )}
          <RefreshButton d={d} />
          <div className="flex items-center gap-2 text-sm">
            启用
            <Switch checked={d.enabled} label="启用这张卡" onChange={(v) => (v ? patch({ enabled: true }, `“${d.name}”已启用`) : setConfirm("disable"))} />
          </div>
        </div>
      </div>
      <ConfirmModal
        open={confirm === "disable"}
        onClose={() => setConfirm(null)}
        title={`停用“${d.name}”？`}
        description="这张卡不再收新短信，也不能发短信、打电话。来电照样会响。随时可以重新启用。"
        confirmLabel="停用"
        onConfirm={async () => {
          await patch({ enabled: false }, `“${d.name}”已停用`);
          setConfirm(null);
        }}
      />
      <ConfirmModal
        open={confirm === "forget"}
        onClose={() => setConfirm(null)}
        danger
        title={`移除“${d.name}”？`}
        description="短信会留着。模组再插上时会重新出现，名字要重新起。"
        confirmLabel="移除"
        onConfirm={async () => {
          try {
            await api.del(`/api/devices/${encodeURIComponent(d.id)}`);
            toast.ok("已移除");
            qc.invalidateQueries({ queryKey: ["status"] });
          } catch (e) {
            toast.error((e as Error).message);
          }
          setConfirm(null);
        }}
      />
    </>
  );
}

function useDeviceAction(d: DeviceStatus) {
  const toast = useToast();
  const qc = useQueryClient();
  const [busy, setBusy] = useState<string | null>(null);
  const run = async (key: string, path: string, body: unknown, success: string) => {
    setBusy(key);
    try {
      await api.post(`/api/devices/${encodeURIComponent(d.id)}${path}`, body);
      toast.ok(success);
      qc.invalidateQueries({ queryKey: ["status"] });
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      return false;
    } finally {
      setBusy(null);
    }
  };
  return { busy, run };
}

function RefreshButton({ d }: { d: DeviceStatus }) {
  const { busy, run } = useDeviceAction(d);
  return (
    <Button size="sm" variant="ghost" loading={busy === "refresh"} disabled={!d.connected} onClick={() => run("refresh", "/refresh", {}, "已刷新")}>
      刷新
    </Button>
  );
}

function SimCard({ d }: { d: DeviceStatus }) {
  const m = d.modem;
  const { pro } = usePrefs();
  const [dialog, setDialog] = useState<SimDialog>(null);
  const sim = simLabel(m.sim);
  const ready = m.sim === "READY";
  return (
    <Card>
      {!ready && <CardHeader title="SIM 卡" action={<span className={clsx("text-sm font-medium", toneText[sim.tone])}>{sim.label}</span>} />}
      <CardBody>
        <dl className="divide-y divide-line">
          {(m.pinLock === 0 || m.pinLock === 1) && (
            <div className="flex items-center justify-between gap-4 py-2">
              <dt className="text-[13px] text-muted">PIN 锁</dt>
              <dd>
                <Switch checked={m.pinLock === 1} disabled={!ready} label="PIN 锁" onChange={(on) => setDialog(on ? "lock-on" : "lock-off")} />
              </dd>
            </div>
          )}
          {/* Only once some are spent: a full count is nothing to know. */}
          {m.pinRetries >= 0 && m.pinRetries < 3 && <KV label="PIN 还能试" value={`${m.pinRetries} 次`} />}
          {m.pukRetries >= 0 && m.pukRetries < 10 && <KV label="PUK 还能试" value={`${m.pukRetries} 次`} />}
          <KV label="本机号码" value={phoneNumber(d.identity.number) || (ready ? "卡里没写号码" : "")} />
          <KV label="ICCID" value={d.identity.iccid} mono />
          {pro && <KV label="IMSI" value={d.identity.imsi} mono />}
          {pro && <KV label="短信中心" value={d.identity.smsc} mono />}
        </dl>
        <div className="mt-3 flex flex-wrap gap-2 empty:hidden">
          {m.sim === "SIM PIN" && (
            <Button variant="primary" onClick={() => setDialog("pin")}>
              输入 PIN
            </Button>
          )}
          {m.sim === "SIM PUK" && (
            <Button variant="primary" onClick={() => setDialog("puk")}>
              用 PUK 解锁
            </Button>
          )}
          {ready && m.pinLock === 1 && (
            <Button size="sm" onClick={() => setDialog("change")}>
              修改 PIN
            </Button>
          )}
        </div>
      </CardBody>
      <SimDialogs deviceId={d.id} dialog={dialog} onClose={() => setDialog(null)} />
    </Card>
  );
}

function PowerCard({ d }: { d: DeviceStatus }) {
  const { busy, run } = useDeviceAction(d);
  const [confirm, setConfirm] = useState<"reboot" | "airplane" | null>(null);
  const airplane = d.modem.functionality === 4;
  // With its PIN saved, a locked card comes back by itself.
  const locked = d.modem.pinLock === 1;
  const saved = useSimSettings(d.id, confirm === "reboot" && locked);
  const askPin = locked && !saved.isLoading && !(saved.data?.hasPin && saved.data.autoUnlock);
  return (
    <Card>
      <div className="divide-y divide-line px-5">
        <div className="flex items-center justify-between gap-4 py-3.5">
          <p className="text-[15px] font-medium">飞行模式</p>
          <Switch checked={airplane} disabled={!d.connected || busy === "radio"} label="飞行模式" onChange={(on) => (on ? setConfirm("airplane") : run("radio", "/radio", { on: true }, "已关闭飞行模式"))} />
        </div>
        <div className="flex items-center justify-between gap-4 py-3.5">
          <div>
            <p className="text-[15px] font-medium">重启模组</p>
            <p className="text-[13px] text-muted">一直没信号或卡住时用，约 30 秒恢复</p>
          </div>
          <Button size="sm" loading={busy === "reboot"} disabled={!d.connected} onClick={() => setConfirm("reboot")}>
            重启
          </Button>
        </div>
      </div>
      <ConfirmModal
        open={confirm === "reboot"}
        onClose={() => setConfirm(null)}
        danger
        loading={busy === "reboot"}
        title="重启模组？"
        description={askPin ? "约 30 秒收不到短信和电话。重启后要手动输 PIN。" : "约 30 秒收不到短信和电话"}
        confirmLabel="重启"
        onConfirm={async () => {
          await run("reboot", "/reboot", {}, "模组正在重启");
          setConfirm(null);
        }}
      />
      <ConfirmModal
        open={confirm === "airplane"}
        onClose={() => setConfirm(null)}
        loading={busy === "radio"}
        title="开启飞行模式？"
        description="关掉之前收不到短信和电话，也打不出去"
        confirmLabel="开启"
        onConfirm={async () => {
          await run("radio", "/radio", { on: false }, "已开启飞行模式");
          setConfirm(null);
        }}
      />
    </Card>
  );
}

// noService says in plain words what the modem reports while it has no network.
const noService: Record<string, string> = { 搜网中: "正在找网络", 注册被拒绝: "运营商拒绝接入" };

// InfoCard is what the module and its network say of themselves. In simple mode
// that is the network and what is out of order; without the module, only which
// one it was.
function InfoCard({ d }: { d: DeviceStatus }) {
  const { pro } = usePrefs();
  const m = d.modem;
  const sig = signal(m);
  const served = m.registered && m.functionality !== 4;
  const model = (
    <>
      <KV label="型号" value={m.model || d.model} />
      <KV label="IMEI" value={d.identity.imei || d.imei} mono />
    </>
  );
  if (!d.online)
    return (
      <Card className="px-5 py-2">
        <dl className="divide-y divide-line">{model}</dl>
      </Card>
    );
  return (
    <Card className="grid gap-x-12 px-5 py-4 md:grid-cols-2">
      <section>
        <h2 className="text-[17px] font-semibold tracking-tight">网络</h2>
        <div className="mt-3.5 flex items-baseline justify-between text-[13px]">
          <span className={clsx("font-medium", !served && "text-bad")}>{served ? `${operatorName(m.operator)} ${generation(m.accessTech)}` : m.functionality === 4 ? "飞行模式" : (noService[m.registration] ?? "无服务")}</span>
          {pro && sig.dbm !== null ? (
            <span className="text-muted tabular-nums">
              信号{sig.label}，{sig.dbm} dBm
            </span>
          ) : (
            served && <SignalBars bars={sig.bars} tone={sig.tone} label={`信号${sig.label}`} className="h-3" />
          )}
        </div>
        {/* No higher than a row, so the lines go on level with the column beside it. */}
        {pro && sig.dbm !== null && (
          <div className="-mt-1 -mb-[5px]">
            <Scale value={sig.dbm} min={-125} max={-65} marks={[-115, -105, -95, -85]} tone={sig.tone} />
          </div>
        )}
        <dl className="divide-y divide-line">
          {pro && (
            <>
              <KV label="频段" value={m.band} />
              <KV label="数据网络" value={m.attached === 1 ? "已连接" : m.attached === 0 ? "没有连接" : ""} />
              <KV label="APN" value={m.apn} mono />
              <KV label="IP 地址" value={m.ip} mono />
            </>
          )}
          {(pro || ![1, 4, -1].includes(m.functionality)) && <KV label="射频" value={radioLabel(m.functionality)} />}
          {pro && <KV label="接入技术" value={m.accessTech} />}
        </dl>
      </section>
      <section className="max-md:mt-5 max-md:border-t max-md:border-line max-md:pt-4">
        <h2 className="text-[17px] font-semibold tracking-tight">模组</h2>
        <dl className="mt-1 divide-y divide-line">
          {model}
          {pro && <KV label="固件" value={m.revision} mono />}
          {pro && <KV label="端口" value={d.endpoint} mono />}
          {!d.smsReady && <KV label="短信功能" value={<span className="font-medium text-warn">还没准备好</span>} />}
          {m.storageTotal > 0 && (pro || m.storageUsed / m.storageTotal >= 0.8) && (
            <div className="flex items-center gap-4 py-2.5 text-[13px]">
              <dt className="shrink-0 text-muted">短信存储</dt>
              <dd className="flex flex-1 items-center justify-end gap-3 tabular-nums">
                <span className="w-24">
                  <Meter value={Math.max(0, m.storageUsed)} max={m.storageTotal} />
                </span>
                {Math.max(0, m.storageUsed)} / {m.storageTotal}
              </dd>
            </div>
          )}
          {pro && d.lastError && <KV label="最近错误" value={d.lastError} />}
        </dl>
      </section>
    </Card>
  );
}

function ScanModeCard({ d, scanModes }: { d: DeviceStatus; scanModes: Record<string, string> }) {
  const { busy, run } = useDeviceAction(d);
  const current = String(d.modem.scanMode);
  const [mode, setMode] = useState<string | null>(null);
  return (
    <Card>
      <CardHeader title="网络制式" subtitle="锁在当地没有信号的制式上会断网。国内 2G、3G 在陆续停用，选“自动”最稳。" />
      <CardBody>
        <fieldset disabled={!d.connected} className="disabled:opacity-50">
          <Segmented label="网络制式" value={busy === "scan" && mode ? mode : current} onChange={(v) => v !== current && setMode(v)} options={Object.entries(scanModes).map(([value, label]) => ({ value, label }))} />
        </fieldset>
        {!d.connected ? <p className="mt-2 text-[13px] text-muted">模组没连上，现在改不了</p> : d.modem.scanMode < 0 && <p className="mt-2 text-[13px] text-muted">读不到现在的制式，模组可能不支持</p>}
      </CardBody>
      <ConfirmModal
        open={mode !== null}
        onClose={() => setMode(null)}
        loading={busy === "scan"}
        title={`切换到“${scanModes[mode ?? ""]}”？`}
        description="模组会马上重新找网络，可能断开一会儿"
        confirmLabel="切换"
        onConfirm={async () => {
          await run("scan", "/scan-mode", { mode: Number(mode) }, "网络制式已切换");
          setMode(null);
        }}
      />
    </Card>
  );
}

function LteCard({ d }: { d: DeviceStatus }) {
  const c = d.modem.cell;
  const tone = (good: boolean): Tone => (good ? "ok" : "warn");
  return (
    <Card>
      <CardHeader title="服务小区" />
      <CardBody>
        {c.valid ? (
          <>
            <div className="mb-3 grid gap-x-12 gap-y-3 sm:grid-cols-2">
              <Reading label="RSRP" value={c.rsrp} unit="dBm" min={-125} max={-65} mark={-95} tone={tone(c.rsrp >= -95)} />
              <Reading label="RSRQ" value={c.rsrq} unit="dB" min={-20} max={-3} mark={-12} tone={tone(c.rsrq >= -12)} />
              <Reading label="SINR" value={c.sinr} unit="dB" min={-10} max={30} mark={10} tone={tone(c.sinr >= 10)} />
              <Reading label="RSSI" value={c.rssi} unit="dBm" min={-110} max={-50} mark={-75} tone={tone(c.rssi >= -75)} />
            </div>
            <dl className="grid gap-x-12 border-t border-line pt-1 sm:grid-cols-2">
              <KV label="状态" value={c.state} mono />
              <KV label="Band / EARFCN" value={`B${c.band} / ${c.earfcn}`} mono />
              <KV label="PCI" value={String(c.pci)} mono />
              <KV label="Cell ID" value={c.cellId} mono />
              <KV label="TAC" value={c.tac} mono />
              <KV label="MCC / MNC" value={`${c.mcc} / ${c.mnc}`} mono />
            </dl>
          </>
        ) : (
          <p className="text-[13px] text-muted">{c.rat ? `现在是 ${c.rat}，只能解析 LTE 小区` : "模组没有返回小区信息"}</p>
        )}
        {c.raw && <pre className="mt-3 overflow-x-auto font-mono text-[11px] text-muted">{c.raw}</pre>}
      </CardBody>
    </Card>
  );
}

function Reading({ label, value, unit, min, max, mark, tone }: { label: string; value: number; unit: string; min: number; max: number; mark: number; tone: Tone }) {
  return (
    <div>
      <div className="flex items-baseline justify-between text-[13px]">
        <span className="text-muted">{label}</span>
        <span className="tabular-nums">
          <b className="text-base font-semibold">{value}</b> <span className="text-muted">{unit}</span>
        </span>
      </div>
      <Scale value={value} min={min} max={max} marks={[mark]} tone={tone} />
    </div>
  );
}

interface ConsoleLine {
  kind: "cmd" | "out" | "err";
  text: string;
}

const quickCommands = ["ATI", "AT+CSQ", "AT+COPS?", "AT+CPIN?", "AT+CREG?", "AT+CPMS?", 'AT+QENG="servingcell"', "AT+QNWINFO"];

function ConsoleCard({ d }: { d: DeviceStatus }) {
  const connected = d.connected;
  const [cmd, setCmd] = useState("");
  const [lines, setLines] = useState<ConsoleLine[]>([]);
  const [history, setHistory] = useState<string[]>([]);
  const [cursor, setCursor] = useState(-1);
  const [busy, setBusy] = useState(false);
  const screen = useRef<HTMLDivElement>(null);

  const send = async (command: string) => {
    const c = command.trim();
    if (!c) return;
    setBusy(true);
    setLines((ls) => [...ls, { kind: "cmd", text: c }]);
    setHistory((h) => [c, ...h.filter((x) => x !== c)].slice(0, 50));
    setCursor(-1);
    setCmd("");
    try {
      const r = await api.post<{ lines: string[] }>(`/api/devices/${encodeURIComponent(d.id)}/console`, { command: c });
      setLines((ls) => [...ls, ...r.lines.map((t) => ({ kind: (t === "OK" ? "out" : /ERROR/.test(t) ? "err" : "out") as ConsoleLine["kind"], text: t }))]);
    } catch (e) {
      setLines((ls) => [...ls, { kind: "err", text: (e as Error).message }]);
    } finally {
      setBusy(false);
      requestAnimationFrame(() => screen.current?.scrollTo({ top: screen.current.scrollHeight }));
    }
  };

  const submit = (e: FormEvent) => {
    e.preventDefault();
    send(cmd);
  };

  return (
    <Card>
      <CardHeader
        title="AT 控制台"
        subtitle={<span className="text-warn">发错指令可能锁死 SIM 卡或让模组断网。指令会记进日志，PIN 会隐去。</span>}
        action={
          lines.length > 0 && (
            <Button size="sm" variant="ghost" className="-mr-3" onClick={() => setLines([])}>
              清屏
            </Button>
          )
        }
      />
      <CardBody className="space-y-3">
        <div ref={screen} hidden={lines.length === 0 && !busy} className="scroll-thin max-h-96 overflow-y-auto rounded-md bg-[#1c1c1e] p-4 font-mono text-[12.5px] leading-relaxed text-[#d1d1d6]">
          {lines.map((l, i) => (
            <div key={i} className={l.kind === "cmd" ? "mt-2 text-white first:mt-0" : l.kind === "err" ? "text-[#ff8a80]" : ""}>
              {l.kind === "cmd" ? `> ${l.text}` : l.text}
            </div>
          ))}
          {busy && <div className="text-[#8e8e93]">…</div>}
        </div>
        <form onSubmit={submit} className="flex gap-2">
          <Input
            value={cmd}
            onChange={(e) => setCmd(e.target.value)}
            disabled={!connected}
            aria-label="AT 指令"
            placeholder={connected ? "AT+CSQ" : "模组没连上"}
            className="font-mono"
            autoComplete="off"
            spellCheck={false}
            onKeyDown={(e) => {
              if (e.key === "ArrowUp" && history.length) {
                e.preventDefault();
                const n = Math.min(cursor + 1, history.length - 1);
                setCursor(n);
                setCmd(history[n]);
              } else if (e.key === "ArrowDown") {
                e.preventDefault();
                const n = cursor - 1;
                setCursor(Math.max(n, -1));
                setCmd(n >= 0 ? history[n] : "");
              }
            }}
          />
          <Button type="submit" variant="primary" loading={busy} disabled={!connected || !cmd.trim()}>
            发送
          </Button>
        </form>
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          {quickCommands.map((c) => (
            <button key={c} type="button" disabled={!connected || busy} onClick={() => send(c)} className="font-mono text-xs text-accent hover:underline disabled:opacity-50">
              {c}
            </button>
          ))}
        </div>
      </CardBody>
    </Card>
  );
}
