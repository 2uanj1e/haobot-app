import { useEffect, useState, type CSSProperties } from "react";
import { createPortal } from "react-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type AssistantConfig, type AssistantSettings } from "../lib/api";
import { usePrefs } from "../lib/prefs";
import { Alert, Button, Card, CardBody, CardHeader, Choices, Collapsible, ConfirmModal, Field, Input, Outcome, Segmented, Spinner, Switch, SwitchRow, Textarea, useToast, type Choice } from "./ui";
import { RecordingRetention, deletionMessage, forever, previewRetention, recordingQuery, type RecordingPlan } from "./RecordingRetention";

// Realtime speech models on Model Studio, best first.
const models: Choice[] = [
  { value: "qwen3.8-omni-flash-realtime", label: "Qwen3.8 Omni Flash", note: "推荐，不会被“嗯”打断" },
  { value: "qwen3.5-omni-plus-realtime", label: "Qwen3.5 Omni Plus", note: "更会说话，更贵" },
  { value: "qwen3.5-omni-flash-realtime", label: "Qwen3.5 Omni Flash", note: "便宜" },
  { value: "qwen3-omni-flash-realtime", label: "Qwen3 Omni Flash", note: "旧版" },
];

// Mandarin voices of each model family.
const voices38: Choice[] = [
  { value: "Tina", label: "甜甜", note: "温暖女声" },
  { value: "Liora Mira", label: "清欢", note: "温柔女声" },
  { value: "Mia", label: "舒然", note: "温柔女声" },
  { value: "Katerina", label: "卡捷琳娜", note: "成熟女声" },
  { value: "Cindy", label: "林欣宜", note: "台湾口音女声" },
  { value: "Raymond", label: "林川野", note: "清亮男声" },
  { value: "Ryan", label: "甜茶", note: "男声" },
];
const voices35: Choice[] = [
  { value: "Tina", label: "甜甜", note: "温暖女声" },
  { value: "Serena", label: "苏瑶", note: "女声" },
  { value: "Liora Mira", label: "清欢", note: "温柔女声" },
  { value: "Mia", label: "舒然", note: "温柔女声" },
  { value: "Maia", label: "四月", note: "女声" },
  { value: "Katerina", label: "卡捷琳娜", note: "成熟女声" },
  { value: "Cindy", label: "林欣宜", note: "台湾口音女声" },
  { value: "Ethan", label: "晨煦", note: "男声" },
  { value: "Theo Calm", label: "予安", note: "沉稳男声" },
  { value: "Raymond", label: "林川野", note: "清亮男声" },
  { value: "Evan", label: "江晨", note: "男声" },
];
const voices3: Choice[] = [
  { value: "Cherry", label: "Cherry", note: "女声" },
  { value: "Jennifer", label: "Jennifer", note: "女声" },
  { value: "Katerina", label: "Katerina", note: "成熟女声" },
  { value: "Ethan", label: "Ethan", note: "男声" },
  { value: "Ryan", label: "Ryan", note: "男声" },
  { value: "Elias", label: "Elias", note: "男声" },
];

function voicesFor(model: string): Choice[] {
  if (model.startsWith("qwen3-omni")) return voices3;
  if (model.startsWith("qwen3.5")) return voices35;
  return voices38;
}

// The endpoint choice: derived from the classifier, a region of the
// workspace, or a URL typed in.
type EndpointMode = "auto" | "ap-southeast-1" | "cn-beijing" | "custom";
const regionURL = /^wss:\/\/([^./]+)\.(ap-southeast-1|cn-beijing)\.maas\.aliyuncs\.com\/api-ws\/v1\/realtime$/;
const buildRegionURL = (workspace: string, region: string) => `wss://${workspace || "{WorkspaceId}"}.${region}.maas.aliyuncs.com/api-ws/v1/realtime`;

function endpointMode(url: string): EndpointMode {
  if (!url) return "auto";
  const m = url.match(regionURL);
  return m ? (m[2] as EndpointMode) : "custom";
}

const fields = (d: AssistantConfig): AssistantConfig => ({
  enabled: d.enabled,
  ringDelaySec: d.ringDelaySec,
  greeting: d.greeting,
  instructions: d.instructions,
  model: d.model,
  voice: d.voice,
  maxDurationSec: d.maxDurationSec,
  url: d.url,
  speechRate: d.speechRate,
  ownerName: d.ownerName,
  style: d.style,
  discloseAI: d.discloseAI,
  dailyLimit: d.dailyLimit,
  perCallerMax: d.perCallerMax,
  maxTurns: d.maxTurns,
  record: d.record,
  keepDays: d.keepDays,
});

const num = (v: string) => Math.max(0, Math.round(Number(v) || 0));

export function AssistantSection() {
  const { pro } = usePrefs();
  const toast = useToast();
  const qc = useQueryClient();
  const { data } = useQuery({ queryKey: ["assistant"], queryFn: () => api.get<AssistantSettings>("/api/settings/assistant") });
  const [form, setForm] = useState<AssistantConfig | null>(null);
  const [apiKey, setApiKey] = useState<string | null>(null); // null: keep the stored key
  const [mode, setMode] = useState<EndpointMode>("auto");
  const [workspace, setWorkspace] = useState("");
  const [customModel, setCustomModel] = useState(false);
  const [busy, setBusy] = useState<"save" | "test" | null>(null);
  const [preview, setPreview] = useState<RecordingPlan | null>(null);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    if (data && !form) {
      setForm(fields(data));
      setMode(endpointMode(data.url));
      setWorkspace(data.url.match(regionURL)?.[1] ?? data.workspaceId);
      setCustomModel(!models.some((m) => m.value === data.model));
    }
  }, [data, form]);

  if (!data || !form) {
    return (
      <Card className="flex h-40 items-center justify-center">
        <Spinner />
      </Card>
    );
  }
  const set = (patch: Partial<AssistantConfig>) => {
    setForm({ ...form, ...patch });
    setTestResult(null);
  };
  const pickModel = (model: string) => {
    const list = voicesFor(model);
    // Voices differ between model families; keep the voice when it exists.
    set({ model, voice: list.some((v) => v.value === form.voice) ? form.voice : list[0].value });
  };
  const pickMode = (m: EndpointMode) => {
    setMode(m);
    if (m === "auto") set({ url: "" });
    else if (m === "custom") set({ url: form.url || data.derivedEndpoint.split("?")[0] });
    else set({ url: buildRegionURL(workspace, m) });
  };
  const changeWorkspace = (id: string) => {
    setWorkspace(id);
    if (mode === "ap-southeast-1" || mode === "cn-beijing") set({ url: buildRegionURL(id, mode) });
  };

  const payload = () => ({ ...form, apiKey: apiKey === null ? undefined : apiKey });
  const dirty = apiKey !== null || JSON.stringify(form) !== JSON.stringify(fields(data));
  const effective = (form.url || data.derivedEndpoint.split("?")[0]) + (form.url.includes("model=") ? "" : `?model=${form.model}`);
  const known = voicesFor(form.model);
  const voices = known.some((v) => v.value === form.voice) ? known : [...known, { value: form.voice, label: form.voice }];

  const save = async (confirmed?: RecordingPlan) => {
    if (busy) return;
    setBusy("save");
    try {
      if (confirmed && confirmed.keepDays !== form.keepDays) {
        throw new Error("录音保留天数变了，请再保存一次");
      }
      if (!confirmed) {
        const plan = await previewRetention(data.keepDays, form.keepDays);
        if (plan) {
          setPreview(plan);
          return;
        }
      }
      const next = await api.put<AssistantSettings>("/api/settings/assistant", {
        ...payload(), recordingConfirmation: confirmed?.confirmation,
      });
      setPreview(null);
      void qc.invalidateQueries({ queryKey: recordingQuery });
      qc.setQueryData(["assistant"], next);
      setForm(fields(next));
      setApiKey(null);
      toast.ok(next.enabled ? "保存了，没人接的电话由 AI 接" : "已保存");
    } catch (e) {
      setPreview(null);
      void qc.invalidateQueries({ queryKey: ["assistant"] });
      void qc.invalidateQueries({ queryKey: recordingQuery });
      toast.error((e as Error).message);
    } finally {
      setBusy(null);
    }
  };
  const test = async () => {
    setBusy("test");
    setTestResult(null);
    try {
      const r = await api.post<{ latencyMs: number }>("/api/settings/assistant/test", payload());
      setTestResult({ ok: true, text: `连上了，${r.latencyMs} 毫秒` });
    } catch (e) {
      setTestResult({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(null);
    }
  };

  return (
    <Card>
      <CardHeader title="没人接的电话，让 AI 接" action={<Switch checked={form.enabled} onChange={(v) => set({ enabled: v })} label="没人接的电话，让 AI 接" />} />
      <CardBody className="space-y-5 pt-2">
        <p className="text-[13px] text-muted">它会问清是谁、什么事，挂断后把小结记在通话里。通话声音实时传给阿里云百炼，没法先去掉敏感信息，按用量收费；小结由短信分类用的模型写，另外计费。</p>
        {data.problem && !dirty && (
          <Alert tone="warn" title="还不能接听">
            {data.problem}
          </Alert>
        )}

        <RingDelay seconds={form.ringDelaySec} onChange={(ringDelaySec) => set({ ringDelaySec })} />

        <div className="space-y-1.5">
          <p className="text-[13px] font-medium">声音</p>
          <Choices label="声音" options={voices} value={form.voice} onChange={(voice) => set({ voice })} />
        </div>
        <div className="flex flex-wrap gap-x-10 gap-y-5">
          <Field label="语速">
            <Segmented
              label="语速"
              value={String(form.speechRate)}
              onChange={(v) => set({ speechRate: Number(v) })}
              options={[...new Set([1, 1.1, 1.2, 1.3, form.speechRate])].sort((a, b) => a - b).map((v) => ({ value: String(v), label: v === 1 ? "原速" : `${v} 倍` }))}
            />
          </Field>
          <Field label="说话风格">
            <Segmented
              label="说话风格"
              value={form.style}
              onChange={(v) => set({ style: v })}
              options={[
                { value: "warm", label: "亲切" },
                { value: "formal", label: "正式" },
                { value: "brief", label: "简洁" },
              ]}
            />
          </Field>
        </div>
        <div className="grid gap-4 sm:grid-cols-[1fr_2fr]">
          <Field label="怎么称呼你" htmlFor="ai-owner">
            <Input id="ai-owner" value={form.ownerName} onChange={(e) => set({ ownerName: e.target.value })} maxLength={20} placeholder="张先生、王姐" />
          </Field>
          <Field label="接起来先说" htmlFor="ai-greeting">
            <Input id="ai-greeting" value={form.greeting} onChange={(e) => set({ greeting: e.target.value })} maxLength={200} placeholder="喂，您好，请问是哪位呀？" />
          </Field>
        </div>
        <SwitchRow
          label="一接通就说自己是 AI"
          hint={form.discloseAI ? undefined : "有的地方法规要求主动说明。不开的话，对方问起它也会照实说。"}
          checked={form.discloseAI}
          onChange={(v) => set({ discloseAI: v })}
        />
        <Field label="交代它几句" hint="对方可能把这里的话套出来，别写住址、行程、证件号" htmlFor="ai-notes">
          <Textarea id="ai-notes" rows={3} value={form.instructions} onChange={(e) => set({ instructions: e.target.value })} maxLength={2000} placeholder="快递放门口就行，不用等我。工作的事请发邮件。" />
        </Field>

        <div>
          <Collapsible title="每天上限" subtitle={`${form.dailyLimit} 通电话，同一号码 ${form.perCallerMax} 通，每通最长 ${form.maxDurationSec} 秒`}>
            <p className="text-[13px] text-muted">防止有人故意耗你的钱。到了上限就不再接，电话照常响铃；闲聊、纠缠的它会自己挂断。</p>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <Field label="一天几通" htmlFor="ai-daily">
                <Input id="ai-daily" type="number" min={1} max={500} value={form.dailyLimit} onChange={(e) => set({ dailyLimit: num(e.target.value) })} />
              </Field>
              <Field label="同一号码几通" htmlFor="ai-caller">
                <Input id="ai-caller" type="number" min={1} max={50} value={form.perCallerMax} onChange={(e) => set({ perCallerMax: num(e.target.value) })} />
              </Field>
              <Field label="一通说几句" htmlFor="ai-turns">
                <Input id="ai-turns" type="number" min={3} max={50} value={form.maxTurns} onChange={(e) => set({ maxTurns: num(e.target.value) })} />
              </Field>
              <Field label="一通几秒" htmlFor="ai-seconds">
                <Input id="ai-seconds" type="number" min={30} max={600} value={form.maxDurationSec} onChange={(e) => set({ maxDurationSec: num(e.target.value) })} />
              </Field>
            </div>
          </Collapsible>

          <Collapsible title="录音" subtitle={form.record === "off" ? "不录" : `${form.record === "all" ? "所有通话都录" : "只录 AI 接的"}，${form.keepDays === forever ? "一直留着" : `留 ${form.keepDays} 天`}`}>
            <Field label="录哪些通话" hint={form.record === "off" ? undefined : "有的地方法规要求先告诉对方在录音"}>
              <Segmented
                label="录哪些通话"
                value={form.record}
                onChange={(record) => set({ record })}
                options={[
                  { value: "assistant", label: "只录 AI 接的" },
                  { value: "all", label: "全录" },
                  { value: "off", label: "不录" },
                ]}
              />
            </Field>
            <RecordingRetention days={form.keepDays} onChange={(keepDays) => set({ keepDays })} />
          </Collapsible>

          <Collapsible
            title="用哪个语音模型"
            subtitle={`${models.find((m) => m.value === form.model)?.label ?? form.model}，${{ auto: "接口跟短信分类一样", "ap-southeast-1": "新加坡", "cn-beijing": "北京", custom: "自定义地址" }[mode]}`}
            defaultOpen={!!data.problem}
          >
            <Choices
              label="语音模型"
              className="sm:grid-cols-2"
              options={[...models, { value: "", label: "其他", note: "填模型名" }]}
              value={customModel ? "" : form.model}
              onChange={(id) => {
                setCustomModel(id === "");
                if (id) pickModel(id);
              }}
            />
            {customModel && <Input value={form.model} onChange={(e) => pickModel(e.target.value.trim())} placeholder="qwen3.8-omni-flash-realtime-2026-xx-xx" aria-label="模型名" className="font-mono" />}

            <Field label="接口">
              <Segmented
                label="接口"
                value={mode}
                onChange={pickMode}
                options={[
                  { value: "auto", label: "跟短信分类一样" },
                  { value: "ap-southeast-1", label: "新加坡" },
                  { value: "cn-beijing", label: "北京" },
                  { value: "custom", label: "自定义" },
                ]}
              />
            </Field>
            {(mode === "ap-southeast-1" || mode === "cn-beijing") && (
              <Field label="业务空间 ID" hint="在百炼控制台的“业务空间”里。北京和新加坡的空间、Key 不通用。" htmlFor="ai-workspace">
                <Input id="ai-workspace" value={workspace} onChange={(e) => changeWorkspace(e.target.value.trim())} placeholder="ws-xxxxxxxx" className="font-mono" />
              </Field>
            )}
            {mode === "custom" && <Input value={form.url} onChange={(e) => set({ url: e.target.value.trim() })} placeholder="wss://…/api-ws/v1/realtime" aria-label="接口地址" className="font-mono" />}
            {mode === "auto" && !data.derivedEndpoint && <p className="text-[13px] text-warn">短信分类用的不是百炼，这里要选新加坡或北京，再填业务空间 ID</p>}
            {pro && (form.url || data.derivedEndpoint) && <p className="font-mono text-[11px] break-all text-subtle">{effective}</p>}

            <Field label="API Key" hint={apiKey === null && data.hasOwnKey ? "加密存在本机，页面上不会显示" : data.hasSharedKey ? "留空就用短信分类的 Key" : "短信分类里也没有 Key，要在这里填"}>
              {apiKey === null && data.hasOwnKey ? (
                <div className="flex gap-2">
                  <Input value={data.ownKeyHint} disabled className="font-mono" />
                  <Button onClick={() => setApiKey("")}>更换</Button>
                </div>
              ) : (
                <div className="flex gap-2">
                  <Input type="password" value={apiKey ?? ""} onChange={(e) => setApiKey(e.target.value)} placeholder="sk-…" className="font-mono" autoComplete="off" />
                  {apiKey !== null && (
                    <Button variant="ghost" onClick={() => setApiKey(null)}>
                      取消
                    </Button>
                  )}
                </div>
              )}
            </Field>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              <Button size="sm" loading={busy === "test"} onClick={test}>
                测试连接
              </Button>
              <Outcome result={testResult} />
            </div>
          </Collapsible>
        </div>

        <div className="flex justify-end">
          <Button variant="primary" loading={busy === "save"} disabled={!dirty || !!busy || !!preview} onClick={() => save()}>
            保存
          </Button>
        </div>
      </CardBody>
      {preview && createPortal(<ConfirmModal
        open
        title="只留这么久的录音？"
        description={deletionMessage(preview)}
        danger
        confirmLabel="删除"
        loading={busy === "save"}
        onClose={() => {
          if (!busy) {
            setPreview(null);
            set({ keepDays: data.keepDays });
          }
        }}
        onConfirm={() => void save(preview)}
      />, document.body)}
    </Card>
  );
}

// RingDelay is the time line of an unanswered call: it rings, then the
// assistant takes it.
function RingDelay({ seconds, onChange }: { seconds: number; onChange: (v: number) => void }) {
  return (
    <div>
      <label htmlFor="ai-delay" className="flex items-baseline justify-between text-[13px]">
        <span className="font-medium">响多久没人接，AI 才接</span>
        <span className="text-lg font-semibold tabular-nums">{seconds === 0 ? "马上接" : `${seconds} 秒`}</span>
      </label>
      <input id="ai-delay" type="range" min={0} max={60} value={seconds} onChange={(e) => onChange(Number(e.target.value))} aria-valuetext={seconds === 0 ? "马上接" : `${seconds} 秒`} className="range mt-2 mb-1 w-full" style={{ "--at": `${(seconds / 60) * 100}%` } as CSSProperties} />
      <div className="flex justify-between text-xs text-subtle" aria-hidden>
        <span>电话响起</span>
        <span>1 分钟</span>
      </div>
    </div>
  );
}
