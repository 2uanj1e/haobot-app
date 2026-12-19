import { useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { FileKey2, Save, Send, Trash2 } from "lucide-react";
import { deleteAPNs, getAPNs, putAPNs, testAPNs, type APNsPhone, type APNsSettings } from "../lib/api";
import { ago } from "../lib/format";
import { Result } from "./NotifySettings";
import { Badge, Button, ConfirmModal, Field, Input, Spinner } from "./ui";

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
      setResult({ ok: true, text: "已保存。在手机上打开号码托管并允许通知，再点「发送测试通知」" });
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
      if (r.sent > 0) lines.unshift(`已发到 ${r.sent} 台手机，请在手机上查看`);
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
      <p className="text-xs leading-relaxed text-muted">
        手机上的号码托管靠它收通知，锁屏时来电也像普通电话一样响铃。内容在号小助加密，只有你的手机能解开，苹果只看到「有一条新通知」。
      </p>
      {editing ? (
        <>
          <ol className="list-decimal space-y-1 pl-5 text-xs leading-relaxed text-muted">
            <li>在苹果开发者网站的「Certificates, Identifiers &amp; Profiles → Keys」新建一个密钥，勾选 Apple Push Notifications service (APNs)，下载 .p8 文件。文件只能下载一次，请保管好。</li>
            <li>团队编号在开发者网站右上角或「Membership」页面里；选好文件后密钥编号会自动填上。</li>
            <li>保存后在手机上打开号码托管并允许通知，再发一条测试通知。</li>
          </ol>
          <div className="grid gap-4 lg:grid-cols-2">
            <Field label="团队编号" error={idError(teamId)} htmlFor="apns-team">
              <Input id="apns-team" value={teamId} onChange={(e) => { setTeamId(e.target.value.trim().toUpperCase()); setResult(null); }}
                placeholder="ABCDE12345" className="font-mono" autoComplete="off" spellCheck={false} />
            </Field>
            <Field label="密钥编号" hint="就是文件名 AuthKey_ 后面那 10 位" error={idError(keyId)} htmlFor="apns-key">
              <Input id="apns-key" value={keyId} onChange={(e) => { setKeyId(e.target.value.trim().toUpperCase()); setResult(null); }}
                placeholder="FGHIJ67890" className="font-mono" autoComplete="off" spellCheck={false} />
            </Field>
          </div>
          <Field label="密钥文件" hint={file ? "只保存在号小助（加密），页面不会显示内容" : data.configured ? "不选就沿用现在的密钥文件" : "从苹果开发者网站下载的 .p8 文件"}>
            <div className="flex flex-wrap items-center gap-2">
              <Button icon={FileKey2} onClick={() => picker.current?.click()}>
                {file ? "换一个文件" : "选择 .p8 文件"}
              </Button>
              {file && <span className="min-w-0 text-sm break-all">{file.name}</span>}
              <input ref={picker} type="file" accept=".p8" className="hidden"
                onChange={(e) => { void pick(e.target.files?.[0]); e.target.value = ""; }} />
            </div>
          </Field>
        </>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-panel-2 px-3 py-2.5 ring-1 ring-line">
          <div className="min-w-0 text-sm">
            已设置 · 密钥编号 <span className="font-mono">{data.keyId}</span>
            <div className="text-[11px] text-muted">团队编号 <span className="font-mono">{data.teamId}</span></div>
          </div>
          <div className="flex gap-2">
            <Button size="sm" onClick={() => { setEditing(true); setResult(null); }}>更换</Button>
            <Button size="sm" variant="ghost" icon={Trash2} onClick={() => setConfirm(true)}>删除</Button>
          </div>
        </div>
      )}
      <Result result={result} />
      <div className="flex flex-wrap justify-end gap-2">
        {editing ? (
          <>
            {data.configured && <Button variant="ghost" onClick={cancel}>取消</Button>}
            <Button variant="primary" icon={Save} loading={busy === "save"} disabled={!canSave} onClick={save}>
              保存
            </Button>
          </>
        ) : (
          <Button icon={Send} loading={busy === "test"} disabled={!data.phones.some((p) => p.registered)}
            title={data.phones.some((p) => p.registered) ? undefined : "还没有手机登记"} onClick={test}>
            发送测试通知
          </Button>
        )}
      </div>
      <PhoneList phones={data.phones} />
      {/* The settings tab's animation would otherwise confine the modal to this card. */}
      {createPortal(<ConfirmModal open={confirm} onClose={() => setConfirm(false)} onConfirm={remove} title="删除苹果推送密钥？"
        description="删除后手机上的号码托管收不到通知，锁屏也不会响铃，直到重新上传密钥文件"
        confirmLabel="删除" danger loading={busy === "delete"} />, document.body)}
    </fieldset>
  );
}

function PhoneList({ phones }: { phones: APNsPhone[] }) {
  return (
    <div className="space-y-2">
      <div className="text-[13px] font-medium">手机</div>
      {phones.length === 0 ? (
        <p className="text-xs text-muted">还没有配对手机，先在「手机 App」里添加</p>
      ) : (
        <ul className="divide-y divide-line rounded-xl ring-1 ring-line">
          {phones.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2.5">
              <span className="min-w-0 flex-1 text-sm font-medium break-all">{p.name}</span>
              {p.registered ? <Badge tone="ok">已登记</Badge> : <Badge>还没登记</Badge>}
              {p.registered && <Badge>{p.environment === "production" ? "正式版" : "开发版"}</Badge>}
              {p.lastError && (
                <p className="w-full text-[11px] text-bad">
                  {p.lastErrorAt ? `${ago(p.lastErrorAt)}失败：` : "失败："}
                  {p.lastError}
                </p>
              )}
            </li>
          ))}
        </ul>
      )}
      {phones.some((p) => !p.registered) && <p className="text-[11px] text-subtle">还没登记的手机：打开号码托管并允许通知，就会自动登记。</p>}
    </div>
  );
}
