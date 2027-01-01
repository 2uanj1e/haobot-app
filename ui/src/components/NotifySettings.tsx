import clsx from "clsx";
import { useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";
import { api, Unclassified, type NotifySettings, type TelegramChat, type TelegramConfig, type WebhookKind, type WebhookSettings } from "../lib/api";
import { spamCategories } from "../lib/categories";
import { usePrefs } from "../lib/prefs";
import { classifierQuery } from "../lib/queries";
import { saveSettings } from "../lib/saveSettings";
import { ApplePushForm } from "./ApplePushForm";
import { BarkForm } from "./BarkForm";
import { useAtOnce, useEdits } from "./SaveBar";
import { Button, Card, CardBody, CardHeader, CheckChip, Choices, Field, Input, LoadError, Outcome, Radio, SecretInput, Spinner, SwitchRow } from "./ui";

type Kind = "apple" | "bark" | "telegram" | WebhookKind;

const channels: { kind: Kind; name: string; note?: string }[] = [
  { kind: "apple", name: "号码托管 App", note: "锁屏也能响铃接电话" },
  { kind: "bark", name: "Bark", note: "来电连续响铃" },
  { kind: "telegram", name: "Telegram", note: "国内网络要代理" },
  { kind: "feishu", name: "飞书" },
  { kind: "dingtalk", name: "钉钉" },
  { kind: "wecom", name: "企业微信" },
];

// spaced puts a space where Latin letters meet Chinese ones.
export const spaced = (text: string) => text.replace(/\w(?=\p{Script=Han})|\p{Script=Han}(?=\w)/gu, "$& ");

function channelState(data: NotifySettings, kind: Kind): { configured: boolean; enabled: boolean } {
  if (kind === "apple") return { configured: data.apple.configured, enabled: data.apple.configured };
  if (kind === "bark") return { configured: data.bark.hasKey, enabled: data.bark.enabled };
  if (kind === "telegram") return { configured: data.telegram.hasToken && !!data.telegram.chatId, enabled: data.telegram.enabled };
  return { configured: data[kind].hasUrl, enabled: data[kind].enabled };
}

const notifyQuery = { queryKey: ["notify"], queryFn: () => api.get<NotifySettings>("/api/settings/notify") };

export function useNotify() {
  return useQuery(notifyQuery);
}

// saveNotify saves one part of the settings; put is given them as they are now.
function saveNotify(qc: QueryClient, put: (saved: NotifySettings) => Promise<NotifySettings>) {
  return saveSettings(qc, notifyQuery, put);
}

// saveChannel saves a channel's form. One that gets complete for the first time
// is meant to be used, so it is on from then; later its switch decides.
export async function saveChannel(qc: QueryClient, kind: Kind, complete: (saved: NotifySettings) => boolean, put: (saved: NotifySettings, enabled: boolean) => Promise<NotifySettings>) {
  let opened = false;
  await saveNotify(qc, (saved) => {
    const { configured, enabled } = channelState(saved, kind);
    opened = !configured && complete(saved);
    return put(saved, opened || (enabled && complete(saved)));
  });
  if (opened) return openedText(kind);
}

export const openedText = (kind: Kind) => spaced(`${channels.find((c) => c.kind === kind)!.name}推送开了`);

const isOn = (data: NotifySettings, kind: Kind) => {
  const s = channelState(data, kind);
  return s.configured && s.enabled;
};

// activeChannels counts the channels that are on and set up.
export function activeChannels(data?: NotifySettings): number {
  return data ? channels.filter((c) => isOn(data, c.kind)).length : 0;
}

export function NotifySection() {
  const notify = useNotify();
  const { data } = notify;
  if (!data) return <Card className="flex min-h-40 items-center justify-center">{notify.isError ? <LoadError query={notify} /> : <Spinner />}</Card>;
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
  // A form that is folded away stays, with what was typed into it.
  const [opened, setOpened] = useState<Kind[]>(open ? [open] : []);
  const toggle = (kind: Kind) => {
    setOpen(open === kind ? null : kind);
    if (!opened.includes(kind)) setOpened([...opened, kind]);
  };
  return (
    <Card>
      <CardHeader title="推送到哪里" />
      <ul className="divide-y divide-line px-5 pt-1">
        {channels.map((c) => {
          const s = channelState(data, c.kind);
          const expanded = open === c.kind;
          return (
            <li key={c.kind}>
              <button type="button" aria-expanded={expanded} onClick={() => toggle(c.kind)} className="group flex w-full items-center gap-3 py-3 text-left">
                <span className="shrink-0 text-[15px] font-medium group-hover:text-accent">{c.name}</span>
                {c.note && <span className="truncate text-[13px] text-muted">{c.note}</span>}
                <span className="ml-auto shrink-0 text-sm text-muted">{s.configured && (s.enabled ? "开" : "关")}</span>
                <ChevronDown className={clsx("-mr-1 size-4 shrink-0 text-subtle transition", !expanded && "-rotate-90")} />
              </button>
              {opened.includes(c.kind) && (
                <div hidden={!expanded} className="pt-1 pb-5">
                  {c.kind === "apple" ? <ApplePushForm /> : c.kind === "bark" ? <BarkForm data={data.bark} /> : c.kind === "telegram" ? <TelegramForm data={data.telegram} /> : <WebhookForm kind={c.kind} data={data[c.kind]} />}
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

// EnableRow turns a channel that is set up on and off.
export function EnableRow({ enabled, put }: { enabled: boolean; put: (saved: NotifySettings, enabled: boolean) => Promise<NotifySettings> }) {
  const qc = useQueryClient();
  const [shown, change] = useAtOnce({ enabled }, (patch) => saveNotify(qc, (saved) => put(saved, !!patch.enabled)));
  return <SwitchRow flush label="推送到这里" checked={shown.enabled} onChange={(enabled) => change({ enabled })} />;
}

function Steps({ children }: { children: ReactNode }) {
  return <ol className="list-decimal space-y-1 pl-5 text-[13px] leading-relaxed text-muted">{children}</ol>;
}

const telegramFields = (d: TelegramConfig): TelegramConfig => ({ enabled: d.enabled, chatId: d.chatId, proxy: d.proxy, apiBase: d.apiBase });
const chatType: Record<TelegramChat["type"], string> = { private: "私聊", group: "群组", supergroup: "群组", channel: "频道" };

const putTelegram = (body: TelegramConfig & { token?: string }) => api.put<NotifySettings>("/api/settings/notify/telegram", body);

function TelegramForm({ data }: { data: NotifySettings["telegram"] }) {
  const { pro } = usePrefs();
  const qc = useQueryClient();
  const [busy, setBusy] = useState<"test" | "chats" | null>(null);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const [chats, setChats] = useState<TelegramChat[] | null>(null);
  const { form, edit } = useEdits<TelegramConfig & { token: string | null }>( // null: keep the stored one
    { ...telegramFields(data), token: null },
    ({ token, ...change }) =>
      saveChannel(
        qc,
        "telegram",
        ({ telegram }) => (token == null ? telegram.hasToken : token !== "") && !!(change.chatId ?? telegram.chatId),
        ({ telegram }, enabled) => putTelegram({ ...telegramFields(telegram), ...change, enabled, token: token ?? undefined }),
      ),
    { name: "Telegram", onDiscard: () => setResult(null) },
  );
  const { token } = form;
  const hasToken = token === null ? data.hasToken : token !== "";

  const set = (patch: Partial<typeof form>) => {
    edit(patch);
    setResult(null);
  };
  const payload = () => ({ ...form, token: token ?? undefined });

  const run = async (kind: "test" | "chats") => {
    setBusy(kind);
    setResult(null);
    try {
      if (kind === "test") {
        const r = await api.post<{ bot: string; latencyMs: number }>("/api/settings/notify/telegram/test", payload());
        setResult({ ok: true, text: `@${r.bot} 发出去了，去 Telegram 看看` });
      } else {
        const r = await api.post<{ bot: string; chats: TelegramChat[] }>("/api/settings/notify/telegram/chats", payload());
        setChats(r.chats);
        if (r.chats.length === 0) setResult({ ok: false, text: `@${r.bot} 还没收到过消息。先在 Telegram 里给它发 /start（群组就拉它进群，再发一条消息），然后再点“获取”` });
        else if (r.chats.length === 1 && !form.chatId) set({ chatId: String(r.chats[0].id) });
      }
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="space-y-4">
      {data.hasToken && !!data.chatId && <EnableRow enabled={data.enabled} put={({ telegram }, enabled) => putTelegram({ ...telegramFields(telegram), enabled })} />}
      {(!data.hasToken || token !== null) && (
        <Steps>
          <li>在 Telegram 里给 @BotFather 发 /newbot，把它给的 Token 填到下面。</li>
          <li>给你的机器人发 /start。要推到群里，就拉它进群再发一条消息。</li>
          <li>点“获取”找到 Chat ID，保存。</li>
        </Steps>
      )}
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="Bot Token" hint="加密保存，页面上不会显示">
          <SecretInput value={token} onChange={(token) => set({ token })} stored={data.hasToken} hint={data.tokenHint} placeholder="123456789:AAE..." removable />
        </Field>
        <Field label="Chat ID" hint="频道填 @频道用户名">
          <div className="flex gap-2">
            <Input value={form.chatId} onChange={(e) => set({ chatId: e.target.value.trim() })} placeholder="123456789" className="font-mono" />
            <Button loading={busy === "chats"} disabled={!hasToken} onClick={() => run("chats")}>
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
      <TryRow loading={busy === "test"} disabled={!hasToken || !form.chatId} onClick={() => run("test")} result={result} />
    </div>
  );
}

// TryRow sends something to the channel, and says how that went.
export function TryRow({ loading, disabled, onClick, note, result }: { loading: boolean; disabled: boolean; onClick: () => void; note?: string; result: { ok: boolean; text: string } | null }) {
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <Button size="sm" loading={loading} disabled={disabled} onClick={onClick}>
        发一条试试
      </Button>
      {note && <span className="text-[13px] text-muted">{note}</span>}
      <Outcome result={result} />
    </div>
  );
}

const webhookGuide: Record<WebhookKind, { steps: ReactNode[]; placeholder: string; secret?: string; limit?: string }> = {
  feishu: {
    steps: [
      "在飞书群里打开“更多 → 设置 → 群机器人 → 添加机器人”，选“自定义机器人”。没有这一项，就是企业管理员关掉了。",
      "安全设置选“签名校验”，把密钥填到下面；或者选“自定义关键词”，填“号码托管”。",
      "复制 Webhook 地址，填到下面。",
    ],
    placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/…",
    secret: "签名校验的密钥",
  },
  dingtalk: {
    steps: [
      "在钉钉群里打开“设置 → 机器人 → 添加机器人”，选“自定义”。",
      "安全设置选“加签”，把 SEC 开头的密钥填到下面；或者选“自定义关键词”，填“号码托管”。",
      "复制 Webhook 地址，填到下面。",
    ],
    placeholder: "https://oapi.dingtalk.com/robot/send?access_token=…",
    secret: "SEC 开头的加签密钥",
    limit: "一个机器人每分钟最多发 20 条",
  },
  wecom: {
    steps: [
      "在企业微信群里点右上角，选“添加群机器人 → 新创建一个机器人”。",
      "复制它的 Webhook 地址，填到下面。",
    ],
    placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…",
    limit: "一个机器人每分钟最多发 20 条",
  },
};

function WebhookForm({ kind, data }: { kind: WebhookKind; data: WebhookSettings }) {
  const qc = useQueryClient();
  const guide = webhookGuide[kind];
  const label = channels.find((c) => c.kind === kind)!.name;
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);
  const put = (body: { enabled: boolean; url?: string; secret?: string }) => api.put<NotifySettings>(`/api/settings/notify/${kind}`, body);
  const {
    form: { url, secret },
    edit,
  } = useEdits<{ url: string | null; secret: string | null }>( // null: keep the stored one
    { url: null, secret: null },
    ({ url, secret }) =>
      saveChannel(
        qc,
        kind,
        (saved) => (url == null ? saved[kind].hasUrl : url !== ""),
        (_, enabled) => put({ enabled, url: url ?? undefined, secret: secret ?? undefined }),
      ),
    { name: label, onDiscard: () => setResult(null) },
  );
  const set = (patch: { url?: string | null; secret?: string | null }) => {
    edit(patch);
    setResult(null);
  };

  const test = async () => {
    setTesting(true);
    setResult(null);
    try {
      await api.post(`/api/settings/notify/${kind}/test`, { enabled: data.enabled, url: url ?? undefined, secret: secret ?? undefined });
      setResult({ ok: true, text: `发出去了，去${label}群里看看` });
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message });
    } finally {
      setTesting(false);
    }
  };

  const filling = !data.hasUrl || url !== null;
  return (
    <div className="space-y-4">
      {data.hasUrl && <EnableRow enabled={data.enabled} put={(_, enabled) => put({ enabled })} />}
      {filling && (
        <Steps>
          {guide.steps.map((s, i) => (
            <li key={i}>{s}</li>
          ))}
        </Steps>
      )}
      <div className={clsx("grid gap-4", guide.secret && "lg:grid-cols-2")}>
        <Field label="Webhook 地址" hint={(!filling && guide.limit) || "里面有机器人的密钥，加密保存，页面上不会显示"}>
          <SecretInput value={url} onChange={(url) => set({ url })} stored={data.hasUrl} hint={data.urlHint} placeholder={guide.placeholder} removable />
        </Field>
        {guide.secret && (
          <Field label="签名密钥" hint={`没开${kind === "feishu" ? "签名校验" : "加签"}就留空`}>
            <SecretInput value={secret} onChange={(secret) => set({ secret })} stored={data.hasSecret} hint="••••••••" placeholder={guide.secret} removable />
          </Field>
        )}
      </div>
      <TryRow loading={testing} disabled={url === null ? !data.hasUrl : !url} onClick={test} result={result} />
    </div>
  );
}

// ---------------- Rules ----------------

const callNoise = ["推销广告", "疑似诈骗"];

function RulesCard({ data }: { data: NotifySettings }) {
  const qc = useQueryClient();
  const categoryList = useQuery(classifierQuery);
  const { data: classifier } = categoryList;
  const [rules, set] = useAtOnce(data.rules, (patch) => saveNotify(qc, (saved) => api.put<NotifySettings>("/api/settings/notify/rules", { ...saved.rules, ...patch })));
  const categories = classifier?.categories ?? [];
  const all = [...categories.map((c) => c.name), Unclassified];
  const quiet = rules.skipCategories.includes(Unclassified);
  // Their servers get to read what is pushed; the others get it sealed.
  const readers = channels.filter(({ kind }) => isOn(data, kind) && kind !== "apple" && !(kind === "bark" && data.bark.hasSecret)).map((c) => c.name);

  return (
    <Card>
      <CardHeader title="推送哪些" />
      <CardBody>
        {activeChannels(data) === 0 && <p className="text-[13px] text-warn">上面还没有开着的渠道，下面这些都不会推送</p>}

        <div className="divide-y divide-line">
          <SwitchRow label="来电" checked={rules.ringing} onChange={(v) => set({ ringing: v })} />
          <SwitchRow label="未接来电" checked={rules.missed} onChange={(v) => set({ missed: v })} />
          <SwitchRow label="某张卡接不到电话" hint="断开满 5 分钟推一次，恢复了再推一次" checked={!rules.skipOutages} onChange={(v) => set({ skipOutages: !v })} />
          <div>
            <SwitchRow label="AI 代接后的小结" checked={rules.summaries} onChange={(v) => set({ summaries: v })} />
            {rules.summaries && (
              <div className="space-y-2 pb-4">
                <Pick
                  label="推送哪些来电的小结"
                  className="sm:grid-cols-3!"
                  presets={[
                    ["全部", []],
                    ["不要推销和诈骗", callNoise.filter((c) => data.callCategories.includes(c))],
                  ]}
                  options={[...data.callCategories.map((name) => ({ name })), { name: Unclassified }]}
                  skipped={rules.skipCallCategories}
                  onChange={(skipCallCategories) => set({ skipCallCategories })}
                />
                {rules.skipCallCategories.length > 0 && <SwitchRow label="AI 觉得紧急的，哪一类都推" checked={!rules.skipUrgentToo} onChange={(v) => set({ skipUrgentToo: !v })} />}
              </div>
            )}
          </div>
          <div>
            <SwitchRow label="短信" hint={readers.length > 0 && spaced(`原文会经过${readers.join("、")}的服务器`)} checked={rules.sms} onChange={(v) => set({ sms: v })} />
            {rules.sms && (
              <div className="space-y-2 pb-2">
                {classifier?.enabled ? (
                  <Pick
                    label="推送哪些短信"
                    presets={[
                      ["全部", []],
                      ["不要广告和推销", spamCategories.filter((n) => all.includes(n))],
                      ["只要验证码", all.includes("验证码") ? all.filter((n) => n !== "验证码") : []],
                    ]}
                    options={[...categories.map(({ name, description }) => ({ name, title: description })), { name: Unclassified, title: "分类出错，或 20 秒内没结果的" }]}
                    skipped={rules.skipCategories}
                    onChange={(skipCategories) => set({ skipCategories })}
                  />
                ) : classifier ? (
                  <p className={clsx("flex flex-wrap gap-x-3 text-[13px]", quiet ? "text-warn" : "text-muted")}>
                    {quiet ? "短信分类没开，现在一条短信都不会推" : "短信分类没开，短信会全部推送"}
                    {quiet && (
                      <button type="button" onClick={() => set({ skipCategories: rules.skipCategories.filter((c) => c !== Unclassified) })} className="text-accent hover:underline">
                        全部推送
                      </button>
                    )}
                    <Link to={{ hash: "classifier" }} className="text-accent hover:underline">
                      去打开
                    </Link>
                  </p>
                ) : categoryList.isError ? (
                  <LoadError query={categoryList} />
                ) : (
                  <Spinner />
                )}
                <SwitchRow label="把验证码盖住" hint="通知里显示成 ••••••" checked={rules.maskCodes} onChange={(v) => set({ maskCodes: v })} />
              </div>
            )}
          </div>
        </div>
      </CardBody>
    </Card>
  );
}

// Pick offers the usual sets of categories. 自己选 lays all of them out, and
// they stay while they are being picked, also when that makes a usual set.
function Pick({ label, className, presets, options, skipped, onChange }: { label: string; className?: string; presets: [string, string[]][]; options: { name: string; title?: string }[]; skipped: string[]; onChange: (skip: string[]) => void }) {
  const [own, setOwn] = useState(false);
  const usual = presets.filter(([, skip], i) => i === 0 || skip.length > 0);
  const off = options.filter(({ name }) => skipped.includes(name));
  const at = own ? -1 : usual.findIndex(([, skip]) => skip.length === off.length && off.every(({ name }) => skip.includes(name)));
  return (
    <div className="space-y-2">
      <Choices
        label={label}
        className={className}
        options={[...usual.map(([label], i) => ({ value: String(i), label })), { value: "-1", label: "自己选" }]}
        value={String(at)}
        onChange={(v) => {
          const preset = usual[Number(v)];
          setOwn(!preset);
          if (preset) onChange(preset[1]);
        }}
      />
      {at < 0 && (
        <div role="group" aria-label={label} className="flex flex-wrap gap-2">
          {options.map(({ name, title }) => (
            <CheckChip
              key={name}
              title={title}
              checked={!skipped.includes(name)}
              onChange={() => {
                setOwn(true);
                onChange(skipped.includes(name) ? skipped.filter((c) => c !== name) : [...skipped, name]);
              }}
            >
              {name === Unclassified ? "还没分类的" : name}
            </CheckChip>
          ))}
        </div>
      )}
    </div>
  );
}
