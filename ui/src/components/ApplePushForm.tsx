import clsx from "clsx";
import { useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { deleteAPNs, getAPNs, putAPNs, testAPNs, type APNsPhone, type APNsSettings } from "../lib/api";
import { ago } from "../lib/format";
import { Button, ConfirmModal, Field, Input, Outcome, Spinner } from "./ui";

const appleID = /^[A-Z0-9]{10}$/;
// Apple names the file AuthKey_<key ID>.p8.
const keyFileName = /^AuthKey_([A-Z0-9]{10})\.p8$/i;

// ApplePushForm sets up the Apple push key that the 号码托管 app's
// notifications and lock-screen calls need, and lists the paired phones.
export function ApplePushForm() {
  const { data, error, isPending } = useQuery({ queryKey: ["apns"], queryFn: getAPNs });
  if (isPending) return <Spinner />;
  if (error) return <p role="alert" className="text-sm text-bad">{error.message}</p>;
  return <ApplePushSettings data={data} />;
}

function ApplePushSettings({ data }: { data: APNsSettings }) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState(!data.configured);
  const [teamId, setTeamId] = useState(data.teamId);
  const [keyId, setKeyId] = useState(data.keyId);
  const [file, setFile] = useState<{ name: string; text: string } | null>(null);
  const [busy, setBusy] = useState<"save" | "test" | "delete" | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const picker = useRef<HTMLInputElement>(null);

  const dirty = file !== null || teamId !== data.teamId || keyId !== data.keyId;
  const canSave = appleID.test(teamId) && appleID.test(keyId) && (file !== null || data.configured) && dirty;
  const idError = (v: string) => (v && !appleID.test(v) ? "应为 10 位大写字母和数字" : undefined);

  const settle = (next: APNsSettings) => {
    qc.setQueryData(["apns"], next);
    void qc.invalidateQueries({ queryKey: ["notify"] });
  };

  const pick = async (f: File | undefined) => {
    if (!f) return;
    setResult(null);
    const text = f.size <= 16 * 1024 ? await f.text() : "";
    if (!text.includes("PRIVATE KEY")) {
      setResult({ ok: false, text: "这不是推送密钥文件，请选择从苹果开发者网站下载的 AuthKey_….p8" });
      return;
    }
    setFile({ name: f.name, text });
    const id = keyFileName.exec(f.name);
    if (id) setKeyId(id[1].toUpperCase());
  };

  const cancel = () => {
    setEditing(false);
    setTeamId(data.teamId);
    setKeyId(data.keyId);
    setFile(null);
    setResult(null);
  };

  const save = async () => {
    setBusy("save");
    setResult(null);
    try {
      const next = await putAPNs({ teamId, keyId, key: file?.text });
      settle(next);
      setFile(null);
      setEditing(false);
      setResult({ ok: true, text: "已保存。在手机上打开“号码托管”，允许通知，再发一条试试" });
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  const remove = async () => {
    setBusy("delete");
    try {
      settle(await deleteAPNs());
      setConfirm(false);
      setEditing(true);
      setTeamId("");
      setKeyId("");
      setFile(null);
      setResult(null);
    } catch (e) {
      setConfirm(false);
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  const test = async () => {
    setBusy("test");
    setResult(null);
    try {
      const r = await testAPNs();
      const lines = r.failed.map((f) => `${f.name}：${f.error}`);
      if (r.sent > 0) lines.unshift(`发到 ${r.sent} 台手机了，去看看`);
      setResult({ ok: r.failed.length === 0, text: lines.join("；") });
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
      void qc.invalidateQueries({ queryKey: ["apns"] });
    }
  };

  return (
    <fieldset disabled={busy !== null} className="min-w-0 space-y-4">
      {editing ? (
        <>
          <ol className="list-decimal space-y-1 pl-5 text-[13px] leading-relaxed text-muted">
            <li>在苹果开发者网站的“Certificates, Identifiers &amp; Profiles → Keys”新建密钥，勾选 Apple Push Notifications service (APNs)，下载 .p8 文件。只能下载一次，收好。</li>
            <li>团队编号在网站右上角或“Membership”页。</li>
            <li>保存后，在手机上打开“号码托管”，允许通知。</li>
          </ol>
          <div className="grid gap-4 lg:grid-cols-2">
            <Field label="团队编号" error={idError(teamId)} htmlFor="apns-team">
              <Input id="apns-team" value={teamId} onChange={(e) => { setTeamId(e.target.value.trim().toUpperCase()); setResult(null); }}
                placeholder="ABCDE12345" className="font-mono" autoComplete="off" spellCheck={false} />
            </Field>
            <Field label="密钥编号" hint="文件名 AuthKey_ 后面那 10 位，选好文件会自动填" error={idError(keyId)} htmlFor="apns-key">
              <Input id="apns-key" value={keyId} onChange={(e) => { setKeyId(e.target.value.trim().toUpperCase()); setResult(null); }}
                placeholder="FGHIJ67890" className="font-mono" autoComplete="off" spellCheck={false} />
            </Field>
          </div>
          <Field label="密钥文件" hint={data.configured && !file ? "不选就用现在的" : "加密存在号小助，页面上不会显示"}>
            <div className="flex flex-wrap items-center gap-2">
              <Button onClick={() => picker.current?.click()}>
                {file ? "换一个文件" : "选择 .p8 文件"}
              </Button>
              {file && <span className="min-w-0 text-sm break-all">{file.name}</span>}
              <input ref={picker} type="file" accept=".p8" className="hidden"
                onChange={(e) => { void pick(e.target.files?.[0]); e.target.value = ""; }} />
            </div>
          </Field>
        </>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="text-sm">
            密钥 <span className="font-mono">{data.keyId}</span>
            <span className="text-muted">，团队 </span>
            <span className="font-mono text-muted">{data.teamId}</span>
          </p>
          <div className="-mr-3 flex">
            <Button size="sm" variant="ghost" onClick={() => { setEditing(true); setResult(null); }}>更换</Button>
            <Button size="sm" variant="danger" onClick={() => setConfirm(true)}>删除</Button>
          </div>
        </div>
      )}
      <Outcome result={result} />
      <div className="flex flex-wrap justify-end gap-2">
        {editing ? (
          <>
            {data.configured && <Button variant="ghost" onClick={cancel}>取消</Button>}
            <Button variant="primary" loading={busy === "save"} disabled={!canSave} onClick={save}>
              保存
            </Button>
          </>
        ) : (
          <Button loading={busy === "test"} disabled={!data.phones.some((p) => p.registered)}
            title={data.phones.some((p) => p.registered) ? undefined : "还没有手机登记"} onClick={test}>
            发一条试试
          </Button>
        )}
      </div>
      <PhoneList phones={data.phones} />
      {/* Outside the fieldset, which is disabled while the key is being deleted. */}
      {createPortal(<ConfirmModal open={confirm} onClose={() => setConfirm(false)} onConfirm={remove} title="删除苹果推送密钥？"
        description="手机上的“号码托管”会收不到通知，锁屏也不响铃，要重新传密钥文件才能恢复。"
        confirmLabel="删除" danger loading={busy === "delete"} />, document.body)}
    </fieldset>
  );
}

function PhoneList({ phones }: { phones: APNsPhone[] }) {
  return (
    <div>
      <p className="text-[13px] font-medium">能收到的手机</p>
      {phones.length === 0 ? (
        <p className="mt-1 text-[13px] text-muted">还没有，先到“通用”里添加手机</p>
      ) : (
        <ul className="divide-y divide-line">
          {phones.map((p) => (
            <li key={p.id} className="flex flex-wrap items-baseline gap-x-3 py-2.5 text-sm">
              <span className={clsx("break-all", !p.registered && "text-muted")}>{p.name}</span>
              {!p.registered && <span className="text-[13px] text-warn">还收不到，打开“号码托管”允许通知就好</span>}
              {p.registered && p.environment !== "production" && <span className="text-[13px] text-muted">开发版</span>}
              {p.lastError && (
                <p className="w-full text-[13px] text-bad">
                  {p.lastErrorAt ? `${ago(p.lastErrorAt)}没发成：` : "没发成："}
                  {p.lastError}
                </p>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
