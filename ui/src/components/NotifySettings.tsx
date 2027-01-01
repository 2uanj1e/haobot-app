import clsx from "clsx";
import { useEffect, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";
import { api, Unclassified, type ClassifierSettings, type NotifyRules, type NotifySettings, type TelegramChat, type TelegramConfig, type WebhookKind, type WebhookSettings } from "../lib/api";
import { categoryIcon } from "../lib/categories";
import { usePrefs } from "../lib/prefs";
import { ApplePushForm } from "./ApplePushForm";
import { BarkForm } from "./BarkForm";
import { Alert, Button, Card, CardBody, CardHeader, CheckChip, Field, Input, Outcome, Radio, Spinner, Switch, SwitchRow, useToast } from "./ui";

type Kind = "apple" | "bark" | "telegram" | WebhookKind;

const channels: { kind: Kind; name: string; mark: string; color: string; note?: string }[] = [
  { kind: "apple", name: "号码托管 App", mark: "号", color: "bg-accent-fill", note: "锁屏也能响铃接电话" },
  { kind: "bark", name: "Bark", mark: "B", color: "bg-[#FF3B30]", note: "来电连续响铃" },
  { kind: "telegram", name: "Telegram", mark: "TG", color: "bg-[#229ED9]", note: "国内网络要代理" },
  { kind: "feishu", name: "飞书", mark: "飞", color: "bg-[#3370FF]" },
  { kind: "dingtalk", name: "钉钉", mark: "钉", color: "bg-[#0089FF]" },
  { kind: "wecom", name: "企业微信", mark: "企", color: "bg-[#07C160]" },
];

function channelState(data: NotifySettings, kind: Kind): { configured: boolean; enabled: boolean } {
  if (kind === "apple") return { configured: data.apple.configured, enabled: data.apple.configured };
  if (kind === "bark") return { configured: data.bark.hasKey, enabled: data.bark.enabled };
  if (kind === "telegram") return { configured: data.telegram.hasToken && !!data.telegram.chatId, enabled: data.telegram.enabled };
  return { configured: data[kind].hasUrl, enabled: data[kind].enabled };
}

export function useNotify() {
  return useQuery({ queryKey: ["notify"], queryFn: () => api.get<NotifySettings>("/api/settings/notify") });
}

// activeChannels counts the channels that are on and set up.
export function activeChannels(data?: NotifySettings): number {
  if (!data) return 0;
  return channels.filter((c) => {
    const s = channelState(data, c.kind);
    return s.configured && s.enabled;
  }).length;
}

export function NotifySection() {
  const { data } = useNotify();
  if (!data) {
    return (
      <Card className="flex h-40 items-center justify-center">
        <Spinner />
      </Card>
    );
  }
  return (
    <div className="space-y-5">
      <ChannelsCard data={data} />
      <RulesCard data={data} />
    </div>
  );
}

// ---------------- Channels ----------------

function ChannelsCard({ data }: { data: NotifySettings }) {
  const [open, setOpen] = useState<Kind | null>(() => channels.find((c) => channelState(data, c.kind).configured)?.kind ?? null);
  return (
    <Card>
      <CardHeader title="推送到哪里" />
      <ul className="divide-y divide-line px-5 pt-1">
        {channels.map((c) => {
          const s = channelState(data, c.kind);
          const expanded = open === c.kind;
          return (
            <li key={c.kind}>
              <button type="button" aria-expanded={expanded} onClick={() => setOpen(expanded ? null : c.kind)} className="group flex w-full items-center gap-3 py-3 text-left">
                <span className={clsx("flex size-8 shrink-0 items-center justify-center rounded-md text-[13px] font-semibold text-white", c.color)}>{c.mark}</span>
                <span className="text-[15px] font-medium group-hover:text-accent">{c.name}</span>
                {c.note && <span className="truncate text-[13px] text-muted">{c.note}</span>}
                <span className="ml-auto shrink-0 text-sm text-muted">{s.configured && (s.enabled ? "开" : "关")}</span>
                <ChevronDown className={clsx("size-4 shrink-0 text-subtle transition", !expanded && "-rotate-90")} />
              </button>
              {expanded && (
                <div className="pt-1 pb-5 sm:pl-11">
                  {c.kind === "apple" ? <ApplePushForm /> : c.kind === "bark" ? <BarkForm data={data.bark} /> : c.kind === "telegram" ? <TelegramForm data={data} /> : <WebhookForm kind={c.kind} data={data[c.kind]} />}
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

// EnableRow toggles delivery to a channel.
export function EnableRow({ checked, onChange, warn }: { checked: boolean; onChange: (v: boolean) => void; warn?: boolean | string }) {
  const warning = warn === true ? "都填好了，但开关关着，不会发消息" : warn;
  return (
    <div className="flex items-center justify-between gap-3">
      <div>
        <p className="text-sm font-medium">推送到这里</p>
        {warning && <p className="text-[13px] text-warn">{warning}</p>}
      </div>
      <Switch checked={checked} onChange={onChange} label="推送到这里" />
    </div>
  );
}

function Steps({ children }: { children: ReactNode }) {
  return <ol className="list-decimal space-y-1 pl-5 text-[13px] leading-relaxed text-muted">{children}</ol>;
}

// SecretInput edits a stored secret without showing it: null keeps the
// stored value, "" removes it.
export function SecretInput({ value, onChange, stored, hint, placeholder, removable, visible }: { value: string | null; onChange: (v: string | null) => void; stored: boolean; hint: string; placeholder: string; removable?: boolean; visible?: boolean }) {
  if (value === null && stored) {
    return (
      <div className="flex gap-2">
        <Input value={hint} disabled className="font-mono" />
        <Button onClick={() => onChange("")}>更换</Button>
      </div>
    );
  }
  return (
    <div className="flex gap-2">
      <Input type={visible ? "text" : "password"} value={value ?? ""} onChange={(e) => onChange(e.target.value.trim())} placeholder={placeholder} className="font-mono" autoComplete="off" />
      {value !== null && stored && (
        <Button variant="ghost" onClick={() => onChange(null)}>
          取消
        </Button>
      )}
      {removable && value === "" && stored && <span className="self-center text-xs whitespace-nowrap text-warn">留空保存会删除</span>}
    </div>
  );
}

const telegramFields = (d: TelegramConfig): TelegramConfig => ({ enabled: d.enabled, chatId: d.chatId, proxy: d.proxy, apiBase: d.apiBase });
const chatType: Record<TelegramChat["type"], string> = { private: "私聊", group: "群组", supergroup: "群组", channel: "频道" };

function TelegramForm({ data: all }: { data: NotifySettings }) {
  const data = all.telegram;
  const { pro } = usePrefs();
  const toast = useToast();
  const qc = useQueryClient();
  const [form, setForm] = useState<TelegramConfig>(() => telegramFields(data));
  const [token, setToken] = useState<string | null>(null);
  const [busy, setBusy] = useState<"save" | "test" | "chats" | null>(null);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const [chats, setChats] = useState<TelegramChat[] | null>(null);

  const set = (patch: Partial<TelegramConfig>) => {
    setForm({ ...form, ...patch });
    setResult(null);
  };
  const payload = () => ({ ...form, token: token === null ? undefined : token });
  const dirty = token !== null || JSON.stringify(form) !== JSON.stringify(telegramFields(data));
  const ready = (data.hasToken || !!token) && !!form.chatId;

  const run = async (kind: "save" | "test" | "chats") => {
    setBusy(kind);
    setResult(null);
    try {
      if (kind === "save") {
        const next = await api.put<NotifySettings>("/api/settings/notify/telegram", payload());
        qc.setQueryData(["notify"], next);
        setForm(telegramFields(next.telegram));
        setToken(null);
        if (next.telegram.enabled) toast.ok("Telegram 推送已开启");
        else toast.info("保存了，但开关关着，不会发消息");
      } else if (kind === "test") {
        const r = await api.post<{ bot: string; latencyMs: number }>("/api/settings/notify/telegram/test", payload());
        setResult({ ok: true, text: `@${r.bot} 发出去了，去 Telegram 看看` });
      } else {
        const r = await api.post<{ bot: string; chats: TelegramChat[] }>("/api/settings/notify/telegram/chats", payload());
        setChats(r.chats);
        if (r.chats.length === 0) setResult({ ok: false, text: `@${r.bot} 还没收到过消息。先在 Telegram 里给它发 /start（群组就拉它进群，再发一条消息），然后再点“获取”` });
        else if (r.chats.length === 1 && !form.chatId) set({ chatId: String(r.chats[0].id) });
      }
    } catch (e) {
      if (kind === "save") toast.error((e as Error).message);
      else setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="space-y-4">
      <EnableRow checked={form.enabled} onChange={(v) => set({ enabled: v })} warn={!form.enabled && ready} />
      <Steps>
        <li>在 Telegram 里给 @BotFather 发 /newbot，把它给的 Token 填到下面。</li>
        <li>给你的机器人发 /start。要推到群里，就拉它进群再发一条消息。</li>
        <li>点“获取”找到 Chat ID，保存。</li>
      </Steps>
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="Bot Token" hint="加密存在本机，页面上不会显示">
          <SecretInput value={token} onChange={setToken} stored={data.hasToken} hint={data.tokenHint} placeholder="123456789:AAE..." />
        </Field>
        <Field label="Chat ID" hint="频道填 @频道用户名">
          <div className="flex gap-2">
            <Input value={form.chatId} onChange={(e) => set({ chatId: e.target.value.trim() })} placeholder="123456789" className="font-mono" />
            <Button loading={busy === "chats"} onClick={() => run("chats")}>
              获取
            </Button>
          </div>
        </Field>
      </div>
      {chats && chats.length > 0 && (
        <div role="radiogroup" aria-label="推给谁" className="divide-y divide-line">
          {chats.map((c) => (
            <button
              key={c.id}
              type="button"
              role="radio"
              aria-checked={form.chatId === String(c.id)}
              onClick={() => set({ chatId: String(c.id) })}
              className="flex w-full items-center gap-3 py-2 text-left text-sm"
            >
              <Radio on={form.chatId === String(c.id)} />
              {c.title || "（无名称）"}
              <span className="text-[13px] text-muted">{chatType[c.type] ?? c.type}</span>
              <span className="ml-auto font-mono text-xs text-subtle">{c.id}</span>
            </button>
          ))}
        </div>
      )}
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="代理" hint="路由器已经代理就留空">
          <Input value={form.proxy} onChange={(e) => set({ proxy: e.target.value.trim() })} placeholder="socks5://127.0.0.1:7890" className="font-mono" />
        </Field>
        {pro && (
          <Field label="Bot API 地址" hint="一般留空">
            <Input value={form.apiBase} onChange={(e) => set({ apiBase: e.target.value.trim() })} placeholder="https://api.telegram.org" className="font-mono" />
          </Field>
        )}
      </div>
      <Outcome result={result} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="ghost" loading={busy === "test"} onClick={() => run("test")}>
          发一条试试
        </Button>
        <Button variant="primary" loading={busy === "save"} disabled={!dirty} onClick={() => run("save")}>
          保存
        </Button>
      </div>
    </div>
  );
}

const webhookGuide: Record<WebhookKind, { steps: ReactNode[]; placeholder: string; secret?: string }> = {
  feishu: {
    steps: [
      "在飞书群里打开“更多 → 设置 → 群机器人 → 添加机器人”，选“自定义机器人”。没有这一项，就是企业管理员关掉了。",
      "安全设置选“签名校验”，把密钥填到下面；或者选“自定义关键词”，填“号小助”。",
      "复制 Webhook 地址，填到下面。",
    ],
    placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/…",
    secret: "签名校验的密钥",
  },
  dingtalk: {
    steps: [
      "在钉钉群里打开“设置 → 机器人 → 添加机器人”，选“自定义”。",
      "安全设置选“加签”，把 SEC 开头的密钥填到下面；或者选“自定义关键词”，填“号小助”。",
      "复制 Webhook 地址，填到下面。一个机器人每分钟最多发 20 条。",
    ],
    placeholder: "https://oapi.dingtalk.com/robot/send?access_token=…",
    secret: "SEC 开头的加签密钥",
  },
  wecom: {
    steps: [
      "在企业微信群里点右上角，选“添加群机器人 → 新创建一个机器人”。",
      "复制它的 Webhook 地址，填到下面。一个机器人每分钟最多发 20 条。",
    ],
    placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…",
  },
};

function WebhookForm({ kind, data }: { kind: WebhookKind; data: WebhookSettings }) {
  const toast = useToast();
  const qc = useQueryClient();
  const guide = webhookGuide[kind];
  const label = channels.find((c) => c.kind === kind)!.name;
  const [enabled, setEnabled] = useState(data.enabled);
  const [url, setUrl] = useState<string | null>(null);
  const [secret, setSecret] = useState<string | null>(null);
  const [busy, setBusy] = useState<"save" | "test" | null>(null);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const dirty = enabled !== data.enabled || url !== null || secret !== null;
  const payload = () => ({ enabled, url: url ?? undefined, secret: secret ?? undefined });

  const run = async (what: "save" | "test") => {
    setBusy(what);
    setResult(null);
    try {
      if (what === "save") {
        const next = await api.put<NotifySettings>(`/api/settings/notify/${kind}`, payload());
        qc.setQueryData(["notify"], next);
        setEnabled(next[kind].enabled);
        setUrl(null);
        setSecret(null);
        if (next[kind].enabled) toast.ok(`${label}推送已开启`);
        else toast.info("保存了，但开关关着，不会发消息");
      } else {
        await api.post(`/api/settings/notify/${kind}/test`, payload());
        setResult({ ok: true, text: `发出去了，去${label}群里看看` });
      }
    } catch (e) {
      if (what === "save") toast.error((e as Error).message);
      else setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="space-y-4">
      <EnableRow
        checked={enabled}
        onChange={(v) => {
          setEnabled(v);
          setResult(null);
        }}
        warn={!enabled && (data.hasUrl || !!url)}
      />
      <Steps>
        {guide.steps.map((s, i) => (
          <li key={i}>{s}</li>
        ))}
      </Steps>
      <div className={clsx("grid gap-4", guide.secret && "lg:grid-cols-2")}>
        <Field label="Webhook 地址" hint="里面有机器人的密钥，加密存在本机，页面上不会显示">
          <SecretInput value={url} onChange={(v) => (setUrl(v), setResult(null))} stored={data.hasUrl} hint={data.urlHint} placeholder={guide.placeholder} />
        </Field>
        {guide.secret && (
          <Field label="签名密钥" hint={`没开${kind === "feishu" ? "签名校验" : "加签"}就留空`}>
            <SecretInput value={secret} onChange={(v) => (setSecret(v), setResult(null))} stored={data.hasSecret} hint="••••••••" placeholder={guide.secret} removable />
          </Field>
        )}
      </div>
      <Outcome result={result} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="ghost" loading={busy === "test"} disabled={!data.hasUrl && !url} onClick={() => run("test")}>
          发一条试试
        </Button>
        <Button variant="primary" loading={busy === "save"} disabled={!dirty} onClick={() => run("save")}>
          保存
        </Button>
      </div>
    </div>
  );
}

// ---------------- Rules ----------------

// noisy are the default categories most people do not want pushed.
const noisy = ["营销推广", "推销骚扰"];
const callNoise = ["推销广告", "疑似诈骗"];

function RulesCard({ data }: { data: NotifySettings }) {
  const toast = useToast();
  const qc = useQueryClient();
  const { data: classifier } = useQuery({ queryKey: ["classifier"], queryFn: () => api.get<ClassifierSettings>("/api/settings/classifier") });
  const [form, setForm] = useState<NotifyRules>(data.rules);
  const [busy, setBusy] = useState(false);
  const saved = JSON.stringify(data.rules);
  useEffect(() => setForm(JSON.parse(saved)), [saved]);

  const set = (patch: Partial<NotifyRules>) => setForm({ ...form, ...patch });
  const dirty = JSON.stringify(form) !== saved;
  const categories = classifier?.categories ?? [];
  const all = [...categories.map((c) => c.name), Unclassified];
  const toggleCall = (name: string) =>
    set({ skipCallCategories: form.skipCallCategories.includes(name) ? form.skipCallCategories.filter((c) => c !== name) : [...form.skipCallCategories, name] });
  const toggle = (name: string) => set({ skipCategories: form.skipCategories.includes(name) ? form.skipCategories.filter((c) => c !== name) : [...form.skipCategories, name] });
  const none = activeChannels(data) === 0;

  const save = async () => {
    setBusy(true);
    try {
      const next = await api.put<NotifySettings>("/api/settings/notify/rules", form);
      qc.setQueryData(["notify"], next);
      toast.ok("已保存");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader title="推送哪些" />
      <CardBody className="pt-2">
        {none && (
          <Alert tone="warn" title="现在什么都不会推送">
            上面还没有开着的渠道，先设好一个。
          </Alert>
        )}

        <div className="divide-y divide-line">
          <SwitchRow label="来电" hint="电话一响就推" checked={form.ringing} onChange={(v) => set({ ringing: v })} />
          <SwitchRow label="未接来电" checked={form.missed} onChange={(v) => set({ missed: v })} />
          <SwitchRow label="某张卡接不到电话" hint="断开满 5 分钟时，和恢复时" checked={!form.skipOutages} onChange={(v) => set({ skipOutages: !v })} />
          <div>
            <SwitchRow label="AI 接听后的小结" checked={form.summaries} onChange={(v) => set({ summaries: v })} />
            {form.summaries && (
              <div className="space-y-2 pb-4">
                <Pick
                  label="推送哪些来电的小结"
                  presets={[
                    ["全部", []],
                    ["不要推销和诈骗", callNoise.filter((c) => data.callCategories.includes(c))],
                  ]}
                  skipped={form.skipCallCategories}
                  onChange={(skipCallCategories) => set({ skipCallCategories })}
                >
                  {[...data.callCategories, Unclassified].map((c) => (
                    <CheckChip key={c} checked={!form.skipCallCategories.includes(c)} onChange={() => toggleCall(c)}>
                      {c === Unclassified ? "还没分类的" : c}
                    </CheckChip>
                  ))}
                </Pick>
                {form.skipCallCategories.length > 0 && <SwitchRow label="AI 觉得紧急的，哪一类都推" checked={!form.skipUrgentToo} onChange={(v) => set({ skipUrgentToo: !v })} />}
              </div>
            )}
          </div>
          <div>
            <SwitchRow label="短信" hint="原文会经过对应平台的服务器" checked={form.sms} onChange={(v) => set({ sms: v })} />
            {form.sms && (
              <div className="space-y-2 pb-2">
                {classifier ? (
                  <Pick
                    label="推送哪些短信"
                    presets={[
                      ["全部", []],
                      ["不要广告和推销", noisy.filter((n) => all.includes(n))],
                      ...(all.includes("验证码") ? [["只要验证码", all.filter((n) => n !== "验证码")] as [string, string[]]] : []),
                    ]}
                    skipped={form.skipCategories}
                    onChange={(skipCategories) => set({ skipCategories })}
                  >
                    {categories.map((c) => (
                      <CheckChip key={c.name} icon={categoryIcon(c.name)} title={c.description} checked={!form.skipCategories.includes(c.name)} onChange={() => toggle(c.name)}>
                        {c.name}
                      </CheckChip>
                    ))}
                    <CheckChip icon={categoryIcon("")} title="分类没开、出错，或 20 秒内没结果的" checked={!form.skipCategories.includes(Unclassified)} onChange={() => toggle(Unclassified)}>
                      还没分类的
                    </CheckChip>
                  </Pick>
                ) : (
                  <Spinner />
                )}
                <SwitchRow label="把验证码盖住" hint="通知里显示成 ••••••" checked={form.maskCodes} onChange={(v) => set({ maskCodes: v })} />
              </div>
            )}
          </div>
        </div>

        <div className="mt-3 flex justify-end">
          <Button variant="primary" loading={busy} disabled={!dirty} onClick={save}>
            保存
          </Button>
        </div>
      </CardBody>
    </Card>
  );
}

// Pick chooses categories one by one, or by a usual set of them.
function Pick({ label, presets, skipped, onChange, children }: { label: string; presets: [string, string[]][]; skipped: string[]; onChange: (skip: string[]) => void; children: ReactNode }) {
  const same = (skip: string[]) => skip.length === skipped.length && skip.every((c) => skipped.includes(c));
  return (
    <div role="group" aria-label={label}>
      <div className="flex flex-wrap gap-2">{children}</div>
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-[13px]">
        {presets
          .filter(([, skip]) => !same(skip))
          .map(([name, skip]) => (
            <button key={name} type="button" onClick={() => onChange(skip)} className="text-accent hover:underline">
              {name}
            </button>
          ))}
      </div>
    </div>
  );
}
