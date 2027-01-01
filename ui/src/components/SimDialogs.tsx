import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../lib/api";
import { knownDevices } from "../lib/devices";
import { useStatus } from "../lib/hooks";
import { Alert, Button, Field, Modal, PinInput, Switch, useToast } from "./ui";

export type SimDialog = "pin" | "puk" | "lock-on" | "lock-off" | "change" | null;

// SimDialogs hosts every SIM PIN flow. A request that would spend the last
// PIN attempt comes back as 409 last_attempt and must be confirmed again.
export function SimDialogs({ deviceId, dialog, onClose }: { deviceId: string; dialog: SimDialog; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  // The attempts left come from the live status: each wrong try takes one.
  const { data: status } = useStatus();
  const cards = knownDevices(status);
  const d = cards.find((x) => x.id === deviceId);
  const name = cards.length > 1 ? d?.name : undefined;
  const pinRetries = d?.modem.pinRetries ?? -1;
  const pukRetries = d?.modem.pukRetries ?? -1;
  const [pin, setPin] = useState("");
  const [newPin, setNewPin] = useState("");
  const [confirmPin, setConfirmPin] = useState("");
  const [puk, setPuk] = useState("");
  const [save, setSave] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [lastAttempt, setLastAttempt] = useState(false);

  const reset = () => {
    setPin("");
    setNewPin("");
    setConfirmPin("");
    setPuk("");
    setError("");
    setLastAttempt(false);
    setBusy(false);
  };
  const close = () => {
    reset();
    onClose();
  };

  const run = async (path: string, body: Record<string, unknown>, success: string) => {
    setBusy(true);
    setError("");
    try {
      await api.post(`/api/devices/${encodeURIComponent(deviceId)}${path}`, { ...body, force: lastAttempt });
      toast.ok(success);
      qc.invalidateQueries({ queryKey: ["status"] });
      qc.invalidateQueries({ queryKey: ["sim-settings", deviceId] });
      close();
    } catch (err) {
      if (err instanceof ApiError && err.code === "last_attempt") {
        setLastAttempt(true);
        setError("");
      } else {
        setError(err instanceof Error ? err.message : "操作失败");
      }
      qc.invalidateQueries({ queryKey: ["status"] });
    } finally {
      setBusy(false);
    }
  };

  const retriesNote = pinRetries >= 0 && (
    <p className={pinRetries <= 1 ? "text-xs font-medium text-bad" : "text-xs text-muted"}>
      还能试 {pinRetries} 次{pinRetries <= 1 && "，再错就锁卡"}
    </p>
  );

  const lastAttemptWarning = lastAttempt && (
    <Alert tone="bad" title="这是最后一次机会">
      再错一次就锁卡，只能用 PUK 码解锁。PUK 码印在 SIM 卡的卡托上，也可以问运营商。
    </Alert>
  );

  const saveToggle = (
    <div className="flex items-center justify-between gap-4">
      <p className="text-sm">加密保存 PIN，以后开机自动解锁</p>
      <Switch checked={save} onChange={setSave} label="保存 PIN" />
    </div>
  );

  const footer = (submit: () => void, disabled: boolean, label: string, danger = false) => (
    <>
      <Button variant="ghost" onClick={close}>
        取消
      </Button>
      <Button variant={danger || lastAttempt ? "hangup" : "primary"} onClick={submit} loading={busy} disabled={disabled}>
        {lastAttempt ? "确认没错，提交" : label}
      </Button>
    </>
  );

  const validPin = (p: string) => p.length >= 4 && p.length <= 8;

  switch (dialog) {
    case "pin":
      return (
        <Modal open onClose={close} title={name ? `解锁“${name}”` : "解锁 SIM 卡"} footer={footer(() => run("/sim/pin", { pin, save }, "SIM 卡已解锁"), !validPin(pin), "解锁")}>
          <Field label="PIN" error={error} hint="没改过的话一般是 1234 或 0000。不确定就别试，先问运营商。">
            <PinInput value={pin} onChange={setPin} />
          </Field>
          {retriesNote}
          {saveToggle}
          {lastAttemptWarning}
        </Modal>
      );
    case "puk":
      return (
        <Modal
          open
          onClose={close}
          title={name ? `用 PUK 解锁“${name}”` : "用 PUK 解锁"}
          description="PIN 连错 3 次，卡锁住了"
          footer={footer(() => run("/sim/puk", { puk, newPin, save }, "SIM 卡已解锁，新 PIN 已生效"), puk.length !== 8 || !validPin(newPin) || newPin !== confirmPin, "解锁并设置新 PIN", true)}
        >
          <Alert tone="bad" title={`PUK 还能试 ${pukRetries >= 0 ? pukRetries : "?"} 次`}>
            用完后这张卡就永久报废，只能去营业厅补卡。先向运营商问清楚再输。
          </Alert>
          <Field label="PUK" error={error}>
            <PinInput value={puk} onChange={setPuk} maxLength={8} placeholder="8 位数字" />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="新 PIN">
              <PinInput value={newPin} onChange={setNewPin} />
            </Field>
            <Field label="再输入一次" error={confirmPin && confirmPin !== newPin ? "两次不一致" : undefined}>
              <PinInput value={confirmPin} onChange={setConfirmPin} />
            </Field>
          </div>
          {saveToggle}
        </Modal>
      );
    case "lock-on":
    case "lock-off": {
      const enabling = dialog === "lock-on";
      const verb = enabling ? "开启" : "关闭";
      return (
        <Modal
          open
          onClose={close}
          title={name ? `${verb}“${name}”的 PIN 锁` : `${verb} PIN 锁`}
          description={!enabling ? "以后开机不用输 PIN，卡被拔走也能直接用" : save ? "卡被人拔走也用不了" : "卡被人拔走也用不了。以后每次重启都要手动输 PIN。"}
          footer={footer(() => run("/sim/lock", { enabled: enabling, pin, save: enabling && save }, `PIN 锁已${verb}`), !validPin(pin), verb)}
        >
          <Field label="当前 PIN" error={error}>
            <PinInput value={pin} onChange={setPin} />
          </Field>
          {retriesNote}
          {enabling && saveToggle}
          {lastAttemptWarning}
        </Modal>
      );
    }
    case "change":
      return (
        <Modal
          open
          onClose={close}
          title={name ? `修改“${name}”的 PIN` : "修改 PIN"}
          footer={footer(() => run("/sim/change-pin", { oldPin: pin, newPin, save }, "PIN 已修改"), !validPin(pin) || !validPin(newPin) || newPin !== confirmPin, "修改")}
        >
          <Field label="当前 PIN" error={error}>
            <PinInput value={pin} onChange={setPin} />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="新 PIN">
              <PinInput value={newPin} onChange={setNewPin} />
            </Field>
            <Field label="再输入一次" error={confirmPin && confirmPin !== newPin ? "两次不一致" : undefined}>
              <PinInput value={confirmPin} onChange={setConfirmPin} />
            </Field>
          </div>
          {retriesNote}
          {saveToggle}
          {lastAttemptWarning}
        </Modal>
      );
    default:
      return null;
  }
}
