import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Play, Save, Send } from "lucide-react";
import { api, putBark, testBark, type BarkConfig, type BarkSettings, type NotifySettings } from "../lib/api";
import { EnableRow, Result, SecretInput } from "./NotifySettings";
import { Button, CopyButton, Field, Input, Select, Switch } from "./ui";

const soundFields = [
  { field: "callSound", label: "来电铃声" },
  { field: "smsSound", label: "短信铃声" },
] as const;
type Action = "save" | "test" | (typeof soundFields)[number]["field"];

function generateSecret() {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";
  const limit = 256 - (256 % alphabet.length);
  let value = "";
  while (value.length < 16) {
    const bytes = crypto.getRandomValues(new Uint8Array(16 - value.length));
    for (const byte of bytes) {
      if (byte < limit) value += alphabet[byte % alphabet.length];
    }
  }
  return value;
}

// BarkForm edits the Bark destination and sends a test using the saved settings.
export function BarkForm({ data }: { data: BarkSettings }) {
  const qc = useQueryClient();
  const [draft, setDraft] = useState<Partial<BarkConfig>>({});
  const form = { ...data, ...draft };
  const { enabled, server, link, openApp, callSound, smsSound } = form;
  const [key, setKey] = useState<string | null>(null);
  const [secret, setSecret] = useState<string | null>(null);
  const [generated, setGenerated] = useState(false);
  const [busy, setBusy] = useState<Action | null>(null);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const hasSecret = secret === null ? data.hasSecret : secret !== "";
  const hasKey = key === null ? data.hasKey : key !== "";
  const destinationDirty = server !== data.server || key !== null || secret !== null;
  const dirty = destinationDirty || enabled !== data.enabled || link !== data.link || openApp !== data.openApp ||
    callSound !== data.callSound || smsSound !== data.smsSound;
  const canPreview = data.hasKey && !destinationDirty;

  const edit = (change: typeof draft) => {
    setDraft({ ...draft, ...change });
    setResult(null);
  };
  const editSecret = (value: string | null, visible = false) => {
    setSecret(value);
    setGenerated(visible);
    setResult(null);
  };

  const run = async (what: Action) => {
    setBusy(what);
    setResult(null);
    try {
      if (what === "save") {
        await putBark({ enabled, server, link, openApp, callSound, smsSound, key, secret });
        const next = await api.get<NotifySettings>("/api/settings/notify");
        qc.setQueryData(["notify"], next);
        setDraft({});
        setKey(null);
        setSecret(null);
        setGenerated(false);
        setResult({ ok: true, text: "Bark 设置已保存" });
      } else {
        const preview = what === "test" ? undefined : { sound: form[what], call: what === "callSound" };
        const { latencyMs } = await testBark(preview);
        const message = preview ? `铃声试听（${preview.sound || "Bark 默认"}）` : "测试消息";
        setResult({ ok: true, text: `${message}已发送，耗时 ${latencyMs} ms，请在 Bark App 里查看` });
      }
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  return (
    <fieldset disabled={busy !== null} className="min-w-0 space-y-4">
      <EnableRow checked={enabled} onChange={(v) => edit({ enabled: v })}
        warn={enabled && !hasSecret ? "没有填加密密钥，短信内容会以明文经过 Bark 的服务器" : !enabled && hasKey} />
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="设备码">
          <SecretInput value={key} onChange={(v) => { setKey(v); setResult(null); }} stored={data.hasKey}
            hint={data.keyHint ? `已保存 · ${data.keyHint}` : "已保存"} placeholder="从 Bark App 首页复制，整条推送地址粘进来也行" removable />
        </Field>
        <Field label="推送加密密钥（建议填）" hint="在 Bark App 的「推送加密」里选 AES128、CBC、pkcs7，Key 填同一串，IV 任填 16 位">
          <div className="flex gap-2">
            <div className="min-w-0 flex-1">
              <SecretInput value={secret} onChange={editSecret} stored={data.hasSecret}
                hint="已保存" placeholder="推送加密密钥" removable visible={generated} />
            </div>
            <Button onClick={() => editSecret(generateSecret(), true)}>生成一个</Button>
          </div>
          {generated && secret && (
            <div className="space-y-1.5">
              <div className="flex flex-wrap items-center gap-2">
                <code className="min-w-0 max-w-full font-mono text-sm break-all select-all">{secret}</code>
                <CopyButton text={secret} />
              </div>
              <p className="text-xs text-muted">保存后不再显示，请先复制到 Bark App 的「推送加密」里</p>
            </div>
          )}
        </Field>
      </div>
      <div className="flex items-center justify-between gap-3 rounded-xl bg-panel-2 px-3 py-2.5 ring-1 ring-line">
        <div>
          <div className="text-sm font-medium">点通知打开手机 App</div>
          <div className="text-[11px] text-muted">手机装好『号码托管』以后再开</div>
        </div>
        <Switch checked={openApp} onChange={(v) => edit({ openApp: v })} label="点通知打开手机 App" />
      </div>
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="点通知时打开" hint="填这个管理页的外网地址。留空则点通知只打开 Bark" htmlFor="bark-link">
          <Input id="bark-link" disabled={openApp} value={link} onChange={(e) => edit({ link: e.target.value })} placeholder="https://你的域名:端口" className="font-mono" />
        </Field>
        <Field label="服务器" hint="自己搭了 Bark 服务器才需要改" htmlFor="bark-server">
          <Input id="bark-server" value={server} onChange={(e) => edit({ server: e.target.value })} placeholder="https://api.day.app" className="font-mono" />
        </Field>
      </div>
      <div className="space-y-2">
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {soundFields.map(({ field, label }) => (
            <Field key={field} label={label} htmlFor={`bark-${field}`}>
              <div className="flex gap-2">
                <Select id={`bark-${field}`} value={form[field]} onChange={(e) => edit({ [field]: e.target.value })} className="min-w-0 flex-1 truncate">
                  {field === "smsSound" && <option value="">Bark 默认</option>}
                  {field === "callSound" && <option value="system">跟随 iPhone（只对号码托管 App；Bark 用默认铃声）</option>}
                  {data.sounds.map((sound) => <option key={sound} value={sound}>{sound}</option>)}
                </Select>
                <Button icon={Play} aria-label={`试听${label}`} loading={busy === field} disabled={!canPreview} onClick={() => run(field)}>
                  试听
                </Button>
              </div>
            </Field>
          ))}
        </div>
        <p className="text-xs text-muted">
          {canPreview ? "试听会向已保存的设备发送推送，来电试听会连续响铃。" : "请先保存设备码和推送设置，再试听铃声。"}
        </p>
      </div>
      <Result result={result} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button icon={Send} loading={busy === "test"} disabled={dirty || !data.hasKey} title={dirty ? "请先保存修改再发送测试" : undefined} onClick={() => run("test")}>
          发送测试
        </Button>
        <Button variant="primary" icon={Save} loading={busy === "save"} disabled={!dirty} onClick={() => run("save")}>
          保存
        </Button>
      </div>
    </fieldset>
  );
}
