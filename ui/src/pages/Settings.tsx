import clsx from "clsx";
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { Link, Navigate, NavigationType, useLocation, useNavigationType } from "react-router-dom";
import { Plus, X } from "lucide-react";
import { api, type Category, type ClassifierConfig, type ClassifierSettings, type ClassifyLog, type Finding } from "../lib/api";
import { categoryIcon } from "../lib/categories";
import { useStatus } from "../lib/hooks";
import { usePrefs } from "../lib/prefs";
import { assistantQuery, classifierQuery } from "../lib/queries";
import { saveSettings } from "../lib/saveSettings";
import { Alert, Button, Card, CardBody, CardHeader, Choices, Collapsible, ConfirmModal, Field, IconButton, Input, LoadError, Outcome, SecretInput, Segmented, Spinner, Switch, Textarea, useToast, type Choice } from "../components/ui";
import { ClassifyLogList } from "../components/ClassifyLogList";
import { ClassifyLogDetail } from "../components/ClassifyLog";
import { AssistantSection } from "../components/AssistantSettings";
import { AppDevices } from "../components/AppDevices";
import { activeChannels, NotifySection, spaced, useNotify } from "../components/NotifySettings";
import { RecordingSection } from "../components/RecordingRetention";
import { UnsavedChanges, useAtOnce, useEdits } from "../components/SaveBar";

type Tab = "notify" | "assistant" | "recording" | "classifier" | "general";

const tabs: { id: Tab; label: string }[] = [
  { id: "notify", label: "通知" },
  { id: "assistant", label: "AI 代接" },
  { id: "recording", label: "通话录音" },
  { id: "classifier", label: "短信分类" },
  { id: "general", label: "通用" },
];

// Older links pointed at sections of the single long page, and at the saved
// PINs that are now with their cards.
const legacyHash: Record<string, Tab> = { telegram: "notify" };
const cardHashes = ["#sim", "#devices"];

function tabFromHash(hash: string): Tab {
  const id = hash.slice(1);
  return tabs.find((t) => t.id === id)?.id ?? legacyHash[id] ?? "notify";
}

export function SettingsPage() {
  const { pathname, hash } = useLocation();
  const moved = useNavigationType();
  const tab = tabFromHash(hash);
  const { data: notify } = useNotify();
  const { data: assistant } = useQuery(assistantQuery);
  const { data: classifier } = useQuery(classifierQuery);
  const state: Partial<Record<Tab, boolean | undefined>> = {
    notify: notify && activeChannels(notify) > 0,
    assistant: assistant?.enabled,
    classifier: classifier?.enabled,
  };

  const nav = useRef<HTMLElement>(null);
  useEffect(() => {
    const active = nav.current?.querySelector<HTMLElement>("[aria-current]");
    // Only sideways: going back keeps the place on the page.
    if (active) nav.current!.scrollLeft = active.offsetLeft - (nav.current!.clientWidth - active.offsetWidth) / 2;
    if (moved !== NavigationType.Pop) window.scrollTo(0, 0);
  }, [tab]); // eslint-disable-line react-hooks/exhaustive-deps

  if (cardHashes.includes(hash)) return <Navigate to="/device?tab=sim" replace />;
  return (
    <div className="space-y-5">
      <h1 className="text-[28px] font-semibold tracking-tight">设置</h1>
      <div className="grid gap-5 lg:grid-cols-[168px_minmax(0,1fr)] lg:items-start lg:gap-8">
        <nav ref={nav} aria-label="设置分类" className="scroll-thin relative -mx-4 flex gap-1 overflow-x-auto px-4 lg:sticky lg:top-8 lg:mx-0 lg:flex-col lg:overflow-visible lg:px-0">
          {tabs.map((t) => {
            const active = t.id === tab;
            return (
              <Link
                key={t.id}
                to={{ hash: t.id }}
                aria-current={active ? "page" : undefined}
                className={clsx("flex h-9 shrink-0 items-center justify-between gap-2 rounded-md px-2 text-[15px] whitespace-nowrap transition outline-none focus-visible:ring-2 focus-visible:ring-accent lg:px-3", active ? "bg-line font-medium" : "text-muted hover:text-fg")}
              >
                {t.label}
                {state[t.id] === false && <span className="text-[13px] font-normal text-subtle max-lg:hidden">关</span>}
              </Link>
            );
          })}
        </nav>
        <div key={tab} className="min-w-0 space-y-5">
          <UnsavedChanges stays={(to) => to.pathname === pathname && tabFromHash(to.hash) === tab && !cardHashes.includes(to.hash)}>
            {tab === "notify" && <NotifySection />}
            {tab === "assistant" && <AssistantSection />}
            {tab === "recording" && <RecordingSection />}
            {tab === "classifier" && <ClassifierSection />}
            {tab === "general" && (
              <>
                <AppDevices />
                <AppearanceSection />
                <PasswordSection />
                <Logout />
              </>
            )}
          </UnsavedChanges>
        </div>
      </div>
    </div>
  );
}

function Logout() {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const logout = async () => {
    setBusy(true);
    await api.post("/api/logout").catch(() => {});
    qc.clear();
    window.location.assign("/");
  };
  return (
    <Button variant="danger" className="-ml-4 focus-visible:-outline-offset-2!" loading={busy} onClick={logout}>
      退出登录
    </Button>
  );
}

// ---------------- Password ----------------

function PasswordSection() {
  const toast = useToast();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [left, setLeft] = useState(false); // confirm was typed in and left
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.put("/api/settings/password", { current, new: next });
      toast.ok("密码改好了");
      setCurrent("");
      setNext("");
      setConfirm("");
      setLeft(false);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader title="登录密码" />
      <CardBody>
        <form onSubmit={save} className="max-w-sm space-y-4">
          <Field label="当前密码">
            <Input type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
          </Field>
          <Field label="新密码" hint="至少 8 位">
            <Input type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
          </Field>
          <Field label="确认新密码" error={confirm && confirm !== next && (left || confirm.length >= next.length) ? "两次输入不一致" : undefined}>
            <Input type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} onBlur={() => setLeft(confirm !== "")} />
          </Field>
          <p className="text-[13px] text-muted">改完后，其他浏览器要重新登录，手机 App 不受影响</p>
          <Outcome result={error ? { ok: false, text: error } : null} />
          <Button type="submit" loading={busy} disabled={!current || next.length < 8 || next !== confirm}>
            修改密码
          </Button>
        </form>
      </CardBody>
    </Card>
  );
}

// ---------------- Classifier ----------------

interface Preset extends Choice {
  provider: "openai" | "anthropic";
  baseUrl: string;
  model: string;
}

// Model names are examples; providers rename models over time.
const presets: Preset[] = [
  { value: "deepseek", label: "DeepSeek", provider: "openai", baseUrl: "https://api.deepseek.com/v1", model: "deepseek-chat", note: "便宜" },
  { value: "qwen", label: "通义千问", provider: "openai", baseUrl: "https://dashscope.aliyuncs.com/compatible-mode/v1", model: "qwen-plus", note: "阿里云百炼" },
  { value: "zhipu", label: "智谱 GLM", provider: "openai", baseUrl: "https://open.bigmodel.cn/api/paas/v4", model: "glm-4-flash", note: "有免费模型" },
  { value: "moonshot", label: "Kimi", provider: "openai", baseUrl: "https://api.moonshot.cn/v1", model: "", note: "月之暗面" },
  { value: "ollama", label: "Ollama", provider: "openai", baseUrl: "http://127.0.0.1:11434/v1", model: "qwen2.5:7b", note: "跑在自己电脑上" },
  { value: "openai", label: "OpenAI", provider: "openai", baseUrl: "https://api.openai.com/v1", model: "" },
  { value: "anthropic", label: "Claude", provider: "anthropic", baseUrl: "", model: "claude-haiku-5-5" },
];
const custom: Choice = { value: "custom", label: "其他", note: "OpenAI 兼容接口" };

type Address = Pick<ClassifierConfig, "provider" | "baseUrl">;
const presetOf = (c: Address) => presets.find((p) => p.provider === c.provider && p.baseUrl === c.baseUrl);

function hostOf(url: string) {
  try {
    return new URL(url).hostname;
  } catch {
    return "";
  }
}

const classifierFields = ({ enabled, provider, baseUrl, model, categories }: ClassifierConfig): ClassifierConfig => ({ enabled, provider, baseUrl, model, categories });

async function saveClassifier(qc: QueryClient, change: Partial<ClassifierConfig> & { apiKey?: string }) {
  await saveSettings(qc, classifierQuery, (saved) => api.put<ClassifierSettings>("/api/settings/classifier", { ...classifierFields(saved), ...change }));
  void qc.invalidateQueries({ queryKey: ["status"] });
}

function ClassifierSection() {
  const settings = useQuery({ ...classifierQuery, refetchInterval: 15000 });
  if (settings.data) return <ClassifierForm data={settings.data} />;
  return <Card className="flex min-h-48 items-center justify-center">{settings.isError ? <LoadError query={settings} /> : <Spinner />}</Card>;
}

function ClassifierForm({ data }: { data: ClassifierSettings }) {
  const { pro } = usePrefs();
  const toast = useToast();
  const qc = useQueryClient();
  const { data: status } = useStatus();
  const waiting = status?.messages.pending ?? 0;
  const [other, setOther] = useState(false); // 其他 is picked, its address may still be missing
  const [busy, setBusy] = useState<"test" | "reclassify" | null>(null);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);
  const [confirmAll, setConfirmAll] = useState(false);
  const [answer, setAnswer] = useState<((yes: boolean) => void) | null>(null);

  // Turning it on sends what is waiting to the AI, which costs money.
  const agreed = () =>
    new Promise<boolean>((resolve) => {
      if (waiting === 0) return resolve(true);
      setAnswer(() => (yes: boolean) => {
        setAnswer(null);
        resolve(yes);
      });
    });

  const reset = () => {
    setOther(false);
    setTestResult(null);
  };
  const { form, edit, dirty } = useEdits<ClassifierConfig & { apiKey: string | null }>( // null: keep the stored key
    { ...classifierFields(data), apiKey: null },
    async (edits) => {
      if (needsKey && !form.apiKey) throw new Error("换了服务商，要填它家的 Key");
      if (form.enabled && !data.enabled && !(await agreed())) throw new Error(); // nothing went wrong
      await saveClassifier(qc, { ...edits, apiKey });
      reset();
    },
    { onDiscard: reset },
  );
  const [{ enabled }, turn] = useAtOnce<ClassifierConfig>(data, (patch) => saveClassifier(qc, patch));

  const preset = other ? undefined : presetOf(form);
  const picked = preset?.value ?? (form.baseUrl || form.model || other ? custom.value : "");
  // The stored key belongs to the service it was stored for.
  const moved = data.hasApiKey && (form.provider !== data.provider || hostOf(form.baseUrl) !== hostOf(data.baseUrl));
  const keyless = !preset || preset.value === "ollama";
  const needsKey = moved && !keyless;
  const apiKey = form.apiKey ?? (moved ? "" : undefined);
  const hasKey = apiKey === undefined ? data.hasApiKey : apiKey !== "";

  const set = (patch: Partial<typeof form>) => {
    edit(patch);
    setTestResult(null);
  };
  const pickProvider = (id: string) => {
    const p = presets.find((x) => x.value === id);
    setOther(!p);
    const back = presetOf(data)?.value === p?.value && data.model !== "";
    const next: Address & { model: string } = back ? data : (p ?? { provider: "openai", baseUrl: "", model: "" });
    set({ provider: next.provider, baseUrl: next.baseUrl, model: next.model, apiKey: null });
  };
  useEffect(() => {
    if (other) document.getElementById("llm-url")?.focus();
  }, [other]);

  const toggle = async (on: boolean) => {
    // Without a model it cannot be on yet: that is saved with the form.
    if (!data.model || (data.provider === "openai" && !data.baseUrl)) return set({ enabled: on });
    if (!on || (await agreed())) turn({ enabled: on });
  };

  const test = async () => {
    setBusy("test");
    setTestResult(null);
    try {
      const r = await api.post<{ reply: string; latencyMs: number }>("/api/settings/classifier/test", { ...form, apiKey });
      setTestResult({ ok: true, text: pro ? `连上了，${r.latencyMs} 毫秒，模型回复：${r.reply.slice(0, 40)}` : "连上了" });
    } catch (e) {
      setTestResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  const reclassifyAll = async () => {
    setBusy("reclassify");
    try {
      const r = await api.post<{ affected: number }>("/api/settings/classifier/reclassify");
      toast.ok(`${r.affected} 条短信排队重新分类`);
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(null);
      setConfirmAll(false);
    }
  };

  const st = data.status;
  const ready = !!form.model && !(needsKey && !apiKey);

  return (
    <Card>
      <CardHeader title="让 AI 给短信分类" action={<Switch checked={form.enabled === data.enabled ? enabled : form.enabled} onChange={toggle} label="让 AI 给短信分类" />} />
      <CardBody className="space-y-5">
        {data.enabled ? (
          waiting > 0 && <p className="text-[13px] text-muted tabular-nums">还有 {waiting} 条在等</p>
        ) : (
          <p className="text-[13px] text-muted tabular-nums">{waiting > 0 ? `新短信先不分类。打开后会把没分的 ${waiting} 条一起补上，按用量收费。` : "新短信先不分类"}</p>
        )}
        {data.enabled && st.lastError && (
          <Alert tone="warn" title="上次没分出来，会自动再试">
            {st.lastError}
          </Alert>
        )}

        <Categories categories={form.categories} defaults={data.defaultCategories} onChange={(categories) => set({ categories })} />

        <div>
          <Collapsible
            title="用哪家的模型"
            subtitle={picked ? [preset?.label ?? "其他", form.model || "还没填模型", !keyless && !hasKey && "还没填 API Key"].filter(Boolean).join("，") : "还没有选"}
            defaultOpen={!data.model}
          >
            <Choices label="服务商" className="gap-x-4" options={[...presets, custom]} value={picked} onChange={pickProvider} />
            {(picked || pro) && (
              <>
                <div className="grid gap-4 lg:grid-cols-2">
                  {pro && (
                    <Field label="接口类型" group>
                      <div className="flex min-h-10 items-center">
                        <Segmented
                          label="接口类型"
                          value={form.provider}
                          onChange={(v) => set({ provider: v })}
                          options={[
                            { value: "openai", label: "OpenAI 兼容" },
                            { value: "anthropic", label: "Anthropic" },
                          ]}
                        />
                      </div>
                    </Field>
                  )}
                  {(pro || !preset) && (
                    <Field label="接口地址" hint={form.provider === "anthropic" ? undefined : "填它的 Base URL，一般以 /v1 结尾"} htmlFor="llm-url">
                      <Input
                        id="llm-url"
                        value={form.baseUrl}
                        onChange={(e) => {
                          setOther(true);
                          set({ baseUrl: e.target.value.trim() });
                        }}
                        placeholder={form.provider === "anthropic" ? "https://api.anthropic.com" : "https://api.example.com/v1"}
                        className="font-mono"
                        spellCheck={false}
                      />
                    </Field>
                  )}
                  <Field label="模型" hint="服务商改了名字，就在这里改">
                    <Input value={form.model} onChange={(e) => set({ model: e.target.value.trim() })} placeholder={spaced(`在${preset?.label ?? "服务商"}控制台查`)} className="font-mono" spellCheck={false} />
                  </Field>
                  <Field label="API Key" hint={needsKey ? "换了服务商，要填它家的 Key" : data.hasApiKey && apiKey !== undefined ? "留空保存会删掉原来的 Key" : "加密保存，页面上不会显示"}>
                    <SecretInput value={apiKey ?? null} onChange={(apiKey) => set({ apiKey })} stored={data.hasApiKey && !moved} hint={data.apiKeyHint} placeholder={preset?.value === "ollama" ? "不用填" : "sk-…"} />
                  </Field>
                </div>
                <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                  <Button size="sm" loading={busy === "test"} disabled={!ready} onClick={test}>
                    测试连接
                  </Button>
                  <Outcome result={testResult} />
                </div>
              </>
            )}
          </Collapsible>

          <Collapsible title="AI 能看到什么" subtitle="验证码、姓名、证件和卡号会先换掉">
            <Playground config={{ ...form, apiKey }} ready={ready} />
          </Collapsible>

          <Collapsible title="分类记录" subtitle="最近 2000 次">
            <ClassifyLogList />
          </Collapsible>
        </div>

        {data.enabled && (
          <div className="flex flex-wrap items-center gap-x-2">
            <Button variant="ghost" className="-ml-4" disabled={dirty} onClick={() => setConfirmAll(true)}>
              全部重新分类
            </Button>
            {dirty && <span className="text-[13px] text-muted">先保存，再重新分类</span>}
          </div>
        )}
      </CardBody>

      <ConfirmModal
        open={answer !== null}
        onClose={() => answer?.(false)}
        onConfirm={() => answer?.(true)}
        title="打开短信分类？"
        description={`没分类的 ${waiting} 条短信会先去掉敏感信息，再发给 AI，按用量收费`}
        confirmLabel="打开"
      />

      <ConfirmModal
        open={confirmAll}
        onClose={() => setConfirmAll(false)}
        onConfirm={reclassifyAll}
        loading={busy === "reclassify"}
        title="重新分类全部短信？"
        description="会把每条短信再发给 AI 一次，按用量收费。你手动改过分类的不动。"
        confirmLabel="开始"
      />
    </Card>
  );
}

interface Preview {
  sender: string;
  text: string;
  findings: Finding[];
  code?: string;
  model?: { category: string; confidence: number };
  modelError?: string;
  call?: ClassifyLog;
}

// Playground puts a message beside what the model gets to see of it. Redacting
// happens on this gateway, so it can follow the typing; the model is asked
// only on a press.
function Playground({ config, ready }: { config: ClassifierConfig & { apiKey?: string }; ready: boolean }) {
  const { pro } = usePrefs();
  const [text, setText] = useState("【某银行】您尾号8842的储蓄卡于10月20日支出 128.00 元，验证码 663201。尊敬的张三先生，如有疑问请致电 13812345678。");
  const [sender, setSender] = useState("95588");
  const [busy, setBusy] = useState(false);
  const [seen, setSeen] = useState<Preview | null>(null);
  const [answer, setAnswer] = useState<Preview | null>(null);
  const [error, setError] = useState("");
  // What is in the fields now: an answer about anything else is not shown.
  const asked = useRef("");
  asked.current = `${sender}\n${text}`;

  useEffect(() => {
    let current = true;
    setAnswer(null);
    const timer = setTimeout(() => {
      api
        .post<Preview>("/api/settings/classifier/preview", { text, sender, callModel: false })
        .then((r) => current && (setSeen(r), setError("")))
        .catch((e) => current && setError((e as Error).message));
    }, 300);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [text, sender]);

  const ask = async () => {
    const about = asked.current;
    setBusy(true);
    setError("");
    try {
      const r = await api.post<Preview>("/api/settings/classifier/preview", { ...config, text, sender, callModel: true });
      if (about === asked.current) setAnswer(r);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="grid gap-4 lg:grid-cols-2">
        <Field label="收到的短信" htmlFor="play-text">
          <Input value={sender} onChange={(e) => setSender(e.target.value)} aria-label="发件号码" className="tabular-nums" />
          <Textarea id="play-text" value={text} onChange={(e) => setText(e.target.value)} rows={5} />
        </Field>
        <div className="space-y-1.5">
          <p className="text-[13px] font-medium">AI 看到的</p>
          {/* Side by side, each line is level with the field it is made from. */}
          <div className="space-y-1.5 text-sm leading-relaxed" aria-live="polite">
            <p className="flex items-center tabular-nums lg:h-10 lg:pt-0.5">{seen?.sender}</p>
            <p className="whitespace-pre-wrap lg:pt-2.5">{seen && <Redacted text={seen.text} />}</p>
            {pro && seen && (seen.findings.length > 0 || seen.code) && (
              <p className="text-xs text-subtle tabular-nums">{[...seen.findings.map((f) => `${f.kind} ${f.count}`), seen.code && `识别到验证码 ${seen.code}`].filter(Boolean).join("，")}</p>
            )}
          </div>
        </div>
      </div>
      <p className="text-[13px] text-muted">电话、地址、车牌、单号、金额、链接参数和其他 4 位以上的数字也会换掉。规则不保证全认得出，介意的内容先在这里试一下。</p>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px]">
        <Button size="sm" loading={busy} disabled={!ready} onClick={ask}>
          让 AI 分一下
        </Button>
        {answer?.model && (
          <span>
            <b className="font-semibold">{answer.model.category}</b>，把握 {Math.round(answer.model.confidence * 100)}%
          </span>
        )}
        {(error || answer?.modelError) && <span className="text-bad">{error || answer?.modelError}</span>}
      </div>
      {pro && answer?.call && <ClassifyLogDetail l={answer.call} />}
    </>
  );
}

// Redacted sets the placeholders in a redacted text apart from its words.
function Redacted({ text }: { text: string }) {
  return text.split(/(\[[^\]\n]{1,12}\])/).map((part, i) =>
    i % 2 ? (
      <span key={i} className="mx-0.5 inline-block rounded-sm bg-fg px-1 leading-5 text-xs text-bg">
        {part.slice(1, -1)}
      </span>
    ) : (
      part
    ),
  );
}

function Categories({ categories, defaults, onChange }: { categories: Category[]; defaults: Category[]; onChange: (c: Category[]) => void }) {
  const [editing, setEditing] = useState(false);
  const update = (i: number, patch: Partial<Category>) => onChange(categories.map((c, j) => (j === i ? { ...c, ...patch } : c)));
  if (!editing) {
    return (
      <div>
        <div className="flex items-baseline justify-between">
          <h3 className="text-[13px] font-medium">分成这些类</h3>
          <button type="button" onClick={() => setEditing(true)} className="text-[13px] text-accent hover:underline">
            编辑
          </button>
        </div>
        <ul className="mt-2 grid grid-cols-2 gap-x-4 gap-y-2 sm:grid-cols-4">
          {categories.map((c) => {
            const Icon = categoryIcon(c.name);
            return (
              <li key={c.name} title={c.description} className="flex min-w-0 items-center gap-2 text-sm">
                <Icon className="size-4 shrink-0 text-muted" />
                <span className="truncate">{c.name}</span>
              </li>
            );
          })}
        </ul>
      </div>
    );
  }
  return (
    <div>
      <div className="flex items-baseline justify-between">
        <h3 className="text-[13px] font-medium">分成这些类</h3>
        <div className="flex gap-4 text-[13px] text-accent">
          <button type="button" onClick={() => onChange(defaults)} className="hover:underline">
            恢复默认
          </button>
          <button type="button" onClick={() => setEditing(false)} className="hover:underline">
            收起
          </button>
        </div>
      </div>
      <p className="text-[13px] text-muted">描述会原样发给 AI，写得越具体分得越准</p>
      <div className="mt-2 space-y-2">
        {categories.map((c, i) => (
          <div key={i} className="grid grid-cols-[1fr_auto] gap-2 max-sm:border-b max-sm:border-line max-sm:pb-2 sm:grid-cols-[140px_1fr_auto]">
            <Input value={c.name} maxLength={12} onChange={(e) => update(i, { name: e.target.value })} placeholder="名称" aria-label="类别名称" />
            <Input value={c.description} onChange={(e) => update(i, { description: e.target.value })} placeholder="哪些短信算这一类" aria-label={`${c.name || "新类别"}的描述`} className="max-sm:order-last max-sm:col-span-2" />
            <IconButton icon={X} label={`删除${c.name || "这一类"}`} disabled={categories.length <= 1} onClick={() => onChange(categories.filter((_, j) => j !== i))} className="-mr-3.5 size-10" />
          </div>
        ))}
      </div>
      <Button size="sm" variant="ghost" icon={Plus} className="mt-1 -ml-3" disabled={categories.length >= 20} onClick={() => onChange([...categories, { name: "", description: "" }])}>
        加一类
      </Button>
    </div>
  );
}

// ---------------- Appearance ----------------

function AppearanceSection() {
  const { mode, setMode, theme, setTheme } = usePrefs();
  return (
    <Card>
      <CardHeader title="显示" />
      <CardBody>
        <div className="divide-y divide-line">
          <Row label="模式" hint="专业模式多出 AT 控制台、射频参数和原始数据">
            <Segmented
              label="模式"
              value={mode}
              onChange={setMode}
              options={[
                { value: "simple", label: "简洁" },
                { value: "pro", label: "专业" },
              ]}
            />
          </Row>
          <Row label="外观">
            <Segmented
              label="外观"
              value={theme}
              onChange={setTheme}
              options={[
                { value: "system", label: "跟随系统" },
                { value: "light", label: "浅色" },
                { value: "dark", label: "深色" },
              ]}
            />
          </Row>
        </div>
        <p className="mt-2 text-[13px] text-muted">只对这个浏览器有效</p>
      </CardBody>
    </Card>
  );
}

function Row({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 py-3">
      <div>
        <p className="text-sm">{label}</p>
        {hint && <p className="text-[13px] text-muted">{hint}</p>}
      </div>
      {children}
    </div>
  );
}
