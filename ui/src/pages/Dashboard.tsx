import clsx from "clsx";
import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import {
  AlertTriangle,
  Shapes,
  Check,
  ChevronDown,
  ChevronRight,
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
import { api, type Activity, type ActivityBucket, type Callback, type CallRecord, type Conversation, type DeviceStatus, type LogEvent, type Page, type Status } from "../lib/api";
import { AssistantNote, callBackText, noteState, spamCall } from "./Calls";
import { useNow, useOutdated, useStatus } from "../lib/hooks";
import { usePrefs } from "../lib/prefs";
import { assistantQuery } from "../lib/queries";
import { ago, generation, operatorName, phoneNumber, shortTime, signal, type Tone } from "../lib/format";
import { spamCategories } from "../lib/categories";
import { cardMark, inService, lineName, restarting } from "../lib/devices";
import { routine, technical } from "../lib/logLines";
import { Badge, Button, Card, Count, IconButton, LoadError, PeerAvatar, Segmented, Spinner, toneText, useToast } from "../components/ui";
import { Shares, SignalBars } from "../components/Visuals";
import { CategoryMark, SenderAvatar, displayPeer, preview } from "../components/MessageParts";
import { MoreMenu } from "../components/Popover";
import { SimDialogs, type SimDialog } from "../components/SimDialogs";
import { activeChannels, useNotify } from "../components/NotifySettings";
import { CardDot, CardName, HealthText } from "../components/DeviceIdentity";

interface Issue {
  key: string;
  tone: Tone;
  icon: typeof AlertTriangle;
  title: string;
  detail: string;
  action?: { label: string; run: () => void; loading?: boolean };
}

export function Dashboard() {
  const gateway = useStatus();
  const { data: status } = gateway;
  const { data: activity } = useQuery({ queryKey: ["activity"], queryFn: () => api.get<Activity>("/api/activity"), refetchInterval: 60000 });
  const { data: callbacks } = useQuery({ queryKey: ["callbacks"], queryFn: () => api.get<{ items: Callback[] }>("/api/calls/callbacks"), refetchInterval: 60000 });
  const [dialog, setDialog] = useState<{ id: string; kind: SimDialog } | null>(null);
  const [radioBusy, setRadioBusy] = useState("");
  const { pro } = usePrefs();
  const navigate = useNavigate();
  const toast = useToast();
  const qc = useQueryClient();
  useNow(15000);

  if (!status) {
    if (gateway.isError) return <LoadError query={gateway} page />;
    return (
      <div className="flex h-64 items-center justify-center">
        <Spinner />
      </div>
    );
  }

  const radioOn = async (d: DeviceStatus) => {
    setRadioBusy(d.id);
    try {
      await api.post(`/api/devices/${encodeURIComponent(d.id)}/radio`, { on: true });
      toast.ok("已关闭飞行模式");
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setRadioBusy("");
    }
  };

  const issues = findIssues(status, {
    sim: (d, kind) => setDialog({ id: d.id, kind }),
    open: (d) => navigate(`/device?d=${encodeURIComponent(d.id)}`),
    line: (d) => navigate(`/device?d=${encodeURIComponent(d.id)}&tab=calls`),
    settings: () => navigate("/settings#classifier"),
    radioOn,
    radioBusy,
  });
  const urgent = issues.filter((i) => i.tone === "bad");
  const later = issues.filter((i) => i.tone !== "bad");
  const waiting = callbacks?.items ?? [];
  const usable = status.devices.some((d) => inService(d) && d.modem.sim === "READY");

  return (
    <div className="space-y-6">
      <header>
        <Headline status={status} usable={usable} urgent={urgent} waiting={callbacks?.items} />
        <Setup status={status} />
      </header>
      {/* What cannot wait comes first; the cards follow on the right, or below on a phone. */}
      <div className="grid gap-x-8 gap-y-6 lg:grid-cols-[minmax(0,1fr)_18rem] lg:items-start">
        <div className="min-w-0 space-y-6">
          <Issues issues={urgent} titled={urgent.length > 1} />
          <Callbacks items={waiting} titled={urgent.length > 0 || !usable} />
          <Issues issues={later} titled />
          <Recent />
          <Today activity={activity} />
        </div>
        <div className="min-w-0 space-y-6">
          <SimCards status={status} />
          <AssistantNotes waiting={waiting} />
          {pro && <SystemLog />}
        </div>
      </div>
      {dialog && <SimDialogs deviceId={dialog.id} dialog={dialog.kind} onClose={() => setDialog(null)} />}
    </div>
  );
}

// Headline says the one thing its owner came to find out.
function Headline({ status, usable, urgent, waiting }: { status: Status; usable: boolean; urgent: Issue[]; waiting: Callback[] | undefined }) {
  const outdated = useOutdated();
  // Not said before everything is known.
  let text: ReactNode = waiting && !outdated ? "没有漏掉什么" : "首页";
  if (urgent.length === 1) text = urgent[0].title;
  else if (!usable) text = "现在收不到短信和电话";
  else if (urgent.length) text = `${urgent.length} 件事要先处理`;
  else if (waiting?.length) text = `${waiting.length} 个电话等你回`;
  else if (status.missedCalls)
    text = (
      <Link to="/calls" className="hover:text-accent">
        {status.missedCalls} 个电话没看
        <ChevronRight className="inline size-6 text-subtle" aria-hidden />
      </Link>
    );
  else if (status.messages.unread)
    text = (
      <Link to="/messages?unread=1" className="hover:text-accent">
        {status.messages.unread} 条短信没看
        <ChevronRight className="inline size-6 text-subtle" aria-hidden />
      </Link>
    );
  return <h1 className="text-[28px] leading-tight font-semibold tracking-tight">{text}</h1>;
}

// Setup names what is off or broken, each part a link to change it.
function Setup({ status }: { status: Status }) {
  const { data: notify } = useNotify();
  const { data: assistant } = useQuery(assistantQuery);
  if (!notify || !assistant) return null;
  const parts: { to: string; text: string; warn?: boolean }[] = [];
  if (!assistant.enabled) parts.push({ to: "/settings#assistant", text: "AI 代接关着" });
  else if (assistant.problem) parts.push({ to: "/settings#assistant", text: "AI 现在接不了电话", warn: true });
  if (activeChannels(notify) === 0) parts.push({ to: "/settings#notify", text: "新消息不推送" });
  if (!status.classifier.enabled) parts.push({ to: "/settings#classifier", text: "短信不分类" });
  if (parts.length === 0) return null;
  return (
    <p className="mt-1.5 flex flex-wrap gap-x-4 gap-y-1 text-sm">
      {parts.map((p) => (
        <Link key={p.to} to={p.to} className={clsx("hover:underline", p.warn ? "font-medium text-warn" : "text-accent")}>
          {p.text}
        </Link>
      ))}
    </p>
  );
}

const registrationHint: Record<string, string> = {
  注册被拒绝: "运营商拒绝了这张卡，先查是不是欠费或停机",
  搜网中: "正在找网络。一直不好就检查天线，或重启模组。",
};

function findIssues(
  s: Status,
  h: { sim: (d: DeviceStatus, kind: SimDialog) => void; open: (d: DeviceStatus) => void; line: (d: DeviceStatus) => void; settings: () => void; radioOn: (d: DeviceStatus) => void; radioBusy: string },
): Issue[] {
  const out: Issue[] = [];
  const devices = s.devices.filter((d) => d.id && d.enabled);
  const found = devices.some((d) => d.online || restarting(d));
  if (devices.length ? !found : !s.devices.some((d) => d.online)) {
    out.push({
      key: "none",
      tone: "bad",
      icon: Usb,
      title: devices.length > 1 ? "模组都没找到" : "没找到模组",
      detail: "检查 USB 线和供电，插好后会自动连上",
    });
  }
  const off = s.devices.find((d) => d.id && d.online);
  if (off && devices.length === 0) {
    out.push({ key: "off", tone: "bad", icon: PhoneOff, title: "SIM 卡都停用了", detail: "启用以后才收短信，也才能发短信、打电话", action: { label: "去启用", run: () => h.open(off) } });
  }
  const multi = devices.length > 1;
  for (const d of devices) {
    const who = multi ? `${d.name}：` : "";
    if (restarting(d)) continue;
    if (!d.online) {
      if (found) out.push({ key: d.id + "gone", tone: "bad", icon: Usb, title: `${who}没找到模组`, detail: "检查 USB 线和供电，插好后会自动连上", action: { label: "查看这张卡", run: () => h.open(d) } });
      continue;
    }
    if (!d.connected) {
      out.push({ key: d.id + "conn", tone: "bad", icon: Usb, title: `${who}模组断开了`, detail: `正在重连${d.lastError && `（${d.lastError}）`}` });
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
      out.push({ key: d.id + "air", tone: "bad", icon: PlaneTakeoff, title: `${who}开着飞行模式`, detail: "收不到短信和电话", action: { label: "关闭飞行模式", run: () => h.radioOn(d), loading: h.radioBusy === d.id } });
    } else if (d.modem.sim === "READY" && !d.modem.registered && d.voice.state !== "switching") {
      out.push({ key: d.id + "reg", tone: "bad", icon: SignalHigh, title: `${who}无服务`, detail: registrationHint[d.modem.registration] ?? "一直不好就检查天线，或重启模组", action: { label: "查看这张卡", run: () => h.open(d) } });
    }
    // What keeps calls out while the SIM and the network are fine.
    if (d.modem.sim === "READY" && d.modem.registered && d.voice.state === "down") {
      out.push({ key: d.id + "line", tone: "bad", icon: PhoneOff, title: `${who}接不到电话`, detail: `${d.voice.detail}。${d.voice.since ? `${ago(d.voice.since)}开始的。` : ""}`, action: { label: "查看线路", run: () => h.line(d) } });
    } else if (d.voice.state === "ok" && d.voice.using !== d.voice.line) {
      out.push({ key: d.id + "line", tone: "warn", icon: PhoneOff, title: `${who}电话暂时走模组`, detail: d.voice.detail, action: { label: "查看线路", run: () => h.line(d) } });
    }
    const health = d.health;
    if (health.suspended) {
      out.push({ key: d.id + "suspend", tone: "bad", icon: ShieldAlert, title: `${who}模组重启了 3 次还没好`, detail: "不再自动重启。检查是不是欠费、天线和供电。", action: { label: "查看这张卡", run: () => h.open(d) } });
    } else if (health.pingFailures >= 2) {
      out.push({ key: d.id + "hang", tone: "bad", icon: HeartPulse, title: `${who}模组没反应`, detail: health.autoRecover ? "再没回应就自动重连，不行会重启" : "自动修复关着，要手动重启模组", action: { label: health.autoRecover ? "查看这张卡" : "去重启", run: () => h.open(d) } });
    } else if (health.level === "bad" && health.selfTest?.state === "failed") {
      out.push({ key: d.id + "selftest", tone: "bad", icon: FlaskConical, title: `${who}短信试发没通过`, detail: health.selfTest.detail, action: { label: "查看这张卡", run: () => h.open(d) } });
    } else if (health.recoveries[0] && Date.now() - new Date(health.recoveries[0].at).getTime() < 3600000) {
      const r = health.recoveries[0];
      out.push({ key: d.id + "recovered", tone: "warn", icon: RotateCcw, title: `${who}1 小时内自动修复过`, detail: `${r.action}，因为${r.reason}${r.error ? `，没成功：${r.error}` : ""}。经常这样就检查供电和 USB 线。`, action: { label: "查看这张卡", run: () => h.open(d) } });
    }
    const { storageUsed: used, storageTotal: total } = d.modem;
    if (total > 0 && used / total >= 0.8) {
      out.push({ key: d.id + "store", tone: "warn", icon: Database, title: `${who}模组里的短信快满了（${used}/${total}）`, detail: "满了就收不到新短信。号码托管的启动参数里有 -delete-after-save=false 就去掉。" });
    }
  }
  if (s.classifier.enabled && !s.classifier.ready && s.messages.pending > 0) {
    out.push({ key: "nollm", tone: "warn", icon: Shapes, title: `${s.messages.pending} 条短信没分类`, detail: "要先选好用哪家的 AI", action: { label: "去设置", run: h.settings } });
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

// Issues lists what is wrong. A single urgent one has its title in the page's
// headline, so its row goes untitled.
function Issues({ issues, titled }: { issues: Issue[]; titled: boolean }) {
  if (issues.length === 0) return null;
  return (
    <Card>
      <ul className="divide-y divide-line">
        {issues.map((i, index) => (
          <li key={i.key} className="flex items-center gap-3 px-4 py-3">
            <i.icon className={clsx("size-5 shrink-0", titled && "mt-px self-start", toneText[i.tone])} />
            <div className="min-w-0 flex-1">
              {titled && <p className="text-[15px] font-medium">{i.title}</p>}
              <p className={titled ? "text-[13px] text-muted" : "text-[15px]"}>{i.detail}</p>
            </div>
            {i.action && (
              <Button size="sm" variant={i.tone !== "bad" ? "ghost" : index === 0 ? "primary" : "secondary"} className={i.tone !== "bad" ? "-mr-3" : undefined} loading={i.action.loading} onClick={i.action.run}>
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
// assistant took down gets forgotten; a call it took opens to the full note.
// Calling back takes a row off the list. The page's headline names them, unless
// it has something more pressing to say.
function Callbacks({ items, titled }: { items: Callback[]; titled: boolean }) {
  const navigate = useNavigate();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState<number | null>(null);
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
        {items.map((c) => {
          const ai = c.handledBy === "assistant";
          const expanded = open === c.id;
          const text = (
            <span className="min-w-0 flex-1">
              <span className="flex items-center gap-2">
                <span className="truncate text-[15px] font-semibold tabular-nums">{c.name || phoneNumber(c.number)}</span>
                {c.urgency === "高" && <Badge tone="bad">急</Badge>}
                {spamCall.test(c.summary?.category ?? "") && <Badge>{c.summary!.category}</Badge>}
                <span className="shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.startedAt)}</span>
                <CardName id={c.deviceId} short />
              </span>
              <span className="line-clamp-2 text-sm">{!ai && c.status === "rejected" ? "已拒接" : c.reason}</span>
              {!expanded && callBackText(c.callback) && <span className="block truncate text-[13px] text-muted">{callBackText(c.callback)}</span>}
            </span>
          );
          return (
            <li key={c.id} className="px-4 py-3">
              <div className="flex items-center gap-3">
                {c.avatar && <PeerAvatar src={c.avatar} className="self-start" />}
                {ai ? (
                  <button type="button" aria-expanded={expanded} onClick={() => setOpen(expanded ? null : c.id)} className="flex min-w-0 flex-1 items-center gap-2 text-left">
                    {text}
                    <ChevronDown className={clsx("size-4 shrink-0 text-subtle transition", expanded && "rotate-180")} />
                  </button>
                ) : (
                  text
                )}
                <div className="-mr-3 flex shrink-0 items-center gap-1">
                  <IconButton icon={Phone} label={`回拨 ${c.name || c.number}`} accent onClick={() => navigate(`/calls?to=${encodeURIComponent(c.number)}&d=${encodeURIComponent(c.deviceId)}`)} />
                  <MoreMenu
                    items={[
                      { icon: MessageSquare, label: "发短信", run: () => navigate(`/messages?d=${encodeURIComponent(c.deviceId)}&peer=${encodeURIComponent(c.peer)}`) },
                      { icon: Check, label: "不用回了", run: () => done(c) },
                    ]}
                  />
                </div>
              </div>
              {expanded && <AssistantNote name={c.name} summary={c.summary} transcript={c.transcript} endedAt={c.endedAt} recording={c.hasRecording ? c.id : undefined} brief={false} className="pt-1" />}
            </li>
          );
        })}
      </ul>
    </Card>
  );
  return titled ? <Section title="待回电">{list}</Section> : list;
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
        <div className="grid gap-x-10 gap-y-5 px-4 pt-4 pb-5 sm:grid-cols-2">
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
              { label: "其他", value: Math.max(0, t.sms - t.codes - t.spam), className: "bg-accent-fill", rest: true },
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
  const quiet = sum.calls + sum.sms === 0;
  const at = hover !== null ? data[hover] : undefined;
  // The last 24 hours are not the day counted above: a total here would only
  // look like another answer to the same question.
  const shown = at ?? (hourly ? undefined : sum);
  const bar = "w-1/2 max-w-2.5 rounded-t-[3px]";
  return (
    <div className="border-t border-line px-4 pt-3 pb-3">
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
            { value: "hours", label: "最近 24 小时" },
            { value: "days", label: "最近 7 天" },
          ]}
        />
        {/* A row of its own on a phone, so naming a bar does not push the chart down. */}
        {!quiet && (
          <div className="flex items-center gap-x-4 max-sm:w-full sm:ml-auto">
            <span className="tabular-nums max-sm:order-last max-sm:ml-auto">{at && (hourly ? `${bucketLabel(at, true)} 起一小时` : bucketLabel(at, false))}</span>
            <span className="flex items-center gap-1.5">
              <span className="size-2 rounded-[2px] bg-ok-fill" />
              来电 {shown && <b className="font-medium text-fg tabular-nums">{shown.calls}</b>}
            </span>
            <span className="flex items-center gap-1.5">
              <span className="size-2 rounded-[2px] bg-accent-fill" />
              短信 {shown && <b className="font-medium text-fg tabular-nums">{shown.sms}</b>}
            </span>
          </div>
        )}
      </div>
      {quiet ? (
        <p className="pb-1 text-[13px] text-subtle">这段时间没有来电和短信</p>
      ) : (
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
              <span key={b.start} className={clsx("flex min-w-0 flex-1", hourly && i === data.length - 1 ? "justify-end sm:justify-center" : "justify-center")}>
                <span className="whitespace-nowrap">{i === data.length - 1 ? (hourly ? "现在" : "今天") : !hourly || (i % 6 === 0 && i < data.length - 3) ? bucketLabel(b, hourly) : ""}</span>
              </span>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

// ---------------- SIM cards ----------------

// signalAdvice says what a bad signal leads to and what helps, or returns "".
function signalAdvice(bars: number, sinr: number | null): string {
  if (bars <= 1) return "信号很弱，可能漏掉来电和短信。把天线挪到窗边试试。";
  if (sinr !== null && sinr < 0) return "信号受干扰，通话可能断断续续。把天线换个位置试试。";
  return "";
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
  const service = inService(d);
  const cell = d.modem.cell;
  const weak = service ? signalAdvice(sig.bars, cell?.valid ? cell.sinr : null) : "";
  const number = phoneNumber(d.identity.number);
  return (
    <button type="button" onClick={onClick} className={clsx("sim block w-full px-4 pt-3.5 pb-3 text-left outline-none [--cut:1.625rem] [--edge:1.5px] hover:bg-panel-2 focus-visible:bg-panel-2", line, !d.enabled && "opacity-60")}>
      <div className="flex items-center gap-2 pr-6">
        {d.id ? <CardDot id={d.id} /> : <Loader2 className="size-4 animate-spin text-muted" />}
        <span className="min-w-0 truncate text-[15px] font-semibold">{d.name}</span>
        <HealthText d={d} />
      </div>
      {number && <p className="mt-3 text-xl font-medium tracking-tight tabular-nums">{number}</p>}
      {/* Without service the word next to the name says why. */}
      {(service || !live) && (
        <p className={clsx("flex items-center gap-2 text-[13px] text-muted", number ? "mt-1" : "mt-3")}>
          <span className="truncate">{service ? operatorName(d.modem.operator) : d.lastSeen ? `最后在线 ${ago(d.lastSeen)}` : d.endpoint}</span>
          {service && (
            <>
              <span className="ml-auto">{generation(d.modem.accessTech)}</span>
              <SignalBars bars={sig.bars} tone={sig.tone} label={`信号${sig.label}`} className="h-3" />
            </>
          )}
        </p>
      )}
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

// ---------------- System log ----------------

function SystemLog() {
  const { data } = useQuery({ queryKey: ["events", "feed"], queryFn: () => api.get<LogEvent[]>("/api/events?limit=40") });
  const shown = (data ?? []).filter((e) => e.level !== "info" || !(routine.test(e.text) || technical.test(e.text))).slice(0, 6);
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
                <SenderAvatar c={c} />
                <div className="min-w-0 flex-1 border-line py-2.5 pr-4 group-not-last:border-b">
                  <div className="flex items-center gap-2">
                    <span className={clsx("truncate text-[15px]", c.unread ? "font-semibold" : "font-medium")}>{displayPeer(c)}</span>
                    {c.last.direction === "in" && <CategoryMark name={c.last.category} />}
                    <CardName id={c.deviceId} className="ml-auto" />
                    <span className="shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.lastAt)}</span>
                  </div>
                  <div className="flex items-center gap-2">
                    <p className="min-w-0 flex-1 truncate text-sm text-muted">
                      {c.last.direction === "out" && "你："}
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
// a row opens to the full note. Callbacks already has those waiting for a call
// back.
function AssistantNotes({ waiting }: { waiting: Callback[] }) {
  const [open, setOpen] = useState<number | null>(null);
  const { data } = useQuery({ queryKey: ["calls", "dashboard"], queryFn: () => api.get<Page<CallRecord>>("/api/calls?page=1&pageSize=30") });
  // Only notes from the last three days; older ones live on the 通话 page.
  const since = Date.now() - 3 * 86400_000;
  const notes = (data?.items ?? []).filter((c) => c.handledBy === "assistant" && new Date(c.startedAt).getTime() > since && !waiting.some((w) => w.id === c.id)).slice(0, 5);
  if (notes.length === 0) return null;
  return (
    <Section title="AI 接的电话" action={<More to="/calls?kind=assistant" />}>
      <ul className="divide-y divide-line border-y border-line">
        {notes.map((c) => {
          const s = c.summary;
          const more = !!c.transcript?.length || c.hasRecording || !!s?.error || !!callBackText(s?.callback) || (!!s?.caller && s.caller !== "未说明" && s.caller !== c.name);
          const expanded = more && open === c.id;
          return (
            <li key={c.id}>
              <button type="button" disabled={!more} aria-expanded={more ? expanded : undefined} onClick={() => setOpen(expanded ? null : c.id)} className="group flex w-full items-start gap-2 py-2.5 text-left">
                <span className="min-w-0 flex-1">
                  <span className="flex items-baseline gap-2">
                    <span className={clsx("truncate text-sm font-medium tabular-nums", more && "group-hover:text-accent")}>{c.name || phoneNumber(c.number) || "未知号码"}</span>
                    {s?.urgency === "高" && <Badge tone="bad">急</Badge>}
                    {spamCall.test(s?.category ?? "") && <Badge>{s!.category}</Badge>}
                    <span className="shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.startedAt)}</span>
                  </span>
                  <span className="line-clamp-2 text-[13px] text-muted">{s?.brief || s?.purpose || noteState(c.endedAt)}</span>
                </span>
                {more && <ChevronDown className={clsx("mt-0.5 -mr-1 size-4 shrink-0 text-subtle transition", expanded && "rotate-180")} />}
              </button>
              {expanded && <AssistantNote name={c.name} summary={c.summary} transcript={c.transcript} endedAt={c.endedAt} recording={c.hasRecording ? c.id : undefined} brief={false} className="pb-3" />}
            </li>
          );
        })}
      </ul>
    </Section>
  );
}
