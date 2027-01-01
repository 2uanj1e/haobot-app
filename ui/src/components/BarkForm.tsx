import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, putBark, testBark, type BarkConfig, type BarkSettings, type NotifySettings } from "../lib/api";
import { soundName } from "../lib/sounds";
import { EnableRow, saveChannel, TryRow } from "./NotifySettings";
import { useEdits } from "./SaveBar";
import { Button, CopyButton, Field, Input, SecretInput, Segmented, Select } from "./ui";

const soundFields = [
  { field: "callSound", label: "来电铃声" },
  { field: "smsSound", label: "短信铃声" },
] as const;
type Action = "test" | (typeof soundFields)[number]["field"];
type Form = BarkConfig & { key: string | null; secret: string | null }; // null: keep the stored one

const fields = ({ enabled, server, link, openApp, callSound, smsSound }: BarkConfig): BarkConfig => ({ enabled, server, link, openApp, callSound, smsSound });

const put = async (body: BarkConfig & { key?: string | null; secret?: string | null }) => {
  await putBark(body);
  return api.get<NotifySettings>("/api/settings/notify");
};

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
  const [generated, setGenerated] = useState(false);
  const [web, setWeb] = useState(false); // 这个网页 is picked, its address may still be missing
  const [busy, setBusy] = useState<Action | null>(null);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const reset = () => {
    setGenerated(false);
    setWeb(false);
    setResult(null);
  };
  const { form, edit, dirty } = useEdits<Form>(
    { ...fields(data), key: null, secret: null },
    async (edits) => {
      if (opens === "web" && !link) throw new Error("还没填网页的地址");
      const said = await saveChannel(
        qc,
        "bark",
        ({ bark }) => (edits.key == null ? bark.hasKey : edits.key !== ""),
        ({ bark }, enabled) => put({ ...fields(bark), ...edits, enabled }),
      );
      reset();
      return said;
    },
    { name: "Bark", onDiscard: reset },
  );
  const { key, secret, server, link, openApp, callSound } = form;
  const opens = openApp ? "app" : link || web ? "web" : "bark";
  const hasSecret = secret === null ? data.hasSecret : secret !== "";
  const canPreview = data.hasKey && server === data.server && key === null && secret === null;

  const set = (change: Partial<Form>) => {
    edit(change);
    setResult(null);
  };
  const editSecret = (secret: string | null, visible = false) => {
    set({ secret });
    setGenerated(visible);
  };
  const pickOpens = (to: typeof opens) => {
    setWeb(to === "web");
    // The phone must reach the address, so this page's own only when it is one Bark takes.
    const here = window.location.protocol === "https:" ? window.location.origin : "";
    set({ openApp: to === "app", link: to === "app" ? data.link : to === "web" ? link || data.link || here : "" });
  };

  const run = async (what: Action) => {
    setBusy(what);
    setResult(null);
    try {
      const preview = what === "test" ? undefined : { sound: form[what], call: what === "callSound" };
      await testBark(preview);
      // Bark rings its default for the iPhone's own ringtone.
      const sound = preview?.sound === "system" ? "multiwayinvitation" : preview?.sound;
      const message = preview ? `铃声试听（${sound ? soundName(sound) : "Bark 默认"}）` : "测试消息";
      setResult({ ok: true, text: `${message}发出去了，去手机上看看` });
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  return (
    <fieldset disabled={busy !== null} className="min-w-0 space-y-4">
      {data.hasKey && <EnableRow enabled={data.enabled} put={({ bark }, enabled) => put({ ...fields(bark), enabled })} />}
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="设备码">
          <SecretInput value={key} onChange={(key) => set({ key })} stored={data.hasKey}
            hint={data.keyHint ? data.keyHint : "已保存"} placeholder="从 Bark 首页复制，整条地址也行" removable />
        </Field>
        <Field label="加密密钥" hint="在 Bark 的“推送加密”里选 AES128、CBC、pkcs7，Key 填同一串，IV 随便填 16 位">
          <div className="flex gap-2">
            <div className="min-w-0 flex-1">
              <SecretInput value={secret} onChange={editSecret} stored={data.hasSecret}
                hint="••••••••" placeholder="16 位" removable visible={generated} />
            </div>
            {generated && secret ? <CopyButton size="md" text={secret} /> : <Button onClick={() => editSecret(generateSecret(), true)}>生成一个</Button>}
          </div>
          {generated && secret && <p className="text-xs text-warn">保存后不再显示，先复制到 Bark 里</p>}
          {!hasSecret && <p className="text-xs text-warn">没填加密密钥，短信会以明文经过 Bark 的服务器</p>}
        </Field>
      </div>
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="点通知后打开" group hint={opens === "web" && "要填手机在外面也能打开的地址"}>
          <div className="flex min-h-10 items-center">
            <Segmented
              label="点通知后打开"
              value={opens}
              onChange={pickOpens}
              options={[
                { value: "bark", label: "Bark" },
                { value: "app", label: "号码托管 App" },
                { value: "web", label: "这个网页" },
              ]}
            />
          </div>
          {opens === "web" && (
            <Input aria-label="网页地址" value={link} onChange={(e) => { setWeb(true); set({ link: e.target.value.trim() }); }}
              placeholder="https://你的域名:端口" className="font-mono" />
          )}
        </Field>
        <Field label="服务器" hint="自己搭了 Bark 服务器才改" htmlFor="bark-server">
          <Input id="bark-server" value={server} onChange={(e) => set({ server: e.target.value.trim() })} placeholder="https://api.day.app" className="font-mono" />
        </Field>
      </div>
      <div className="space-y-2">
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {soundFields.map(({ field, label }) => (
            <Field key={field} label={label} htmlFor={`bark-${field}`}
              hint={field === "callSound" && callSound === "system" && "Bark 用不了 iPhone 的铃声，会响“多人通话”"}>
              <div className="flex gap-2">
                <Select id={`bark-${field}`} value={form[field]} onChange={(e) => set({ [field]: e.target.value })} className="min-w-0 flex-1 truncate">
                  {field === "smsSound" && <option value="">Bark 默认</option>}
                  {field === "callSound" && <option value="system">iPhone 的电话铃声</option>}
                  {data.sounds.map((sound) => <option key={sound} value={sound}>{soundName(sound)}</option>)}
                </Select>
                <Button aria-label={`试听${label}`} loading={busy === field} disabled={!canPreview} onClick={() => run(field)}>
                  试听
                </Button>
              </div>
            </Field>
          ))}
        </div>
        <p className="text-xs text-muted">
          {canPreview ? "试听会推到手机上，来电铃声会连续响" : "保存之后才能试听"}
        </p>
      </div>
      <TryRow loading={busy === "test"} disabled={dirty || !data.hasKey} onClick={() => run("test")} note={dirty ? "先保存再试" : undefined} result={result} />
    </fieldset>
  );
}
