import clsx from "clsx";
import { useId, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle } from "lucide-react";
import { api, type DeviceStatus, type Message, type Status } from "../lib/api";
import { knownDevices, mendPath, sendState } from "../lib/devices";
import { contactsQuery } from "../lib/queries";
import { isPersonalNumber, peerKey, smsParts } from "../lib/sms";
import { CardPicker } from "./DeviceIdentity";
import { Button, Field, Input, Modal, Textarea } from "./ui";

// NewMessageModal starts a conversation: pick the device (SIM) to send from,
// the number (known already when it comes from a contact), and the text.
export function NewMessageModal({ status, defaultDevice, number = "", onClose, onSent }: { status?: Status; defaultDevice: string; number?: string; onClose: () => void; onSent: (m: Message) => void }) {
  const qc = useQueryClient();
  const devices = knownDevices(status);
  const firstReady = devices.find((d) => sendState(d).ok)?.id ?? devices[0]?.id ?? "";
  const [deviceId, setDeviceId] = useState(devices.some((d) => d.id === defaultDevice) ? defaultDevice : firstReady);
  const [to, setTo] = useState(number);
  const [entered, setEntered] = useState(!!number); // what is wrong with it shows once the box is left
  const [text, setText] = useState("");
  const { data: contacts } = useQuery(contactsQuery);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const device = devices.find((d) => d.id === deviceId);
  const can = sendState(device);
  const est = smsParts(text);
  const validNumber = /^\+?[0-9 -]{3,24}$/.test(to.trim());

  const formId = useId();
  const ready = can.ok && validNumber && !!text.trim() && est.parts <= 10;

  const send = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || !ready) return;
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
      dirty={to.trim() !== number || !!text.trim()}
      title="新短信"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={busy} disabled={!ready}>
            发送
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={send} className="space-y-4">
        {devices.length > 1 && <CardPicker devices={devices} value={deviceId} onChange={setDeviceId} label="用哪张卡发" />}
        {device && !can.ok && <CannotSend device={device} reason={can.reason} />}
        <Field label="收件人" htmlFor="sms-to" error={entered && to.trim() && !validNumber ? "收件人要填号码" : undefined}>
          <Input
            id="sms-to"
            value={to}
            onChange={(e) => {
              setTo(e.target.value);
              setEntered(false);
            }}
            onBlur={() => setEntered(true)}
            inputMode="tel"
            className="tabular-nums"
            autoComplete="off"
            list="sms-contacts"
            placeholder="国外号码加 + 和国家码"
          />
          <datalist id="sms-contacts">
            {contacts?.items.map((c) => (
              <option key={c.id} value={peerKey(c.number)} label={c.name} />
            ))}
          </datalist>
        </Field>
        <Field label="内容" htmlFor="sms-text">
          <Textarea id="sms-text" value={text} onChange={(e) => setText(e.target.value)} rows={4} data-autofocus={!!number || undefined} />
          <SendNotes to={entered && validNumber ? to : ""} text={text} />
        </Field>
        {error && (
          <p role="alert" className="text-sm text-bad">
            {error}
          </p>
        )}
      </form>
    </Modal>
  );
}

// SendNotes says under a text what sending it may cost.
export function SendNotes({ to, text }: { to: string; text: string }) {
  const { parts } = smsParts(text);
  return (
    <>
      {to && text.trim() && !isPersonalNumber(peerKey(to)) && (
        <p className="mt-1.5 flex items-center gap-1.5 text-xs text-warn">
          <AlertCircle className="size-3.5 shrink-0" />
          服务号码可能收不到回复，也可能另外收费
        </p>
      )}
      {parts > 1 && <p className={clsx("mt-1.5 text-xs", parts > 10 ? "text-bad" : "text-muted")}>{parts > 10 ? `太长了，最多分 10 条，现在是 ${parts} 条` : `会分成 ${parts} 条发，按 ${parts} 条计费`}</p>}
    </>
  );
}

// CannotSend says why a card cannot send now, and leads to where that is mended.
export function CannotSend({ device, reason }: { device: DeviceStatus | undefined; reason: string }) {
  if (!device) return <p className="text-[13px] text-bad">{reason}，发不了短信</p>;
  return (
    <p className="text-[13px] text-bad">
      {device.name}现在发不了短信：{reason}
      <Link to={mendPath(device)} className="ml-2 font-medium text-accent hover:underline">
        去处理
      </Link>
    </p>
  );
}
