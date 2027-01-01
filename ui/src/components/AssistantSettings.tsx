import { useEffect, useRef, useState, type CSSProperties } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, type AssistantConfig, type AssistantSettings } from "../lib/api";
import { usePrefs } from "../lib/prefs";
import { assistantQuery } from "../lib/queries";
import { saveSettings } from "../lib/saveSettings";
import { useAtOnce, useEdits } from "./SaveBar";
import { Alert, Button, Card, CardBody, CardHeader, Choices, Collapsible, Field, Input, LoadError, Outcome, SecretInput, Segmented, Spinner, Switch, SwitchRow, Textarea, type Choice } from "./ui";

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
const noWorkspace = "{WorkspaceId}";
const buildRegionURL = (workspace: string, region: string) => `wss://${workspace || noWorkspace}.${region}.maas.aliyuncs.com/api-ws/v1/realtime`;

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

// saveAssistant changes some of the settings and leaves the others as they are.
export function saveAssistant(qc: QueryClient, change: Partial<AssistantConfig> & { apiKey?: string; recordingConfirmation?: string }) {
  return saveSettings(qc, assistantQuery, (saved) => api.put<AssistantSettings>("/api/settings/assistant", { ...fields(saved), ...change }));
}

// missing names what the AI lacks, when the gateway's own sentence says it is that.
function missing(problem: string) {
  if (problem.includes("Base URL")) return "缺服务地址";
  if (problem.includes("API Key")) return "缺 API Key";
}

export function AssistantSection() {
  const settings = useQuery(assistantQuery);
  if (settings.data) return <AssistantForm data={settings.data} />;
  return <Card className="flex min-h-40 items-center justify-center">{settings.isError ? <LoadError query={settings} /> : <Spinner />}</Card>;
}

type Form = AssistantConfig & { apiKey: string | null }; // null: keep the stored key

function AssistantForm({ data }: { data: AssistantSettings }) {
  const { pro } = usePrefs();
  const qc = useQueryClient();
  const [workspaceId, setWorkspaceId] = useState(data.workspaceId);
  // Typed in, even while it reads like one of the offered ones.
  const [ownURL, setOwnURL] = useState(false);
  const [ownModel, setOwnModel] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);
  const reset = () => {
    setOwnURL(false);
    setOwnModel(false);
    setTestResult(null);
  };

  const { form, edit } = useEdits<Form>(
    { ...fields(data), apiKey: null },
    async ({ apiKey, ...change }) => {
      if (incomplete) throw new Error(incomplete);
      await saveAssistant(qc, { ...change, apiKey: apiKey ?? undefined });
      reset();
    },
    { onDiscard: reset },
  );
  const [{ enabled }, turn] = useAtOnce<AssistantConfig>(data, (patch) => saveAssistant(qc, patch));

  const mode = ownURL ? "custom" : endpointMode(form.url);
  const region = mode === "ap-southeast-1" || mode === "cn-beijing";
  const workspace = region ? form.url.match(regionURL)![1].replace(noWorkspace, "") : workspaceId;
  const customModel = ownModel || !models.some((m) => m.value === form.model);
  const incomplete = !form.model ? "还没填模型名" : region && !workspace ? "还没填业务空间 ID" : mode === "custom" && !form.url ? "还没填接口地址" : "";

  const set = (patch: Partial<Form>) => {
    edit(patch);
    setTestResult(null);
  };
  const pickModel = (model: string) => {
    const list = voicesFor(model);
    // Voices differ between model families; keep the voice when it exists.
    set({ model, voice: list.some((v) => v.value === form.voice) ? form.voice : list[0].value });
  };
  const pickMode = (m: EndpointMode) => {
    setOwnURL(m === "custom");
    setWorkspaceId(workspace); // for when a region is picked again
    if (m === "auto") set({ url: "" });
    else if (m === "custom") set({ url: form.url.includes(noWorkspace) ? "" : form.url || data.derivedEndpoint.split("?")[0] });
    else set({ url: buildRegionURL(workspace, m) });
  };

  const effective = (form.url || data.derivedEndpoint.split("?")[0]) + (form.url.includes("model=") ? "" : `?model=${form.model}`);
  const known = voicesFor(form.model);
  const voices = known.some((v) => v.value === form.voice) ? known : [...known, { value: form.voice, label: form.voice }];

  const test = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const r = await api.post<{ latencyMs: number }>("/api/settings/assistant/test", { ...form, apiKey: form.apiKey ?? undefined });
      setTestResult({ ok: true, text: pro ? `连上了，${r.latencyMs} 毫秒` : "连上了" });
    } catch (e) {
      setTestResult({ ok: false, text: (e as Error).message });
    } finally {
      setTesting(false);
    }
  };

  // Each press of 去填 opens the model's settings anew and scrolls there.
  const [filling, setFilling] = useState(0);
  const model = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (filling) model.current?.scrollIntoView();
  }, [filling]);
  const lack = missing(data.problem);

  return (
    <Card>
      <CardHeader title="没人接的电话，让 AI 接" action={<Switch checked={enabled} onChange={(v) => turn({ enabled: v })} label="没人接的电话，让 AI 接" />} />
      <CardBody className="space-y-5">
        <p className="text-[13px] text-muted">通话声音会实时传给阿里云百炼，没法先去掉敏感信息。按用量收费；写小结用短信分类的模型，另外收费。</p>
        {data.problem && (
          <Alert
            tone="warn"
            title={lack ? `还不能接：${lack}` : "还不能接"}
            action={
              lack && (
                <Button size="sm" onClick={() => setFilling(filling + 1)}>
                  去填
                </Button>
              )
            }
          >
            {!lack && data.problem}
          </Alert>
        )}

        <RingDelay seconds={form.ringDelaySec} onChange={(ringDelaySec) => set({ ringDelaySec })} />

        <div className="space-y-1.5">
          <p className="text-[13px] font-medium">声音</p>
          <Choices label="声音" options={voices} value={form.voice} onChange={(voice) => set({ voice })} />
        </div>
        <div className="flex flex-wrap gap-x-10 gap-y-5">
          <Field label="语速" group>
            <Segmented
              label="语速"
              value={String(form.speechRate)}
              onChange={(v) => set({ speechRate: Number(v) })}
              options={[...new Set([1, 1.1, 1.2, 1.3, form.speechRate])].sort((a, b) => a - b).map((v) => ({ value: String(v), label: v === 1 ? "原速" : `${v} 倍` }))}
            />
          </Field>
          <Field label="说话风格" group>
            <Segmented
              label="说话风格"
              value={form.style}
              onChange={(v) => set({ style: v })}
              options={[
                { value: "warm", label: "亲切" },
                { value: "formal", label: "正式" },
                { value: "brief", label: "简短" },
              ]}
            />
          </Field>
        </div>
        <div className="grid gap-4 sm:grid-cols-[1fr_2fr]">
          <Field label="怎么称呼你" htmlFor="ai-owner">
            <Input id="ai-owner" value={form.ownerName} onChange={(e) => set({ ownerName: e.target.value })} maxLength={20} placeholder="张先生、王姐" />
          </Field>
          <Field label="开场白" htmlFor="ai-greeting">
            <Input id="ai-greeting" value={form.greeting} onChange={(e) => set({ greeting: e.target.value })} maxLength={200} placeholder="喂，您好，请问是哪位呀？" />
          </Field>
        </div>
        <SwitchRow
          flush
          label="一开口就说自己是 AI"
          hint={form.discloseAI ? undefined : "有的地方法规要求主动说明。不开的话，对方问起它也会照实说。"}
          checked={form.discloseAI}
          onChange={(v) => set({ discloseAI: v })}
        />
        <Field label="想让它知道的事" hint="对方可能把这里的话套出来，别写住址、行程、证件号" htmlFor="ai-notes">
          <Textarea id="ai-notes" rows={3} value={form.instructions} onChange={(e) => set({ instructions: e.target.value })} maxLength={2000} placeholder="快递放门口就行，不用等我。工作的事请发邮件。" />
        </Field>

        <div>
          <Collapsible title="最多接多少" subtitle={`每天 ${form.dailyLimit} 通，同一号码 ${form.perCallerMax} 通，每通最长 ${form.maxDurationSec % 60 ? form.maxDurationSec + " 秒" : form.maxDurationSec / 60 + " 分钟"}`}>
            <p className="text-[13px] text-muted">到了上限 AI 就不接，电话照常响铃</p>
            <Limit label="每天最多接几通" usual={[5, 10, 20, 50, 100]} saved={data.dailyLimit} value={form.dailyLimit} onChange={(dailyLimit) => set({ dailyLimit })} />
            <Limit label="同一个号码每天最多接几通" usual={[1, 2, 3, 5, 10]} saved={data.perCallerMax} value={form.perCallerMax} onChange={(perCallerMax) => set({ perCallerMax })} />
            <Limit label="每通最长几分钟" usual={[60, 120, 180, 300, 600]} saved={data.maxDurationSec} value={form.maxDurationSec} onChange={(maxDurationSec) => set({ maxDurationSec })} name={(v) => (v % 60 ? `${v} 秒` : `${v / 60}`)} />
            {pro && <Limit label="每通最多说几句" usual={[8, 12, 20, 30]} saved={data.maxTurns} value={form.maxTurns} onChange={(maxTurns) => set({ maxTurns })} />}
          </Collapsible>

          <div ref={model} className="scroll-mt-20">
            <Collapsible
              key={filling}
              title="用哪个语音模型"
              subtitle={`${models.find((m) => m.value === form.model)?.label ?? form.model}，${{ auto: "接口跟短信分类一样", "ap-southeast-1": "新加坡", "cn-beijing": "北京", custom: "自己填的地址" }[mode]}`}
              defaultOpen={filling > 0}
            >
              <Choices
                label="语音模型"
                className="grid-cols-1! sm:grid-cols-2!"
                options={[...models, { value: "", label: "其他", note: "填模型名" }]}
                value={customModel ? "" : form.model}
                onChange={(id) => {
                  setOwnModel(id === "");
                  if (id) pickModel(id);
                }}
              />
              {customModel && <Input value={form.model} onChange={(e) => (setOwnModel(true), pickModel(e.target.value.trim()))} placeholder="qwen3.8-omni-flash-realtime-2026-xx-xx" aria-label="模型名" className="font-mono" />}

              <Field label="接口" group>
                <Choices
                  label="接口"
                  value={mode}
                  onChange={(m) => pickMode(m as EndpointMode)}
                  options={[
                    { value: "auto", label: "跟短信分类一样" },
                    { value: "ap-southeast-1", label: "新加坡" },
                    { value: "cn-beijing", label: "北京" },
                    { value: "custom", label: "自己填地址" },
                  ]}
                />
              </Field>
              {region && (
                <Field label="业务空间 ID" hint="在百炼控制台的“业务空间”里。北京和新加坡的空间、Key 不通用。" htmlFor="ai-workspace">
                  <Input id="ai-workspace" value={workspace} onChange={(e) => set({ url: buildRegionURL(e.target.value.replace(/[^\w-]/g, ""), mode) })} placeholder="ws-xxxxxxxx" className="font-mono" />
                </Field>
              )}
              {mode === "custom" && <Input value={form.url} onChange={(e) => (setOwnURL(true), set({ url: e.target.value.trim() }))} placeholder="wss://…/api-ws/v1/realtime" aria-label="接口地址" className="font-mono" />}
              {mode === "auto" && !data.derivedEndpoint && <p className="text-[13px] text-warn">短信分类没用阿里云百炼，在这里选新加坡或北京，再填业务空间 ID</p>}
              {pro && (form.url || data.derivedEndpoint) && <p className="font-mono text-[11px] break-all text-subtle">{effective}</p>}

              <Field label="API Key" hint={form.apiKey === null && data.hasOwnKey ? "加密保存，页面上不会显示" : data.hasSharedKey ? "留空就用短信分类的 Key" : "短信分类里也没有 Key，要在这里填"}>
                <SecretInput value={form.apiKey} onChange={(apiKey) => set({ apiKey })} stored={data.hasOwnKey} hint={data.ownKeyHint} placeholder="sk-…" />
              </Field>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                <Button size="sm" loading={testing} disabled={!!incomplete} onClick={test}>
                  测试连接
                </Button>
                <Outcome result={testResult} />
              </div>
            </Collapsible>
          </div>
        </div>
      </CardBody>
    </Card>
  );
}

// Limit offers the usual numbers, and the saved one when it is another.
function Limit({ label, usual, saved, value, onChange, name = String }: { label: string; usual: number[]; saved: number; value: number; onChange: (v: number) => void; name?: (v: number) => string }) {
  return (
    <Field label={label} group>
      <Segmented
        label={label}
        value={String(value)}
        onChange={(v) => onChange(Number(v))}
        options={[...new Set([...usual, saved, value])].sort((a, b) => a - b).map((v) => ({ value: String(v), label: name(v) }))}
      />
    </Field>
  );
}

// RingDelay is the time line of an unanswered call: it rings, then the
// assistant takes it.
function RingDelay({ seconds, onChange }: { seconds: number; onChange: (v: number) => void }) {
  return (
    <div>
      <label htmlFor="ai-delay" className="flex items-baseline justify-between text-[13px]">
        <span className="font-medium">响多久后接</span>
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
