import clsx from "clsx";
import { useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { deleteAPNs, getAPNs, putAPNs, testAPNs, type APNsPhone, type APNsSettings } from "../lib/api";
import { ago } from "../lib/format";
import { usePrefs } from "../lib/prefs";
import { saveSettings } from "../lib/saveSettings";
import { openedText, TryRow } from "./NotifySettings";
import { useEdits } from "./SaveBar";
import { Button, ConfirmModal, Field, Input, LoadError, Outcome, Spinner } from "./ui";

const apnsQuery = { queryKey: ["apns"], queryFn: getAPNs };
const appleID = /^[A-Z0-9]{10}$/;
const idFormat = "应为 10 位大写字母和数字";
// Apple names the file AuthKey_<key ID>.p8.
const keyFileName = /^AuthKey_([A-Z0-9]{10})\.p8$/i;

// ApplePushForm sets up the Apple push key that the 号码托管 app's
// notifications and lock-screen calls need, and lists the paired phones.
export function ApplePushForm() {
  const apns = useQuery(apnsQuery);
  if (!apns.data) return apns.isError ? <LoadError query={apns} /> : <Spinner />;
  return <ApplePushSettings data={apns.data} />;
}

function ApplePushSettings({ data }: { data: APNsSettings }) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState(!data.configured);
  const [left, setLeft] = useState({ keyId: false, teamId: false }); // fields typed in and left again
  const [busy, setBusy] = useState<"test" | "delete" | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const picker = useRef<HTMLInputElement>(null);

  const close = (configured: boolean) => {
    setEditing(!configured);
    setLeft({ keyId: false, teamId: false });
    setResult(null);
  };
  const { form, edit, dirty, discard } = useEdits<{ teamId: string; keyId: string; file: { name: string; text: string } | null }>(
    { teamId: data.teamId, keyId: data.keyId, file: null },
    async ({ file }) => {
      if (!file && !data.configured) throw new Error("还没选密钥文件");
      if (!appleID.test(form.keyId)) throw new Error(`密钥编号${idFormat}`);
      if (!appleID.test(form.teamId)) throw new Error(`团队编号${idFormat}`);
      await saveSettings(qc, apnsQuery, () => putAPNs({ teamId: form.teamId, keyId: form.keyId, key: file?.text }));
      void qc.invalidateQueries({ queryKey: ["notify"] });
      close(true);
      setResult({ ok: true, text: "在手机上打开“号码托管”，允许通知，再发一条试试" });
      if (!data.configured) return openedText("apple");
    },
    { name: "号码托管 App", onDiscard: () => close(data.configured) },
  );
  const { teamId, keyId, file } = form;
  const idError = (id: "keyId" | "teamId") => (left[id] && form[id] && !appleID.test(form[id]) ? idFormat : undefined);
  const set = (change: Partial<typeof form>) => {
    edit(change);
    setResult(null);
  };

  const pick = async (f: File | undefined) => {
    if (!f) return;
    setResult(null);
    const text = f.size <= 16 * 1024 ? await f.text() : "";
    if (!text.includes("PRIVATE KEY")) {
      setResult({ ok: false, text: "这不是推送密钥文件，请选择从苹果开发者网站下载的 AuthKey_….p8" });
      return;
    }
    const id = keyFileName.exec(f.name);
    set({ file: { name: f.name, text }, ...(id && { keyId: id[1].toUpperCase() }) });
  };

  const remove = async () => {
    setBusy("delete");
    try {
      qc.setQueryData(["apns"], await deleteAPNs());
      void qc.invalidateQueries({ queryKey: ["notify"] });
      setConfirm(false);
      discard();
      close(false);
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
            <li>
              在
              <a href="https://developer.apple.com/account/resources/authkeys/list" target="_blank" rel="noreferrer" className="text-accent hover:underline">
                苹果开发者网站
              </a>
              的“Keys”里新建密钥，勾选 Apple Push Notifications service (APNs)，下载 .p8 文件。只能下载一次，收好。
            </li>
            <li>团队编号在网站右上角或“Membership”页。</li>
          </ol>
          <Field label="密钥文件" group hint={data.configured && !file ? "不选就用现在的" : "加密保存，页面上不会显示"}>
            <div className="flex flex-wrap items-center gap-2">
              <Button onClick={() => picker.current?.click()}>
                {file ? "换一个文件" : "选择 .p8 文件"}
              </Button>
              {file && <span className="min-w-0 text-sm break-all">{file.name}</span>}
              <input ref={picker} type="file" accept=".p8" className="hidden"
                onChange={(e) => { void pick(e.target.files?.[0]); e.target.value = ""; }} />
            </div>
          </Field>
          <div className="grid gap-4 lg:grid-cols-2">
            <Field label="密钥编号" hint="文件名 AuthKey_ 后面那 10 位" error={idError("keyId")} htmlFor="apns-key">
              <Input id="apns-key" value={keyId} onChange={(e) => set({ keyId: e.target.value.trim().toUpperCase() })} onBlur={() => setLeft({ ...left, keyId: true })}
                placeholder="FGHIJ67890" className="font-mono" autoComplete="off" spellCheck={false} />
            </Field>
            <Field label="团队编号" error={idError("teamId")} htmlFor="apns-team">
              <Input id="apns-team" value={teamId} onChange={(e) => set({ teamId: e.target.value.trim().toUpperCase() })} onBlur={() => setLeft({ ...left, teamId: true })}
                placeholder="ABCDE12345" className="font-mono" autoComplete="off" spellCheck={false} />
            </Field>
          </div>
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
      {editing ? (
        <>
          <Outcome result={result} />
          {data.configured && !dirty && <Button variant="ghost" className="-ml-4" onClick={discard}>取消</Button>}
        </>
      ) : (
        <TryRow loading={busy === "test"} disabled={!data.phones.some((p) => p.registered)} onClick={test} result={result} />
      )}
      <PhoneList phones={data.phones} />
      {/* Outside the fieldset, which is disabled while the key is being deleted. */}
      {createPortal(<ConfirmModal open={confirm} onClose={() => setConfirm(false)} onConfirm={remove} title="删除苹果推送密钥？"
        description="手机上的“号码托管”会收不到通知，锁屏也不响铃，要重新传密钥文件才能恢复"
        confirmLabel="删除" danger loading={busy === "delete"} />, document.body)}
    </fieldset>
  );
}

function PhoneList({ phones }: { phones: APNsPhone[] }) {
  const { pro } = usePrefs();
  return (
    <div>
      <p className="text-[13px] font-medium">能收到的手机</p>
      {phones.length === 0 ? (
        <p className="mt-1 text-[13px] text-muted">
          还没有手机
          <Link to={{ hash: "general" }} className="ml-3 text-accent hover:underline">
            去添加
          </Link>
        </p>
      ) : (
        <ul className="divide-y divide-line">
          {phones.map((p) => (
            <li key={p.id} className="flex flex-wrap items-baseline gap-x-3 py-2.5 text-sm">
              <span className={clsx("break-all", !p.registered && "text-muted")}>{p.name}</span>
              {!p.registered && <span className="text-[13px] text-warn">还收不到，打开“号码托管”允许通知就好</span>}
              {pro && p.registered && p.environment !== "production" && <span className="text-[13px] text-muted">开发版</span>}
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
