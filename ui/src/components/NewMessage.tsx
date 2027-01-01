import clsx from "clsx";
import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, type Message, type Status } from "../lib/api";
import { knownDevices, sendState } from "../lib/devices";
import { smsParts } from "../lib/sms";
import { CardPicker } from "./DeviceIdentity";
import { Button, Field, Input, Modal, Textarea } from "./ui";

// NewMessageModal starts a conversation: pick the device (SIM) to send from,
// the number, and the text.
export function NewMessageModal({ status, defaultDevice, onClose, onSent }: { status?: Status; defaultDevice: string; onClose: () => void; onSent: (m: Message) => void }) {
  const qc = useQueryClient();
  const devices = knownDevices(status);
  const firstReady = devices.find((d) => sendState(d).ok)?.id ?? devices[0]?.id ?? "";
  const [deviceId, setDeviceId] = useState(devices.some((d) => d.id === defaultDevice) ? defaultDevice : firstReady);
  const [to, setTo] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const device = devices.find((d) => d.id === deviceId);
  const can = sendState(device);
  const est = smsParts(text);
  const validNumber = /^\+?[0-9 -]{3,24}$/.test(to.trim());

  const send = async () => {
    setBusy(true);
    setError("");
    try {
      const m = await api.post<Message>("/api/messages/send", { deviceId, to, text });
      qc.invalidateQueries({ queryKey: ["conversations"] });
      onSent(m);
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
      title="新短信"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" loading={busy} disabled={!can.ok || !validNumber || !text.trim() || est.parts > 10} onClick={send}>
            发送
          </Button>
        </>
      }
    >
      {devices.length > 1 && <CardPicker devices={devices} value={deviceId} onChange={setDeviceId} label="用哪张卡发" />}
      {device && !can.ok && <p className="text-[13px] text-bad">{can.reason}</p>}
      <Field label="号码" htmlFor="sms-to">
        <Input id="sms-to" value={to} onChange={(e) => setTo(e.target.value)} inputMode="tel" className="tabular-nums" autoComplete="off" placeholder="国外号码加 + 和国家码" />
      </Field>
      <Field label="内容" htmlFor="sms-text">
        <Textarea id="sms-text" value={text} onChange={(e) => setText(e.target.value)} rows={4} />
        {est.parts > 1 && <p className={clsx("mt-1 text-xs", est.parts > 10 ? "text-bad" : "text-muted")}>{est.parts > 10 ? `太长了，最多分 10 条，现在是 ${est.parts} 条` : `会分成 ${est.parts} 条发，按 ${est.parts} 条计费`}</p>}
      </Field>
      {error && <p className="text-sm text-bad">{error}</p>}
    </Modal>
  );
}
