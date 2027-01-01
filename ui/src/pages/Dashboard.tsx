import clsx from "clsx";
import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import {
  AlertTriangle,
  Shapes,
  Check,
  ChevronDown,
  Database,
  FlaskConical,
  HeartPulse,
  KeyRound,
  Loader2,
  MessageSquare,
  Phone,
  PhoneOff,
  PlaneTakeoff,
  RotateCcw,
  ShieldAlert,
  SignalHigh,
  Usb,
} from "lucide-react";
import { api, type Activity, type ActivityBucket, type AssistantSettings, type Callback, type CallRecord, type Conversation, type DeviceStatus, type LogEvent, type Page, type Status } from "../lib/api";
import { AssistantNote, callBackText, Recording } from "./Calls";
import { useNow, useStatus } from "../lib/hooks";
import { usePrefs } from "../lib/prefs";
import { ago, generation, operatorName, phoneNumber, shortTime, signal, type Tone } from "../lib/format";
import { spamCategories } from "../lib/categories";
import { cardMark, lineName } from "../lib/devices";
import { Badge, Button, Card, Count, IconButton, PeerAvatar, Segmented, Spinner, toneText, useToast } from "../components/ui";
import { Shares, SignalBars } from "../components/Visuals";
import { CategoryMark, SenderAvatar, preview } from "../components/MessageParts";
import { SimDialogs, type SimDialog } from "../components/SimDialogs";
import { activeChannels, useNotify } from "../components/NotifySettings";
import { CardDot, CardName, HealthText } from "../components/DeviceIdentity";

interface Issue {
  key: string;
  tone: Tone;
  icon: typeof AlertTriangle;
  title: string;
  detail: string;
  action?: { label: string; run: () => void };
}

export function Dashboard() {
  const { data: status, isPending } = useStatus();
  const { data: activity } = useQuery({ queryKey: ["activity"], queryFn: () => api.get<Activity>("/api/activity"), refetchInterval: 60000 });
  const { data: callbacks } = useQuery({ queryKey: ["callbacks"], queryFn: () => api.get<{ items: Callback[] }>("/api/calls/callbacks"), refetchInterval: 60000 });
  const [dialog, setDialog] = useState<{ device: DeviceStatus; kind: SimDialog } | null>(null);
  const { pro } = usePrefs();
  const navigate = useNavigate();
  const toast = useToast();
  const qc = useQueryClient();
  useNow(15000);

  if (isPending || !status) {
    return (
      <div className="flex h-64 items-center justify-center">
        <Spinner />
      </div>
    );
  }

  const radioOn = async (d: DeviceStatus) => {
    try {
      await api.post(`/api/devices/${encodeURIComponent(d.id)}/radio`, { on: true });
      toast.ok("已关闭飞行模式");
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const issues = findIssues(status, {
    sim: (device, kind) => setDialog({ device, kind }),
    open: (d) => navigate(`/device?d=${encodeURIComponent(d.id)}`),
    line: (d) => navigate(`/device?d=${encodeURIComponent(d.id)}&tab=calls`),
    settings: () => navigate("/settings#classifier"),
    radioOn,
  });
  const urgent = issues.filter((i) => i.tone === "bad");
  const later = issues.filter((i) => i.tone !== "bad");
  const waiting = callbacks?.items ?? [];

  return (
    <div className="space-y-6">
      <header>
        <Headline status={status} urgent={urgent} waiting={waiting} />
        <Setup status={status} />
      </header>
      {/* What cannot wait comes first; the cards follow on the right, or below on a phone. */}
      <div className="grid gap-x-8 gap-y-6 lg:grid-cols-[minmax(0,1fr)_18rem] lg:items-start">
        <div className="min-w-0 space-y-6">
          <Issues issues={urgent} />
          <Callbacks items={waiting} titled={urgent.length > 0} />
          <Issues issues={later} />
          <Today activity={activity} />
          <Recent />
        </div>
        <div className="min-w-0 space-y-6">
          <SimCards status={status} />
          <AssistantNotes />
          <Categories status={status} />
          {pro && <SystemLog />}
        </div>
      </div>
      {dialog && <SimDialogs deviceId={dialog.device.id} dialog={dialog.kind} onClose={() => setDialog(null)} pinRetries={dialog.device.modem.pinRetries} pukRetries={dialog.device.modem.pukRetries} />}
    </div>
  );
}

// Headline says the one thing its owner came to find out.
function Headline({ status, urgent, waiting }: { status: Status; urgent: Issue[]; waiting: Callback[] }) {
  let text: ReactNode = "没有漏掉什么";
  if (!status.devices.some((d) => d.enabled && d.online && d.connected)) text = "现在收不到短信和电话";
  else if (urgent.length) text = `${urgent.length} 件事要先处理`;
  else if (waiting.length) text = `${waiting.length} 个电话等你回`;
  else if (status.messages.unread)
    text = (
      <Link to="/messages?unread=1" className="hover:text-accent">
        {status.messages.unread} 条短信没看
      </Link>
    );
  return <h1 className="text-[28px] leading-tight font-semibold tracking-tight">{text}</h1>;
}

// Setup says who picks up and where the news goes, each part a link to change it.
function Setup({ status }: { status: Status }) {
  const { data: notify } = useNotify();
  const { data: assistant } = useQuery({ queryKey: ["assistant"], queryFn: () => api.get<AssistantSettings>("/api/settings/assistant") });
  if (!notify || !assistant) return <p className="mt-1.5 h-5" />;
  const channels = activeChannels(notify);
  const parts: { to: string; text: string; warn?: boolean }[] = [
    !assistant.enabled
      ? { to: "/settings#assistant", text: "AI 代接关着" }
      : assistant.problem
        ? { to: "/settings#assistant", text: "AI 现在接不了电话", warn: true }
        : { to: "/settings#assistant", text: assistant.ringDelaySec ? `响 ${assistant.ringDelaySec} 秒没人接就由 AI 接` : "来电都由 AI 接" },
    { to: "/settings#notify", text: channels ? `新消息推送到 ${channels} 个地方` : "新消息不推送" },
    // Waiting messages have a row of their own below.
    ...(status.classifier.ready || status.messages.pending > 0 ? [] : [{ to: "/settings#classifier", text: "短信不分类" }]),
  ];
  return (
    <p className="mt-1.5 flex flex-wrap gap-x-4 gap-y-1 text-sm text-muted">
      {parts.map((p) => (
        <Link key={p.to} to={p.to} className={clsx("hover:text-accent hover:underline", p.warn && "font-medium text-warn")}>
          {p.text}
        </Link>
      ))}
    </p>
  );
}

function findIssues(
  s: Status,
  h: { sim: (d: DeviceStatus, kind: SimDialog) => void; open: (d: DeviceStatus) => void; line: (d: DeviceStatus) => void; settings: () => void; radioOn: (d: DeviceStatus) => void },
): Issue[] {
  const out: Issue[] = [];
  const devices = s.devices.filter((d) => d.id && d.enabled);
  if (s.devices.filter((d) => d.online).length === 0) {
    out.push({
      key: "none",
      tone: "bad",
      icon: Usb,
      title: devices.length ? "模组都没连上" : "还没有找到模组",
      detail: "检查 USB 线和供电，插好后会自动连上",
    });
  }
  const off = s.devices.find((d) => d.id && d.online);
  if (off && devices.length === 0) {
    out.push({ key: "off", tone: "bad", icon: PhoneOff, title: "SIM 卡都停用了", detail: "启用以后才收短信和电话", action: { label: "去启用", run: () => h.open(off) } });
  }
  const multi = devices.length > 1;
  for (const d of devices) {
    if (!d.online) continue;
    const who = multi ? `${d.name}：` : "";
    if (!d.connected) {
      out.push({ key: d.id + "conn", tone: "bad", icon: Usb, title: `${who}模组断开了`, detail: d.lastError || "正在重连" });
      continue;
    }
    switch (d.modem.sim) {
      case "SIM PIN":
        out.push({
          key: d.id + "pin",
          tone: "bad",
          icon: KeyRound,
          title: `${who}SIM 卡要输 PIN`,
          detail: d.pinBlocked ? "上次自动输 PIN 没成功，怕锁卡所以不再试" : "解锁之前收不到短信和电话",
          action: { label: "输入 PIN", run: () => h.sim(d, "pin") },
        });
        break;
      case "SIM PUK":
        out.push({ key: d.id + "puk", tone: "bad", icon: KeyRound, title: `${who}SIM 卡锁住了`, detail: "PIN 连续输错，要用 PUK 码解锁", action: { label: "用 PUK 解锁", run: () => h.sim(d, "puk") } });
        break;
      case "NOT INSERTED":
        out.push({ key: d.id + "nosim", tone: "bad", icon: AlertTriangle, title: `${who}没插 SIM 卡`, detail: "先断电，再看卡有没有插好、方向对不对" });
        break;
    }
    if (d.modem.functionality === 4) {
      out.push({ key: d.id + "air", tone: "bad", icon: PlaneTakeoff, title: `${who}开着飞行模式`, detail: "收不到短信和电话", action: { label: "关闭飞行模式", run: () => h.radioOn(d) } });
    } else if (d.modem.sim === "READY" && !d.modem.registered) {
      out.push({ key: d.id + "reg", tone: "bad", icon: SignalHigh, title: `${who}没有信号`, detail: `${d.modem.registration || "状态未知"}。一直不好就检查天线，或重启模组。`, action: { label: "查看设备", run: () => h.open(d) } });
    }
    // What keeps calls out while the SIM and the network are fine.
    if (d.modem.sim === "READY" && d.modem.registered && d.voice.state === "down") {
      out.push({ key: d.id + "line", tone: "bad", icon: PhoneOff, title: `${who}接不到电话`, detail: `${d.voice.detail}。${d.voice.since ? `${ago(d.voice.since)}开始的。` : ""}`, action: { label: "查看线路", run: () => h.line(d) } });
    } else if (d.voice.state === "ok" && d.voice.using !== d.voice.line) {
      out.push({ key: d.id + "line", tone: "warn", icon: PhoneOff, title: `${who}电话暂时走模组`, detail: `${d.voice.detail}。`, action: { label: "查看线路", run: () => h.line(d) } });
    }
    const health = d.health;
    if (health.suspended) {
      out.push({ key: d.id + "suspend", tone: "bad", icon: ShieldAlert, title: `${who}重启了 3 次还没好`, detail: "不再自动重启。检查是不是欠费、天线和供电。", action: { label: "查看设备", run: () => h.open(d) } });
    } else if (health.pingFailures >= 2) {
      out.push({ key: d.id + "hang", tone: "bad", icon: HeartPulse, title: `${who}模组可能卡死了`, detail: health.autoRecover ? "再没回应就自动重连，不行会重启" : "自动修复关着，要手动重启模组", action: { label: "查看设备", run: () => h.open(d) } });
    } else if (health.level === "bad" && health.selfTest?.state === "failed") {
      out.push({ key: d.id + "selftest", tone: "bad", icon: FlaskConical, title: `${who}试收发没通过`, detail: health.selfTest.detail, action: { label: "查看设备", run: () => h.open(d) } });
    } else if (health.recoveries[0] && Date.now() - new Date(health.recoveries[0].at).getTime() < 3600000) {
      const r = health.recoveries[0];
      out.push({ key: d.id + "recovered", tone: "warn", icon: RotateCcw, title: `${who}1 小时内自动${r.action}过`, detail: `因为${r.reason}${r.error ? `，没成功：${r.error}` : ""}。经常这样就检查供电和 USB 线。`, action: { label: "查看设备", run: () => h.open(d) } });
    }
    const { storageUsed: used, storageTotal: total } = d.modem;
    if (total > 0 && used / total >= 0.8) {
      out.push({ key: d.id + "store", tone: "warn", icon: Database, title: `${who}模组里的短信快满了（${used}/${total}）`, detail: "满了就收不到新短信。确认“入库后从模组删除”开着。" });
    }
  }
  if (!s.classifier.ready && s.messages.pending > 0) {
    out.push({ key: "nollm", tone: "warn", icon: Shapes, title: `${s.messages.pending} 条短信没分类`, detail: "要先选好用哪家的大模型", action: { label: "去设置", run: h.settings } });
  } else if (s.classifier.enabled && s.classifier.lastError) {
    out.push({ key: "llm", tone: "warn", icon: Shapes, title: "短信分类出错了", detail: s.classifier.lastError, action: { label: "检查设置", run: h.settings } });
  }
  return out;
}

// Section is a card with its name above its rows.
function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section>
      <div className="mb-2 flex h-8 items-center justify-between gap-3">
        <h2 className="text-[17px] font-semibold tracking-tight">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

function More({ to, children = "全部" }: { to: string; children?: ReactNode }) {
  return (
    <Link to={to} className="text-sm text-accent hover:underline">
      {children}
    </Link>
  );
}

function Issues({ issues }: { issues: Issue[] }) {
  if (issues.length === 0) return null;
  return (
    <Card>
      <ul className="divide-y divide-line">
        {issues.map((i) => (
          <li key={i.key} className="flex items-center gap-3 px-4 py-3">
            <i.icon className={clsx("size-5 shrink-0 self-start", toneText[i.tone])} />
            <div className="min-w-0 flex-1">
              <p className="text-[15px] font-medium">{i.title}</p>
              <p className="text-[13px] text-muted">{i.detail}</p>
            </div>
            {i.action && (
              <Button size="sm" variant={i.tone === "bad" ? "primary" : "ghost"} onClick={i.action.run}>
                {i.action.label}
              </Button>
            )}
          </li>
        ))}
      </ul>
    </Card>
  );
}

// ---------------- Call backs ----------------

// Callbacks lists calls still waiting for a call back, so nothing the
// assistant took down gets forgotten. Calling back takes a row off the list.
// Callbacks are the calls to return. The page's headline names them, unless it
// has something more pressing to say.
function Callbacks({ items, titled }: { items: Callback[]; titled: boolean }) {
  const navigate = useNavigate();
  const qc = useQueryClient();
  const toast = useToast();
  if (items.length === 0) return null;
  const done = async (c: Callback) => {
    try {
      await api.post(`/api/calls/${c.id}/callback-done`);
      qc.invalidateQueries({ queryKey: ["callbacks"] });
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  const list = (
    <Card>
      <ul className="divide-y divide-line">
        {items.map((c) => (
          <li key={c.id} className="flex items-center gap-3 px-4 py-3">
            {c.avatar && <PeerAvatar src={c.avatar} className="self-start" />}
            <div className="min-w-0 flex-1">
              <p className="flex items-baseline gap-2">
                <span className="truncate text-[15px] font-semibold tabular-nums">{c.name || c.number}</span>
                {c.urgency === "高" && <Badge tone="bad">急</Badge>}
                <span className="shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.startedAt)}</span>
                <CardName id={c.deviceId} short className="self-center" />
              </p>
              <p className="line-clamp-2 text-sm">{c.reason}</p>
              {callBackText(c.callback) && <p className="truncate text-[13px] text-muted">{callBackText(c.callback)}</p>}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              <IconButton icon={Check} label="不用回了" onClick={() => done(c)} />
              <IconButton icon={MessageSquare} label="发短信" onClick={() => navigate(`/messages?d=${encodeURIComponent(c.deviceId)}&peer=${encodeURIComponent(c.peer)}`)} />
              <button
                type="button"
                aria-label={`回拨 ${c.name || c.number}`}
                title="回拨"
                onClick={() => navigate(`/calls?to=${encodeURIComponent(c.number)}&d=${encodeURIComponent(c.deviceId)}`)}
                className="ml-1 flex size-10 items-center justify-center rounded-full bg-ok-fill text-white transition hover:brightness-110 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
              >
                <Phone className="size-[18px]" fill="currentColor" strokeWidth={0} />
              </button>
            </div>
          </li>
        ))}
      </ul>
    </Card>
  );
  return titled ? <Section title="等你回的电话">{list}</Section> : list;
}

// ---------------- Today ----------------

function bucketLabel(b: ActivityBucket, hourly: boolean): string {
  const d = new Date(b.start);
  return hourly ? `${d.getHours()}:00` : `${d.getMonth() + 1}/${d.getDate()}`;
}

// Today shows how the day's calls and messages split, over when they came.
function Today({ activity }: { activity?: Activity }) {
  const navigate = useNavigate();
  const { data: notify } = useNotify();
  const rules = notify?.rules;
  const muted = !!rules && activeChannels(notify) > 0 && (!rules.sms || spamCategories.every((c) => rules.skipCategories.includes(c)));
  if (!activity)
    return (
      <Card className="flex h-72 items-center justify-center">
        <Spinner />
      </Card>
    );
  const t = activity.days[activity.days.length - 1];
  return (
    <Section title="今天">
      <Card>
        <div className="grid gap-x-10 gap-y-5 px-5 pt-4 pb-5 sm:grid-cols-2">
          <Shares
            title="来电"
            unit="个"
            total={t.calls}
            empty="还没有人打来"
            parts={[
              { label: "你接的", value: Math.max(0, t.calls - t.ai - t.missed), className: "bg-ok-fill" },
              { label: "AI 接的", value: t.ai, className: "bg-ok-fill/50", onClick: () => navigate("/calls?kind=assistant") },
              { label: "没接", value: t.missed, className: "bg-bad-fill", onClick: () => navigate("/calls?kind=missed") },
            ]}
          />
          <Shares
            title="短信"
            unit="条"
            total={t.sms}
            empty="还没有短信"
            parts={[
              { label: "验证码", value: t.codes, className: "bg-accent-fill/50" },
              { label: "其他", value: Math.max(0, t.sms - t.codes - t.spam), className: "bg-accent-fill" },
              { label: muted ? "营销骚扰，没推送" : "营销骚扰", value: t.spam, className: "bg-subtle", onClick: () => navigate(`/messages?category=${encodeURIComponent(spamCategories.join(","))}&since=today`) },
            ]}
          />
        </div>
        <Timeline activity={activity} />
      </Card>
    </Section>
  );
}

function Timeline({ activity }: { activity: Activity }) {
  const [range, setRange] = useState<"hours" | "days">("hours");
  const [hover, setHover] = useState<number | null>(null);
  const hourly = range === "hours";
  const data = activity[range];
  const peak = Math.max(...data.map((b) => Math.max(b.sms, b.calls)), 0);
  // A round scale with a tick in the middle.
  const step = peak <= 4 ? 2 : peak <= 10 ? 5 : peak <= 20 ? 10 : Math.ceil(peak / 20) * 10;
  const max = Math.max(step * 2, Math.ceil(peak / step) * step);
  const sum = data.reduce((acc, b) => ({ sms: acc.sms + b.sms, calls: acc.calls + b.calls }), { sms: 0, calls: 0 });
  const at = hover !== null ? data[hover] : undefined;
  const shown = at ?? sum;
  const bar = "w-1/2 max-w-2.5 rounded-t-[3px]";
  return (
    <div className="border-t border-line px-5 pt-3 pb-3">
      <div className="mb-3 flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px] text-muted">
        <Segmented
          size="sm"
          label="时间范围"
          value={range}
          onChange={(r) => {
            setRange(r);
            setHover(null);
          }}
          options={[
            { value: "hours", label: "24 小时" },
            { value: "days", label: "7 天" },
          ]}
        />
        <span className="ml-auto tabular-nums">{at && (hourly ? `${bucketLabel(at, true)} 起一小时` : bucketLabel(at, false))}</span>
        <span className="flex items-center gap-1.5">
          <span className="size-2 rounded-[2px] bg-ok-fill" />
          来电 <b className="font-medium text-fg tabular-nums">{shown.calls}</b>
        </span>
        <span className="flex items-center gap-1.5">
          <span className="size-2 rounded-[2px] bg-accent-fill" />
          短信 <b className="font-medium text-fg tabular-nums">{shown.sms}</b>
        </span>
      </div>
      <div onMouseLeave={() => setHover(null)} className="pl-6">
        <div className="relative flex h-32 items-end gap-[2px]">
          <div className="pointer-events-none absolute inset-0">
            {[max, max / 2, 0].map((v) => (
              <div key={v} className="absolute inset-x-0 border-t border-line" style={{ top: `${(1 - v / max) * 100}%` }}>
                <span className="absolute -top-2 -left-6 w-4 text-right text-[11px] text-subtle tabular-nums">{v}</span>
              </div>
            ))}
          </div>
          {data.map((b, i) => (
            <div
              key={b.start}
              role="img"
              aria-label={`${bucketLabel(b, hourly)}：来电 ${b.calls}，短信 ${b.sms}`}
              onMouseEnter={() => setHover(i)}
              onClick={() => setHover(i)}
              className={clsx("relative flex h-full min-w-0 flex-1 items-end justify-center gap-[2px]", hover === i && "bg-line")}
            >
              <div className={clsx(bar, "bg-ok-fill")} style={{ height: `${(b.calls / max) * 100}%`, minHeight: b.calls ? 3 : 0 }} />
              <div className={clsx(bar, "bg-accent-fill")} style={{ height: `${(b.sms / max) * 100}%`, minHeight: b.sms ? 3 : 0 }} />
            </div>
          ))}
        </div>
        <div className="mt-1.5 flex gap-[2px] text-[11px] text-subtle tabular-nums">
          {data.map((b, i) => (
            <span key={b.start} className="flex min-w-0 flex-1 justify-center">
              <span className="whitespace-nowrap">{i === data.length - 1 ? (hourly ? "现在" : "今天") : !hourly || (i % 6 === 0 && i < data.length - 3) ? bucketLabel(b, hourly) : ""}</span>
            </span>
          ))}
        </div>
      </div>
    </div>
  );
}

// ---------------- SIM cards ----------------

// signalAdvice explains a weak signal in plain words, or returns "".
function signalAdvice(bars: number, sinr: number | null): string {
  const noisy = sinr !== null && sinr < 0;
  if (bars >= 3 && !noisy) return "";
  if (bars <= 1) return "信号很弱，来电和短信可能收不到。建议把天线移到窗边、远离金属和其他电器。";
  if (noisy) return "信号一般，干扰较大（SINR 低于 0），通话可能断续。可以调整天线方向或换个位置。";
  return "信号一般，可以调整天线位置让信号更稳定。";
}

function SimCards({ status }: { status: Status }) {
  const navigate = useNavigate();
  if (status.devices.length === 0) return null;
  return (
    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-1">
      {status.devices.map((d, i) => (
        <SimCard key={d.id || "pending" + i} d={d} line={cardMark(status, d.id)?.color.line} onClick={() => d.id && navigate(`/device?d=${encodeURIComponent(d.id)}`)} />
      ))}
    </div>
  );
}

function SimCard({ d, line, onClick }: { d: DeviceStatus; line?: string; onClick: () => void }) {
  const { pro } = usePrefs();
  const sig = signal(d.modem);
  const live = d.online && d.connected;
  const cell = d.modem.cell;
  const weak = live ? signalAdvice(sig.bars, cell?.valid ? cell.sinr : null) : "";
  const number = phoneNumber(d.identity.number);
  return (
    <button type="button" onClick={onClick} className={clsx("sim block w-full px-4 pt-3.5 pb-3 text-left outline-none [--cut:1.625rem] [--edge:1.5px] hover:bg-panel-2 focus-visible:bg-panel-2", line, !d.enabled && "opacity-60")}>
      <div className="flex items-center gap-2 pr-6">
        {d.id ? <CardDot id={d.id} /> : <Loader2 className="size-4 animate-spin text-muted" />}
        <span className="min-w-0 truncate text-[15px] font-semibold">{d.name}</span>
        <HealthText d={d} />
      </div>
      {number && <p className="mt-3 text-xl font-medium tracking-tight tabular-nums">{number}</p>}
      <p className={clsx("flex items-center gap-2 text-[13px] text-muted", number ? "mt-1" : "mt-3")}>
        <span className="truncate">{live ? operatorName(d.modem.operator) || "没有注册到网络" : d.lastSeen ? `最后在线 ${ago(d.lastSeen)}` : d.endpoint}</span>
        {live && (
          <>
            <span className="ml-auto">{generation(d.modem.accessTech)}</span>
            <SignalBars bars={sig.bars} tone={sig.tone} label={`信号${sig.label}`} className="h-3" />
          </>
        )}
      </p>
      {weak && <p className="mt-2 text-xs leading-relaxed text-warn">{weak}</p>}
      {pro && live && (
        <p className="mt-2 flex flex-wrap gap-x-3 border-t border-line pt-2 text-xs text-muted tabular-nums">
          {sig.dbm !== null && <span>{cell?.valid ? "RSRP" : "信号"} {sig.dbm}</span>}
          {cell?.valid && <span>SINR {cell.sinr}</span>}
          {cell?.valid && cell.band ? <span>B{cell.band}</span> : null}
          {d.health.pingLatencyMs ? <span>{d.health.pingLatencyMs} ms</span> : null}
          {d.modem.storageTotal > 0 && <span>存储 {Math.max(0, d.modem.storageUsed)}/{d.modem.storageTotal}</span>}
          {lineName[d.voice.using] && <span>{lineName[d.voice.using]}</span>}
        </p>
      )}
    </button>
  );
}

// ---------------- Categories ----------------

function Categories({ status }: { status: Status }) {
  const entries = Object.entries(status.messages.categories)
    .filter(([, n]) => n > 0)
    .sort((a, b) => b[1] - a[1]);
  if (entries.length < 2) return null;
  const most = entries[0][1];
  return (
    <Section title="短信分类">
      <ul className="space-y-1">
        {entries.slice(0, 8).map(([name, n]) => (
          <li key={name}>
            <Link to={`/messages?category=${encodeURIComponent(name)}`} className="group grid grid-cols-[4.5rem_minmax(0,1fr)_2.5rem] items-center gap-2 py-0.5 text-[13px]">
              <span className="truncate text-muted group-hover:text-accent">{name}</span>
              <span className="h-2 rounded-r-[3px] bg-accent-fill" style={{ width: `${Math.max(2, (n / most) * 100)}%` }} />
              <span className="text-right tabular-nums">{n}</span>
            </Link>
          </li>
        ))}
      </ul>
    </Section>
  );
}

// ---------------- System log ----------------

// routine are log lines left to the 日志 page: reconnects, and notes already
// shown as calls.
const routine = /^【[^】]+】(已连接模组|AI 语音：|AI 助手通话小结)/;

function SystemLog() {
  const { data } = useQuery({ queryKey: ["events", "feed"], queryFn: () => api.get<LogEvent[]>("/api/events?limit=40") });
  const shown = (data ?? []).filter((e) => e.level !== "info" || !routine.test(e.text)).slice(0, 6);
  if (shown.length === 0) return null;
  return (
    <Section title="系统日志" action={<More to="/logs" />}>
      <ol className="space-y-2">
        {shown.map((e) => (
          <li key={e.id} className="flex gap-3 text-[13px]">
            <span className="w-14 shrink-0 text-subtle tabular-nums">{shortTime(e.at)}</span>
            <span className={clsx("line-clamp-2 min-w-0", e.level === "error" ? "text-bad" : e.level === "warn" ? "text-warn" : "text-muted")}>{e.text}</span>
          </li>
        ))}
      </ol>
    </Section>
  );
}

// ---------------- Recent messages ----------------

function Recent() {
  const { data } = useQuery({ queryKey: ["conversations", "recent"], queryFn: () => api.get<Page<Conversation>>("/api/conversations?pageSize=6") });
  if (!data?.items.length) return null;
  return (
    <Section title="最近短信" action={<More to="/messages" />}>
      <Card>
        <ul>
          {data.items.map((c) => (
            <li key={c.deviceId + c.peer} className="group">
              <Link to={`/messages?d=${encodeURIComponent(c.deviceId)}&peer=${encodeURIComponent(c.peer)}`} className="flex min-w-0 items-center gap-3 pl-4 hover:bg-panel-2">
                <SenderAvatar message={{ ...c.last, category: c.last.direction === "out" ? "个人消息" : c.last.category, avatar: c.avatar }} />
                <div className="min-w-0 flex-1 border-line py-2.5 pr-4 group-not-last:border-b">
                  <div className="flex items-center gap-2">
                    <span className={clsx("truncate text-[15px]", c.unread ? "font-semibold" : "font-medium")}>{c.name || (c.last.direction === "in" ? c.last.sender || c.peer : c.peer)}</span>
                    {c.last.direction === "in" && <CategoryMark name={c.last.category} />}
                    <CardName id={c.deviceId} className="ml-auto" />
                    <span className="shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.lastAt)}</span>
                  </div>
                  <div className="flex items-center gap-2">
                    <p className="min-w-0 flex-1 truncate text-sm text-muted">
                      {c.last.direction === "out" && "我："}
                      {preview(c.last)}
                    </p>
                    {c.unread > 0 && <Count n={c.unread} />}
                  </div>
                </div>
              </Link>
            </li>
          ))}
        </ul>
      </Card>
    </Section>
  );
}

// ---------------- AI notes ----------------

// AssistantNotes lists the calls the AI assistant took lately, one line each;
// a row opens to the full note.
function AssistantNotes() {
  const [open, setOpen] = useState<number | null>(null);
  const { data } = useQuery({ queryKey: ["calls", "dashboard"], queryFn: () => api.get<Page<CallRecord>>("/api/calls?page=1&pageSize=30") });
  // Only notes from the last three days; older ones live on the 电话 page.
  const since = Date.now() - 3 * 86400_000;
  const notes = (data?.items ?? []).filter((c) => c.handledBy === "assistant" && new Date(c.startedAt).getTime() > since).slice(0, 5);
  if (notes.length === 0) return null;
  return (
    <Section title="AI 接的电话" action={<More to="/calls?kind=assistant" />}>
      <ul className="divide-y divide-line border-y border-line">
        {notes.map((c) => {
          const s = c.summary;
          const expanded = open === c.id;
          return (
            <li key={c.id}>
              <button type="button" aria-expanded={expanded} onClick={() => setOpen(expanded ? null : c.id)} className="group flex w-full items-start gap-2 py-2.5 text-left">
                <span className="min-w-0 flex-1">
                  <span className="flex items-baseline gap-2">
                    <span className="truncate text-sm font-medium tabular-nums group-hover:text-accent">{c.name || c.number || "未知号码"}</span>
                    {s?.urgency === "高" && <Badge tone="bad">急</Badge>}
                    <span className="shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.startedAt)}</span>
                  </span>
                  <span className="line-clamp-2 text-[13px] text-muted">{s?.brief || s?.purpose || (c.endedAt ? "正在生成小结…" : "通话进行中")}</span>
                </span>
                <ChevronDown className={clsx("mt-1 size-4 shrink-0 text-subtle transition", expanded && "rotate-180")} />
              </button>
              {expanded && (
                <div className="pb-3">
                  <AssistantNote summary={c.summary} transcript={c.transcript} pending={!c.summary && !!c.endedAt} brief={false} />
                  {c.hasRecording && <Recording id={c.id} />}
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </Section>
  );
}
