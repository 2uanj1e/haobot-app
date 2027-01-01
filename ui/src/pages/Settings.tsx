import clsx from "clsx";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { CardSim, Plus, X } from "lucide-react";
import { api, type AssistantSettings, type Category, type ClassifierConfig, type ClassifierSettings, type ClassifyLog, type Finding } from "../lib/api";
import { categoryIcon } from "../lib/categories";
import { knownDevices } from "../lib/devices";
import { useStatus } from "../lib/hooks";
import { usePrefs } from "../lib/prefs";
import { Alert, Button, Card, CardBody, CardHeader, Choices, Collapsible, ConfirmModal, Empty, Field, IconButton, Input, Outcome, Segmented, Spinner, Switch, Textarea, useToast, type Choice } from "../components/ui";
import { ClassifyLogList } from "../components/ClassifyLogList";
import { ClassifyLogDetail } from "../components/ClassifyLog";
import { DeviceIdentity } from "../components/DeviceIdentity";
import { AutoUnlock, PinFlagsNote } from "../components/AutoUnlock";
import { AssistantSection } from "../components/AssistantSettings";
import { AppDevices } from "../components/AppDevices";
import { activeChannels, NotifySection, useNotify } from "../components/NotifySettings";

type Tab = "notify" | "assistant" | "classifier" | "devices" | "general";

const tabs: { id: Tab; label: string }[] = [
  { id: "notify", label: "推送" },
  { id: "assistant", label: "AI 接听" },
  { id: "classifier", label: "短信分类" },
  { id: "devices", label: "自动解锁" },
  { id: "general", label: "通用" },
];

// Older links pointed at sections of the single long page.
const legacyHash: Record<string, Tab> = { telegram: "notify", sim: "devices" };

function tabFromHash(hash: string): Tab {
  const id = hash.slice(1);
  return tabs.find((t) => t.id === id)?.id ?? legacyHash[id] ?? "notify";
}

export function SettingsPage() {
  const { hash } = useLocation();
  const navigate = useNavigate();
  const tab = tabFromHash(hash);
  const { data: notify } = useNotify();
  const { data: assistant } = useQuery({ queryKey: ["assistant"], queryFn: () => api.get<AssistantSettings>("/api/settings/assistant") });
  const { data: classifier } = useQuery({ queryKey: ["classifier"], queryFn: () => api.get<ClassifierSettings>("/api/settings/classifier") });
  const state: Partial<Record<Tab, boolean | undefined>> = {
    notify: notify && activeChannels(notify) > 0,
    assistant: assistant?.enabled,
    classifier: classifier?.enabled,
  };
  const open = (id: Tab) => {
    navigate({ hash: id }, { replace: true });
    window.scrollTo({ top: 0 });
  };

  return (
    <div className="space-y-5">
      <h1 className="text-[28px] font-semibold tracking-tight">设置</h1>
      <div className="grid gap-5 lg:grid-cols-[168px_minmax(0,1fr)] lg:items-start lg:gap-8">
        <nav aria-label="设置分类" className="scroll-thin -mx-4 flex gap-1 overflow-x-auto px-4 lg:sticky lg:top-8 lg:mx-0 lg:flex-col lg:overflow-visible lg:px-0">
          {tabs.map((t) => {
            const active = t.id === tab;
            return (
              <button
                key={t.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => open(t.id)}
                className={clsx("flex h-9 shrink-0 items-center justify-between gap-2 rounded-md px-3 text-left text-[15px] whitespace-nowrap transition outline-none focus-visible:ring-2 focus-visible:ring-accent", active ? "bg-line font-medium" : "text-muted hover:text-fg")}
              >
                {t.label}
                {state[t.id] === false && <span className="text-[13px] font-normal text-subtle">关</span>}
              </button>
            );
          })}
        </nav>
        <div key={tab} className="min-w-0 space-y-5">
          {tab === "notify" && <NotifySection />}
          {tab === "assistant" && <AssistantSection />}
          {tab === "classifier" && <ClassifierSection />}
          {tab === "devices" && <UnlockSection />}
          {tab === "general" && (
            <>
              <AppDevices />
              <AppearanceSection />
              <PasswordSection />
            </>
          )}
        </div>
      </div>
    </div>
  );
}

// ---------------- Password ----------------

function PasswordSection() {
  const toast = useToast();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const strength = next.length >= 14 ? 3 : next.length >= 10 ? 2 : next.length >= 8 ? 1 : 0;

  const save = async () => {
    setBusy(true);
    setError("");
    try {
      await api.put("/api/settings/password", { current, new: next });
      toast.ok("密码已修改，其他设备上的登录已退出");
      setCurrent("");
      setNext("");
      setConfirm("");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader title="登录密码" />
      <CardBody className="max-w-sm space-y-4 pt-3">
        <Field label="当前密码">
          <Input type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
        </Field>
        <Field label="新密码" hint="至少 8 位">
          <Input type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
          <div className={clsx("mt-2 flex gap-1", !next && "invisible")} aria-hidden>
            {[1, 2, 3].map((i) => (
              <span key={i} className={clsx("h-1 flex-1 rounded-full", i <= strength ? (strength === 1 ? "bg-warn" : "bg-ok") : "bg-line-strong")} />
            ))}
          </div>
        </Field>
        <Field label="确认新密码" error={confirm && confirm !== next ? "两次输入不一致" : undefined}>
          <Input type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
        {error && <p className="text-sm text-bad">{error}</p>}
        <Button loading={busy} disabled={!current || next.length < 8 || next !== confirm} onClick={save}>
          修改密码
        </Button>
        <p className="text-xs text-muted">改完后，其他浏览器要重新登录</p>
      </CardBody>
    </Card>
  );
}

// ---------------- Unlocking ----------------

// UnlockSection has every card's saved PIN in one place.
function UnlockSection() {
  const { data: status } = useStatus();
  const devices = knownDevices(status);
  if (!status) return <Spinner />;
  if (devices.length === 0) {
    return (
      <Card>
        <Empty icon={CardSim} title="还没有 SIM 卡">
          插上模组后就能在这里保存 PIN
        </Empty>
      </Card>
    );
  }
  return (
    <div>
      <Card className="divide-y divide-line">
        {devices.map((d) => (
          <div key={d.id} className="grid gap-4 px-5 py-4 lg:grid-cols-[minmax(0,200px)_minmax(0,1fr)] lg:items-center">
            <div>
              <DeviceIdentity d={d} />
              {/^SIM P[IU][NK]/.test(d.modem.sim) && (
                <Link to={`/device?d=${encodeURIComponent(d.id)}&tab=sim`} className="mt-2 inline-block text-[13px] text-accent hover:underline">
                  现在就解锁
                </Link>
              )}
            </div>
            <AutoUnlock d={d} />
          </div>
        ))}
      </Card>
      <PinFlagsNote />
    </div>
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

function ClassifierSection() {
  const { pro, setMode } = usePrefs();
  const toast = useToast();
  const qc = useQueryClient();
  const { data: status } = useStatus();
  const { data } = useQuery({ queryKey: ["classifier"], queryFn: () => api.get<ClassifierSettings>("/api/settings/classifier"), refetchInterval: 15000 });
  const [form, setForm] = useState<ClassifierConfig | null>(null);
  const [apiKey, setApiKey] = useState<string | null>(null); // null: keep stored key
  const [busy, setBusy] = useState<"save" | "test" | "reclassify" | null>(null);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);
  const [confirmAll, setConfirmAll] = useState(false);

  useEffect(() => {
    if (data && !form) setForm({ enabled: data.enabled, provider: data.provider, baseUrl: data.baseUrl, model: data.model, categories: data.categories });
  }, [data, form]);

  if (!data || !form) {
    return (
      <Card className="flex h-48 items-center justify-center">
        <Spinner />
      </Card>
    );
  }

  const set = (patch: Partial<ClassifierConfig>) => {
    setForm({ ...form, ...patch });
    setTestResult(null);
  };
  const payload = () => ({ ...form, apiKey: apiKey === null ? undefined : apiKey });
  const dirty =
    apiKey !== null ||
    JSON.stringify({ ...form }) !== JSON.stringify({ enabled: data.enabled, provider: data.provider, baseUrl: data.baseUrl, model: data.model, categories: data.categories });

  const save = async () => {
    setBusy("save");
    try {
      const next = await api.put<ClassifierSettings>("/api/settings/classifier", payload());
      qc.setQueryData(["classifier"], next);
      qc.invalidateQueries({ queryKey: ["status"] });
      setApiKey(null);
      toast.ok("分类设置已保存");
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const test = async () => {
    setBusy("test");
    setTestResult(null);
    try {
      const r = await api.post<{ reply: string; latencyMs: number }>("/api/settings/classifier/test", payload());
      setTestResult({ ok: true, text: `连上了，${r.latencyMs} 毫秒，模型回复：${r.reply.slice(0, 40)}` });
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

  const preset = presets.find((p) => p.provider === form.provider && p.baseUrl === form.baseUrl);
  const waiting = status?.messages.pending ?? 0;
  const st = data.status;

  return (
    <Card>
      <CardHeader title="让大模型给短信分类" action={<Switch checked={form.enabled} onChange={(v) => set({ enabled: v })} label="让大模型给短信分类" />} />
      <CardBody className="space-y-5 pt-2">
        {data.enabled ? (
          <p className="text-[13px] text-muted tabular-nums">
            启动以来分了 {st.classified} 条{waiting > 0 && `，还有 ${waiting} 条在等`}
          </p>
        ) : (
          <p className="text-[13px] text-muted tabular-nums">关着的时候新短信不分类，打开后会补上{waiting > 0 && `（现在有 ${waiting} 条）`}</p>
        )}
        {data.enabled && st.lastError && (
          <Alert tone="warn" title="上次没分成">
            {st.lastError}。会自动重试，改好设置保存后马上再试。
          </Alert>
        )}

        <Categories
          categories={form.categories}
          defaults={data.defaultCategories}
          onChange={(categories) => set({ categories })}
          editable={pro}
          onEdit={() => setMode("pro")}
        />

        <div>
          <Collapsible title="用哪家的模型" subtitle={form.model ? `${preset?.label ?? "其他"}，${form.model}${data.hasApiKey || apiKey || preset?.value === "ollama" ? "" : "，还没填 API Key"}` : "还没有选"} defaultOpen={!form.model}>
            <Choices
              label="服务商"
              options={preset ? presets : [...presets, custom]}
              value={preset?.value ?? "custom"}
              onChange={(id) => {
                const p = presets.find((x) => x.value === id);
                if (p) set({ provider: p.provider, baseUrl: p.baseUrl, model: p.model || form.model });
              }}
            />
            <div className="grid gap-4 lg:grid-cols-2">
              {pro && (
                <Field label="接口类型">
                  <Segmented
                    label="接口类型"
                    value={form.provider}
                    onChange={(v) => set({ provider: v })}
                    options={[
                      { value: "openai", label: "OpenAI 兼容" },
                      { value: "anthropic", label: "Anthropic" },
                    ]}
                  />
                </Field>
              )}
              <Field label="接口地址" hint={form.provider === "anthropic" ? undefined : "用别家的，把它的 Base URL 填在这里，一般以 /v1 结尾"}>
                <Input value={form.baseUrl} onChange={(e) => set({ baseUrl: e.target.value })} placeholder={form.provider === "anthropic" ? "https://api.anthropic.com" : "https://api.example.com/v1"} className="font-mono" spellCheck={false} />
              </Field>
              <Field label="模型" hint="模型名会变，以服务商控制台为准">
                <Input value={form.model} onChange={(e) => set({ model: e.target.value })} placeholder="deepseek-chat" className="font-mono" spellCheck={false} />
              </Field>
              <Field label="API Key" hint={data.hasApiKey && apiKey !== null ? "留空保存会删掉原来的 Key" : "加密存在本机，页面上不会显示"}>
                {apiKey === null && data.hasApiKey ? (
                  <div className="flex gap-2">
                    <Input value={data.apiKeyHint} disabled className="font-mono" />
                    <Button onClick={() => setApiKey("")}>更换</Button>
                  </div>
                ) : (
                  <div className="flex gap-2">
                    <Input type="password" value={apiKey ?? ""} onChange={(e) => setApiKey(e.target.value)} placeholder={preset?.value === "ollama" ? "不用填" : "sk-…"} className="font-mono" autoComplete="off" />
                    {data.hasApiKey && (
                      <Button variant="ghost" onClick={() => setApiKey(null)}>
                        不换了
                      </Button>
                    )}
                  </div>
                )}
              </Field>
            </div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              <Button size="sm" loading={busy === "test"} disabled={!form.model} onClick={test}>
                测试连接
              </Button>
              <Outcome result={testResult} />
            </div>
          </Collapsible>

          <Collapsible title="大模型能看到什么" subtitle="验证码、姓名、证件和卡号会先换掉">
            <Playground form={form} apiKey={apiKey} />
          </Collapsible>

          <Collapsible title="分类记录" subtitle="最近 2000 次">
            <ClassifyLogList />
          </Collapsible>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2">
          <Button variant="ghost" className="-ml-4" onClick={() => setConfirmAll(true)}>
            全部重新分类
          </Button>
          <Button variant="primary" loading={busy === "save"} disabled={!dirty} onClick={save}>
            保存
          </Button>
        </div>
      </CardBody>

      <ConfirmModal
        open={confirmAll}
        onClose={() => setConfirmAll(false)}
        onConfirm={reclassifyAll}
        loading={busy === "reclassify"}
        title="重新分类全部短信？"
        description="会把每条短信再发给大模型一次，按用量收费。你手动改过分类的不动。"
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
function Playground({ form, apiKey }: { form: ClassifierConfig; apiKey: string | null }) {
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
      const r = await api.post<Preview>("/api/settings/classifier/preview", { ...form, apiKey: apiKey ?? undefined, text, sender, callModel: true });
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
          <p className="text-[13px] font-medium">大模型看到的</p>
          <div className="space-y-2 py-2 text-sm leading-relaxed" aria-live="polite">
            <p className="tabular-nums">{seen?.sender}</p>
            <p className="whitespace-pre-wrap">{seen && <Redacted text={seen.text} />}</p>
            {pro && seen && (seen.findings.length > 0 || seen.code) && (
              <p className="text-xs text-subtle tabular-nums">{[...seen.findings.map((f) => `${f.kind} ${f.count}`), seen.code && `识别到验证码 ${seen.code}`].filter(Boolean).join("，")}</p>
            )}
          </div>
        </div>
      </div>
      <p className="text-[13px] text-muted">
        会换掉验证码、取件码、密码、证件、银行卡和尾号、订单和快递单号、电话、邮箱、微信和 QQ 号、车牌、IP、地址、姓名、金额、链接参数和其他 4 位以上的数字。规则不保证全认得出，介意的内容先在这里试一下。
      </p>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px]">
        <Button size="sm" loading={busy} disabled={!form.model} onClick={ask}>
          让大模型分一下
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

function Categories({ categories, defaults, onChange, editable, onEdit }: { categories: Category[]; defaults: Category[]; onChange: (c: Category[]) => void; editable: boolean; onEdit: () => void }) {
  const update = (i: number, patch: Partial<Category>) => onChange(categories.map((c, j) => (j === i ? { ...c, ...patch } : c)));
  if (!editable) {
    return (
      <div>
        <div className="flex items-baseline justify-between">
          <h3 className="text-[13px] font-medium">分成这些类</h3>
          <button type="button" onClick={onEdit} title="会切到专业模式" className="text-[13px] text-accent hover:underline">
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
        <button type="button" onClick={() => onChange(defaults)} className="text-[13px] text-accent hover:underline">
          恢复默认
        </button>
      </div>
      <p className="text-[13px] text-muted">右边的描述原样发给大模型，写得越具体分得越准</p>
      <div className="mt-2 space-y-2">
        {categories.map((c, i) => (
          <div key={i} className="grid grid-cols-[1fr_auto] gap-2 max-sm:border-b max-sm:border-line max-sm:pb-2 sm:grid-cols-[140px_1fr_auto]">
            <Input value={c.name} maxLength={12} onChange={(e) => update(i, { name: e.target.value })} placeholder="名称" aria-label="类别名称" />
            <Input value={c.description} onChange={(e) => update(i, { description: e.target.value })} placeholder="哪些短信算这一类" aria-label={`${c.name || "新类别"}的描述`} className="max-sm:order-last max-sm:col-span-2" />
            <IconButton icon={X} label={`删除${c.name || "这一类"}`} disabled={categories.length <= 1} onClick={() => onChange(categories.filter((_, j) => j !== i))} className="size-10" />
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
      <CardHeader title="这个浏览器的界面" />
      <CardBody className="divide-y divide-line pt-1 pb-2">
        <Row label="功能" hint="专业模式多出 AT 控制台、射频参数、原始数据和类别编辑">
          <Segmented
            label="功能"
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
