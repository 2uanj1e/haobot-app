import clsx from "clsx";
import { useEffect, useMemo, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router-dom";
import { ChevronDown, Delete, Grip, Loader2, MessageSquare, Phone, PhoneIncoming, PhoneMissed, PhoneOff, PhoneOutgoing, Play, Trash2, UserPlus, X } from "lucide-react";
import { api, type CallRecord, type CallSummary, type Page, type TranscriptLine } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { usePrefs } from "../lib/prefs";
import { dateTime, shortTime, soundLabel } from "../lib/format";
import { deviceHealth, knownDevices } from "../lib/devices";
import { callAudio, callID } from "../lib/callAudio";
import { playTime, recordingLength } from "../lib/recording";
import { Badge, Button, Card, Collapsible, ConfirmModal, Empty, IconButton, PeerAvatar, Segmented, Spinner, useToast } from "../components/ui";
import { callAction } from "../components/CallCenter";
import { QueueGreeting } from "../components/QueueHandoff";
import { MicCheck } from "../components/MicCheck";
import { ContactModal } from "../components/ContactModal";
import { CardName, CardPicker } from "../components/DeviceIdentity";
import { Keypad } from "../components/Keypad";
import { MoreMenu } from "../components/Popover";
import { Transcript } from "../components/Transcript";

type Filter = "all" | "assistant" | "missed";

export function Calls() {
  const { data: status } = useStatus();
  const [params, setParams] = useSearchParams();
  const qc = useQueryClient();
  const [filter, setFilter] = useState<Filter>(() => (["assistant", "missed"].includes(params.get("kind") ?? "") ? (params.get("kind") as Filter) : "all"));
  const devices = knownDevices(status);
  // The dialer opens on demand, or straight away when calling back.
  const [dialing, setDialing] = useState(() => params.has("to"));
  useEffect(() => {
    if (params.has("to")) setDialing(true);
  }, [params]);
  const closeDialer = () => {
    setDialing(false);
    if (params.has("to") || params.has("d")) setParams({}, { replace: true });
  };

  // Opening the page clears the missed-call badge.
  useEffect(() => {
    if (status?.missedCalls) api.post("/api/calls/seen").then(() => qc.invalidateQueries({ queryKey: ["status"] }));
  }, [status?.missedCalls, qc]);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <h1 className="mr-auto text-[28px] font-semibold tracking-tight">电话</h1>
        <Segmented
          size="sm"
          label="筛选"
          value={filter}
          onChange={setFilter}
          options={[
            { value: "all", label: "全部" },
            { value: "missed", label: "未接" },
            { value: "assistant", label: "AI 接的" },
          ]}
        />
        <Button variant={dialing ? "secondary" : "success"} icon={dialing ? X : Grip} disabled={!devices.length} onClick={() => (dialing ? closeDialer() : setDialing(true))}>
          {dialing ? "收起" : "拨号"}
        </Button>
      </div>
      <div className={clsx("grid gap-x-8 gap-y-6", dialing && "lg:grid-cols-[20rem_minmax(0,1fr)] lg:items-start")}>
        {dialing && (
          <div className="animate-in lg:sticky lg:top-8">
            <Dialer initial={params.get("to") ?? ""} initialDevice={params.get("d") ?? ""} />
          </div>
        )}
        <CallLog filter={filter} />
      </div>
    </div>
  );
}

function Dialer({ initial, initialDevice }: { initial: string; initialDevice: string }) {
  const { data: status } = useStatus();
  const toast = useToast();
  const qc = useQueryClient();
  const devices = knownDevices(status);
  const [to, setTo] = useState(initial);
  const [deviceId, setDeviceId] = useState(initialDevice);
  const [busy, setBusy] = useState<{ action: "dial" | "redial"; device: string; operation: string } | null>(null);
  const [stopping, setStopping] = useState(false);
  useEffect(() => setTo(initial), [initial]);
  const device = devices.find((d) => d.id === deviceId) ?? devices.find((d) => deviceHealth(d).tone === "ok") ?? devices[0];
  const inCall = devices.some((d) => d.calls.length > 0);
  const ready = device && device.connected && device.modem.sim === "READY" && device.modem.registered && device.enabled;

  const canRedial = /^\+?\d{5,}$/.test(to);
  const dial = async (action: "dial" | "redial" = "dial") => {
    if (!device || !to || !ready || busy || stopping || inCall || (action === "redial" && !canRedial)) return;
    // Audio starts inside the click so the browser lets it play.
    const operation = callID();
    setBusy({ action, device: device.id, operation });
    void callAudio.start(device.id, "", false, operation);
    try {
      await callAction(device.id, action, { to }, undefined, "dial", operation);
      await qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
      callAudio.stop(operation);
    } finally {
      setBusy((current) => current?.operation === operation ? null : current);
    }
  };

  // The first dial can take seconds to appear. End by the original operation
  // until there is a generation for the normal call bar to act on.
  const cancelPending = async () => {
    if (!busy || stopping) return;
    setStopping(true);
    try {
      await callAction(busy.device, "hangup", {}, undefined, "owned", busy.operation);
      setBusy(null);
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setStopping(false);
    }
  };

  // As on the iPhone, a long number shrinks to stay as wide as the keys.
  const digits = to.length <= 11 ? "text-[32px]" : to.length <= 15 ? "text-[25px]" : "text-[19px]";
  const problem = !device ? "没有可用的 SIM 卡" : !device.enabled ? "这张卡已停用" : !device.connected ? "设备未连接" : device.modem.sim !== "READY" ? "SIM 卡未就绪" : !device.modem.registered ? "还没有注册到网络" : "";

  return (
    <Card className="px-5 pt-5 pb-3">
      <div className="mx-auto max-w-[264px]">
        {devices.length > 1 && <CardPicker devices={devices} value={device?.id ?? ""} onChange={setDeviceId} label="用哪张卡打" note={(d) => d.identity.number && `尾号 ${d.identity.number.slice(-4)}`} />}
        <input
          value={to}
          onChange={(e) => setTo(e.target.value.replace(/[^\d+*#]/g, ""))}
          onKeyDown={(e) => e.key === "Enter" && to && ready && !busy && !inCall && dial()}
          inputMode="tel"
          aria-label="电话号码"
          placeholder="号码"
          className={clsx("my-3 h-12 w-full bg-transparent text-center tracking-tight tabular-nums outline-none placeholder:text-subtle/60", digits)}
        />
        <Keypad onKey={(k) => setTo((v) => v + k)} />
        <div className="mt-3 grid grid-cols-3 items-center justify-items-center gap-x-6">
          <button
            type="button"
            aria-label="拨打"
            title="拨打"
            disabled={!to || !ready || inCall || !!busy || stopping}
            onClick={() => dial()}
            className="col-start-2 flex size-[72px] items-center justify-center rounded-full bg-ok-fill text-white transition hover:brightness-110 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent disabled:opacity-40"
          >
            {busy?.action === "dial" ? <Loader2 className="size-7 animate-spin" /> : <Phone className="size-7" fill="currentColor" strokeWidth={0} />}
          </button>
          {to && <IconButton icon={Delete} label="删除" onClick={() => setTo(to.slice(0, -1))} className="size-12" />}
        </div>
      </div>
      <div className="mt-3 text-center text-xs text-muted">
        {problem ? <p className="font-medium text-warn">{problem}</p> : !window.isSecureContext ? <p className="font-medium text-warn">这个网址不是 HTTPS，浏览器不给用麦克风，对方会听不到你</p> : <p>按这张卡的套餐计费</p>}
      </div>
      <div className="mt-3 border-t border-line pt-1">
        {busy?.action === "redial" && !inCall ? (
          <Button variant="hangup" icon={PhoneOff} className="my-2 w-full" loading={stopping} onClick={cancelPending}>
            停止重拨
          </Button>
        ) : (
          <Button variant="ghost" className="-mx-4" disabled={!canRedial || !ready || inCall || !!busy || stopping} onClick={() => dial("redial")}>
            拨打，打不通就一直重拨{to && !canRedial ? "（号码至少 5 位）" : ""}
          </Button>
        )}
        {!inCall && <QueueGreeting />}
        <Collapsible title="检测麦克风" className="mt-2">
          <MicCheck />
        </Collapsible>
      </div>
    </Card>
  );
}

const statusMeta: Record<CallRecord["status"], { label: string; tone: string }> = {
  completed: { label: "", tone: "" },
  missed: { label: "未接", tone: "text-bad" },
  rejected: { label: "已拒接", tone: "text-warn" },
  canceled: { label: "未接通", tone: "text-subtle" },
  ringing: { label: "响铃中", tone: "text-ok" },
  dialing: { label: "呼叫中", tone: "text-ok" },
  active: { label: "通话中", tone: "text-ok" },
};

function talkTime(sec: number) {
  if (sec < 60) return `${sec} 秒`;
  return `${Math.floor(sec / 60)} 分 ${sec % 60} 秒`;
}

function CallLog({ filter }: { filter: Filter }) {
  const navigate = useNavigate();
  const toast = useToast();
  const qc = useQueryClient();
  const { pro } = usePrefs();
  const [confirm, setConfirm] = useState<CallRecord | null>(null);
  const [adding, setAdding] = useState<CallRecord | null>(null);
  const list = useInfiniteQuery({
    queryKey: ["calls", filter],
    queryFn: ({ pageParam }) => api.get<Page<CallRecord>>(`/api/calls?page=${pageParam}&pageSize=40${filter === "all" ? "" : `&kind=${filter}`}`),
    initialPageParam: 1,
    getNextPageParam: (last) => (last.page * last.pageSize < last.total ? last.page + 1 : undefined),
  });
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data]);

  if (list.isPending) return <Spinner />;
  if (items.length === 0) return <Empty icon={PhoneIncoming} title={filter === "missed" ? "没有未接来电" : filter === "assistant" ? "AI 还没有接过电话" : "还没有通话"} />;
  return (
    <div className="min-w-0">
      <Card>
        <ul>
          {items.map((c) => {
            const missed = c.status === "missed";
            const Icon = missed ? PhoneMissed : c.status === "rejected" ? PhoneOff : c.direction === "in" ? PhoneIncoming : PhoneOutgoing;
            const meta = statusMeta[c.status];
            return (
              <li key={c.id} className="group flex gap-3 pl-4">
                <span className="flex size-10 shrink-0 items-center justify-center self-start mt-2.5">{c.avatar ? <PeerAvatar src={c.avatar} /> : <Icon className={clsx("size-5", missed ? "text-bad" : "text-subtle")} />}</span>
                <div className="min-w-0 flex-1 border-line py-2.5 pr-2 group-not-last:border-b">
                  <div className="flex items-center gap-1">
                    <div className="min-w-0 flex-1">
                      <p className="flex items-center gap-2">
                        <span className={clsx("truncate text-[15px] font-medium tabular-nums", missed && "text-bad")}>{c.name || c.number || "未知号码"}</span>
                        <CardName id={c.deviceId} short />
                      </p>
                      <p className="flex items-center gap-1 truncate text-[13px] text-muted">
                        {c.avatar && <Icon className={clsx("size-3.5 shrink-0", missed && "text-bad")} />}
                        <span className="truncate">
                          {c.handledBy === "assistant" ? "AI 接了 " : c.direction === "in" ? (c.status === "completed" ? "你接了 " : "") : c.status === "completed" ? "打了 " : ""}
                          {c.status === "completed" ? talkTime(c.durationSec) : <span className={meta.tone}>{meta.label}</span>}
                          {pro && soundLabel(c) && <span title="对方声音的编码和采样率"> · {soundLabel(c)}</span>}
                        </span>
                      </p>
                    </div>
                    <span className="shrink-0 text-[13px] text-subtle tabular-nums" title={dateTime(c.startedAt)}>
                      {shortTime(c.startedAt)}
                    </span>
                    {c.number && <IconButton icon={Phone} label="回拨" accent onClick={() => navigate(`/calls?to=${encodeURIComponent(c.number)}&d=${encodeURIComponent(c.deviceId)}`)} />}
                    <MoreMenu
                      items={[
                        ...(c.peer ? [{ icon: MessageSquare, label: "发短信", run: () => navigate(`/messages?d=${encodeURIComponent(c.deviceId)}&peer=${encodeURIComponent(c.peer)}`) }] : []),
                        ...(c.number && c.nameSource !== "contact" ? [{ icon: UserPlus, label: "加入通讯录", run: () => setAdding(c) }] : []),
                        { icon: Trash2, label: "删除记录", danger: true, run: () => setConfirm(c) },
                      ]}
                    />
                  </div>
                  {c.handledBy === "assistant" && <AssistantNote summary={c.summary} transcript={c.transcript} pending={!c.summary && !!c.endedAt} recording={c.hasRecording ? c.id : undefined} className="mt-1 pr-2" />}
                  {c.handledBy !== "assistant" && c.hasRecording && <Recording id={c.id} className="mt-1.5" />}
                </div>
              </li>
            );
          })}
        </ul>
      </Card>
      {list.hasNextPage && (
        <div className="pt-2 text-center">
          <Button size="sm" variant="ghost" loading={list.isFetchingNextPage} onClick={() => list.fetchNextPage()}>
            加载更多
          </Button>
        </div>
      )}
      {adding && <ContactModal initial={{ name: adding.name ?? "", number: adding.number, note: "" }} onClose={() => setAdding(null)} />}
      <ConfirmModal
        open={!!confirm}
        onClose={() => setConfirm(null)}
        danger
        title="删除这条通话记录？"
        description="删了找不回来，录音和小结也会一起删掉。"
        confirmLabel="删除"
        onConfirm={async () => {
          try {
            await api.post("/api/calls/delete", { ids: [confirm!.id] });
            qc.invalidateQueries({ queryKey: ["calls"] });
          } catch (e) {
            toast.error((e as Error).message);
          }
          setConfirm(null);
        }}
      />
    </div>
  );
}

// AssistantNote is what the AI assistant learned on a call: what it was about
// and whether to call back, and on demand the rest. brief leaves out the first
// line where that is on screen already.
export function AssistantNote({ summary, transcript, pending, recording, brief = true, className }: { summary: CallSummary | null; transcript: TranscriptLine[] | null; pending?: boolean; recording?: number; brief?: boolean; className?: string }) {
  const { pro } = usePrefs();
  const [open, setOpen] = useState(false);
  if (!summary) return <p className={clsx(className, "text-[13px] text-subtle")}>{pending ? "正在生成小结…" : "通话进行中"}</p>;
  const headline = summary.brief || summary.purpose || "没有小结";
  const callBack = callBackText(summary.callback);
  const details = (
    [
      ["对方", summary.caller],
      ["来意", summary.purpose === headline ? "" : summary.purpose],
    ] as const
  ).filter(([, v]) => v);
  const lines = transcript ?? [];
  return (
    <div className={clsx("space-y-1 text-sm", className)}>
      {brief && (
        <div>
          {headline}
          {summary.urgency === "高" && (
            <Badge tone="bad" className="ml-2">
              急
            </Badge>
          )}
          {spamCall.test(summary.category ?? "") && <Badge className="ml-2">{summary.category}</Badge>}
        </div>
      )}
      {callBack && <p className="text-[13px] text-muted">{callBack}</p>}
      {summary.error && <p className="text-[13px] text-warn">{summary.error}</p>}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        {lines.length + details.length > 0 && (
          <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex items-center gap-1 text-[13px] text-accent hover:underline">
            {open ? "收起" : lines.length > 0 ? "看对话" : "详情"}
            <ChevronDown className={clsx("size-3.5 transition", open && "rotate-180")} />
          </button>
        )}
        {recording !== undefined && <Recording id={recording} />}
      </div>
      {open && (
        <div className="max-w-lg pt-1 pb-1">
          {details.length > 0 && (
            <dl className="mb-3 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-[13px]">
              {details.map(([k, v]) => (
                <div key={k} className="contents">
                  <dt className="text-subtle">{k}</dt>
                  <dd className="text-muted">{v}</dd>
                </div>
              ))}
            </dl>
          )}
          {lines.length > 0 && <Transcript lines={lines} />}
          {pro && summary.usage && (summary.usage.inputTokens > 0 || summary.usage.outputTokens > 0) && (
            <p className="pt-2 text-xs text-subtle tabular-nums">
              用量：输入 {summary.usage.inputTokens}，输出 {summary.usage.outputTokens} tokens
            </p>
          )}
        </div>
      )}
    </div>
  );
}

// callBackText is the summary's word on calling back, or nothing where the
// assistant wrote that there is no need to.
export function callBackText(v: string | undefined): string {
  if (!v || /^(不需要|不用|无需)|^(无|否|没有)([，。、,. ]|$)/.test(v)) return "";
  return v.includes("回") ? v : `回电：${v}`;
}

// spamCall matches the call categories worth a mark.
const spamCall = /推销|骚扰|诈骗/;

// Recording is one link that says how long a recording is, and turns into its
// player; nothing is loaded before that.
export function Recording({ id, className }: { id: number; className?: string }) {
  const [open, setOpen] = useState(false);
  const length = useQuery({ queryKey: ["recording-length", id], queryFn: () => recordingLength(id), staleTime: Infinity, retry: 1 });
  if (open) return <audio controls autoPlay src={`/api/calls/${id}/recording`} className={clsx("h-9 w-full max-w-md", className)} />;
  return (
    <button type="button" onClick={() => setOpen(true)} className={clsx("flex items-center gap-1 text-[13px] text-accent hover:underline", className)}>
      <Play className="size-3" fill="currentColor" />
      听录音
      {length.data !== undefined && <span className="tabular-nums">{playTime(length.data)}</span>}
    </button>
  );
}
