import clsx from "clsx";
import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Bot, Grid3x3, Hand, Headphones, Loader2, Mic, MicOff, Pause, Phone, PhoneIncoming, PhoneOff, Play, Repeat2, Volume2 } from "lucide-react";
import { api, ApiError, type AssistantLive, type DeviceStatus, type LiveCall } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { callAudio, pageStream, useCallAudio } from "../lib/callAudio";
import { useAudioFollowsCall } from "../lib/useAudioFollowsCall";
import { useLasting } from "../lib/useLasting";
import { startRingtone, stopRingtone } from "../lib/ringtone";
import { knownDevices } from "../lib/devices";
import { soundLabel } from "../lib/format";
import { greetingStatus, queueAlert, queueProgress, queueRequest, redialProgress } from "../lib/outbound";
import { Button, IconButton, PeerAvatar, useToast } from "./ui";
import { usePrefs } from "../lib/prefs";
import { QueueGreeting, QueueOpening } from "./QueueHandoff";
import { Popover } from "./Popover";

const stateLabel: Record<LiveCall["state"], string> = {
  dialing: "正在呼叫…",
  alerting: "对方响铃中…",
  active: "通话中",
  held: "已保持",
  incoming: "来电",
  waiting: "来电等待",
  answering: "正在接听",
};

type CallActionName = "answer" | "hangup" | "dial" | "redial" | "queue" | "dtmf" | "hold" | "assistant" | "assistant/skip" | "takeover";

export async function callAction(deviceId: string, action: CallActionName, body: unknown = {}, call?: LiveCall, state = "owned", operation = "") {
  // A lost or delayed End request must not let the gateway keep trying.
  // Closing this dial's socket also withdraws permission for the next leg.
  if (action === "hangup" && (operation || (call && redialProgress(call)))) {
    callAudio.stopRedial(operation || call?.operation, call?.generation);
  }
  return api.post(callPath(deviceId, action, call, state, operation), body);
}

function callPath(deviceId: string, action: CallActionName | "queue/replay", call?: LiveCall, state = "owned", operation = "") {
  const query = new URLSearchParams({ generation: call?.generation ?? "", state, stream: pageStream });
  if (operation) query.set("operation", operation);
  return `/api/devices/${encodeURIComponent(deviceId)}/call/${action}?${query}`;
}

function useTicker(on: boolean) {
  const [, setNow] = useState(0);
  useEffect(() => {
    if (!on) return;
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, [on]);
}

function duration(from: string | null): string {
  if (!from) return "00:00";
  const s = Math.max(0, Math.floor((Date.now() - new Date(from).getTime()) / 1000));
  const mm = String(Math.floor(s / 60)).padStart(2, "0");
  const ss = String(s % 60).padStart(2, "0");
  return s >= 3600 ? `${Math.floor(s / 3600)}:${mm.slice(-2)}:${ss}` : `${mm}:${ss}`;
}

// CallCenter shows the incoming-call dialog and the in-call bar on every page.
export function CallCenter({ liveUpdates }: { liveUpdates: boolean }) {
  const { data: status, refetch, isError: statusUnavailable } = useStatus();
  const devices = knownDevices(status);
  const live = devices.flatMap((d) => d.calls.map((c) => ({ d, c })));
  const ringing = live.find(({ c }) => c.state === "incoming" || c.state === "waiting");
  const active =
    live.find(({ d, c }) => c.state !== "incoming" && c.state !== "waiting" && c.state !== "held" && !d.assistant?.active) ??
    live.find(({ c }) => c.state !== "incoming" && c.state !== "waiting" && c.state !== "held");
  const held = live.find(({ c }) => c.state === "held");
  const current = active ?? held;
  const audio = useCallAudio();

  const ownQueue = active?.c.state === "active" && active.d.id === audio.deviceId && active.c.generation === audio.generation &&
    (audio.phase === "live" || audio.queueBlocked) ? active.c.queue : undefined;
  const alert = queueAlert(ownQueue);
  const needsRefresh = !!ownQueue || (!!active?.c.redial && !active.c.answeredAt);

  useEffect(() => {
    if (status) callAudio.syncCalls(status.devices.flatMap((d) => d.calls));
  }, [status]);

  // A dropped event stream must not leave a customer agent waiting for
  // the ordinary 30-second status poll.
  useEffect(() => {
    if (liveUpdates || !needsRefresh) return;
    const timer = window.setInterval(() => void refetch({ cancelRefetch: false }), 2000);
    return () => window.clearInterval(timer);
  }, [liveUpdates, needsRefresh, refetch]);

  // Follow an automatically resumed call when audio was already open on another leg.
  useEffect(() => {
    if (active && active.c.state === "active" && audio.phase === "live" && (audio.deviceId !== active.d.id || audio.generation !== active.c.generation)) {
      void callAudio.start(active.d.id, active.c.generation);
    }
  }, [active?.d.id, active?.c.generation, active?.c.state, audio.phase, audio.deviceId, audio.generation]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    // Keep reminding until takeover, call end, or a change of audio owner.
    if (alert) startRingtone(5500);
    else if (ringing && !ringing.c.silent && !current) startRingtone();
    return stopRingtone;
  }, [ringing?.c.generation, ringing?.c.silent, current?.c.generation, alert]); // eslint-disable-line react-hooks/exhaustive-deps

  // Tab title flashes while the call needs attention, even in the background.
  useEffect(() => {
    if (!ringing && !alert) return;
    const label = alert || `📞 来电 ${ringing?.c.name || ringing?.c.number || ""}`;
    const base = document.title;
    let on = false;
    const id = setInterval(() => {
      on = !on;
      document.title = on ? label : base;
    }, 1000);
    return () => {
      clearInterval(id);
      document.title = base;
    };
  }, [ringing?.c.recordId, alert]); // eslint-disable-line react-hooks/exhaustive-deps

  // Audio follows the call: stop when the call that used it is gone or alone on hold.
  useAudioFollowsCall(audio.phase, audio.deviceId, live.some(({ d, c }) => d.id === audio.deviceId && c.state !== "held")); // handoff: see useAudioFollowsCall.ts

  return (
    <>
      {ringing && <IncomingCall d={ringing.d} c={ringing.c} current={current} />}
      {current && <CallBar key={current.c.generation} d={current.d} c={current.c} allowReplay={!statusUnavailable && live.length === 1} held={held && held.c.generation !== current.c.generation ? held : undefined} />}
    </>
  );
}

function IncomingCall({ d, c, current }: { d: DeviceStatus; c: LiveCall; current?: { d: DeviceStatus; c: LiveCall } }) {
  const toast = useToast();
  const qc = useQueryClient();
  const [busy, setBusy] = useState<string | null>(null);
  const due = d.assistant?.answerAt;
  useTicker(!!due);
  // The agent gives up well within this (8 s for the model, 10 s for the
  // modem); past it the call is the owner's, whatever a stale status says.
  const answerAt = due && Date.now() - new Date(due).getTime() < assistantGiveUpMs ? due : undefined;
  const left = answerAt ? Math.max(0, Math.ceil((new Date(answerAt).getTime() - Date.now()) / 1000)) : 0;
  const act = async (action: CallActionName, body: unknown = {}, key: string = action) => {
    setBusy(key);
    try {
      if (action === "answer") {
        // Handle cross-card waiting calls by holding or ending the active card first.
        // Keep an AI assistant call running uninterrupted when answering on another card.
        if (current && current.d.id !== d.id) {
          const wantHold = (body as { hold?: boolean }).hold !== false;
          if (wantHold && current.c.state === "active" && !current.d.assistant?.active) {
            await callAction(current.d.id, "hold", { held: true }, current.c, "owned");
          } else if (!wantHold) {
            await callAction(current.d.id, "hangup", {}, current.c, current.d.assistant?.active ? "assistant" : "owned");
          }
        }
        // Start audio inside the click: browsers require a user gesture.
        void callAudio.start(d.id, c.generation);
      }
      await callAction(d.id, action, body, c, "ringing");
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
      if (action === "answer") callAudio.stop();
    } finally {
      setBusy(null);
    }
  };
  const sameCard = !!current && current.d.id === d.id;
  const crossCardAI = !!current && !sameCard && !!current.d.assistant?.active;
  return (
    <div className="fixed inset-x-0 top-4 z-[65] flex justify-center px-4" role="alertdialog" aria-label="来电">
      <div className="animate-in w-full max-w-sm rounded-3xl bg-panel-solid p-5 shadow-2xl ring-1 ring-ok/40">
        <div className="flex items-center gap-4">
          <div className="relative flex size-14 shrink-0 items-center justify-center rounded-2xl bg-ok/15 text-ok">
            <span className="absolute inset-0 animate-ping rounded-2xl bg-ok/20" />
            {c.avatar ? <PeerAvatar src={c.avatar} size="xl" className="relative" /> : <PhoneIncoming className="relative size-7" />}
          </div>
          <div className="min-w-0">
            <p className="text-xs text-muted">{current ? "新来电" : "来电"} · {d.name}</p>
            <p className="truncate text-xl font-semibold tracking-tight tabular-nums">{c.name || c.number || "未知号码"}</p>
            {c.name && <p className="truncate text-sm text-muted tabular-nums">{c.number}</p>}
            {crossCardAI && <p className="mt-0.5 text-[11px] text-subtle">另一张卡的 AI 代接将继续通话</p>}
          </div>
        </div>
        {current ? (
          <div className="mt-5 grid grid-cols-3 gap-2">
            <Button variant="hangup" size="sm" icon={PhoneOff} loading={busy === "hangup"} onClick={() => act("hangup")}>
              拒接
            </Button>
            <Button variant="success" size="sm" icon={Phone} loading={busy === "answer-hold"} onClick={() => act("answer", { hold: true }, "answer-hold")}>
              {crossCardAI ? "直接接听" : "保持并接听"}
            </Button>
            <Button variant="secondary" size="sm" icon={Phone} loading={busy === "answer-end"} onClick={() => act("answer", { hold: false }, "answer-end")}>
              {crossCardAI ? "结束AI并接听" : "挂断并接听"}
            </Button>
          </div>
        ) : (
          <div className="mt-5 grid grid-cols-2 gap-3">
            <Button variant="hangup" size="lg" icon={PhoneOff} loading={busy === "hangup"} onClick={() => act("hangup")}>
              拒接
            </Button>
            <Button variant="success" size="lg" icon={Phone} loading={busy === "answer"} onClick={() => act("answer")}>
              接听
            </Button>
          </div>
        )}
        {!sameCard && answerAt ? (
          <div className="mt-3 flex items-center justify-between gap-2 rounded-2xl bg-accent/10 px-3 py-2 text-xs text-accent">
            <span className="flex items-center gap-1.5">
              <Bot className="size-4" />
              {left > 0 ? `${left} 秒后 AI 助手接听` : "AI 助手正在接听…"}
            </span>
            <span className="flex gap-1">
              <Button size="sm" variant="ghost" loading={busy === "assistant/skip"} onClick={() => act("assistant/skip")}>
                不用 AI
              </Button>
              <Button size="sm" loading={busy === "assistant"} onClick={() => act("assistant")}>
                现在接
              </Button>
            </span>
          </div>
        ) : !sameCard ? (
          <div className="mt-3 flex items-center justify-between gap-2">
            <p className="text-[11px] text-subtle">接听后用这台电脑的麦克风和扬声器通话，建议戴耳机</p>
            <Button size="sm" variant="ghost" icon={Bot} loading={busy === "assistant"} onClick={() => act("assistant")}>
              交给 AI
            </Button>
          </div>
        ) : null}
      </div>
    </div>
  );
}

const assistantGiveUpMs = 20_000;

const keys = ["1", "2", "3", "4", "5", "6", "7", "8", "9", "*", "0", "#"];

function CallBar({ d, c, held, allowReplay }: { d: DeviceStatus; c: LiveCall; allowReplay: boolean; held?: { d: DeviceStatus; c: LiveCall } }) {
  const toast = useToast();
  const qc = useQueryClient();
  const audio = useCallAudio();
  const [hanging, setHanging] = useState(false);
  const [holding, setHolding] = useState(false);
  const [swapping, setSwapping] = useState(false);
  const [pad, setPad] = useState(false);
  const padAnchor = useRef<HTMLButtonElement>(null);
  useTicker(true);
  const mine = audio.deviceId === d.id && audio.generation === c.generation && audio.phase !== "idle";
  const ai = d.assistant?.active ? d.assistant : null;
  const [taking, setTaking] = useState(false);
  const [queueBusy, setQueueBusy] = useState(false);
  const { speakOnHuman } = usePrefs();
  const queued = !!c.queue || (mine && audio.queueBlocked);
  const canQueue = !ai && !c.incoming && c.state === "active" && mine && audio.phase === "live" && (queued || d.calls.length === 1);
  const alert = queueAlert(c.queue);
  const progress = redialProgress(c);

  const toggleQueue = async () => {
    if (!canQueue || queueBusy) return;
    setPad(false);
    setQueueBusy(true);
    // Mute before sending anything. A lost response is ambiguous, so keep
    // blocking uplink until the owner explicitly takes over.
    if (!queued) callAudio.setQueueBlocked(c.generation, true);
    try {
      await callAction(d.id, "queue", queueRequest(queued, c.queueFeatures, speakOnHuman, c.queueRevision), c);
      if (queued) {
        if (alert) stopRingtone();
        callAudio.setQueueBlocked(c.generation, false);
      }
    } catch (e) {
      if (!queued && e instanceof ApiError && e.status >= 400 && e.status < 500) {
        callAudio.setQueueBlocked(c.generation, false);
      }
      toast.error((e as Error).message);
    } finally {
      // Read the new turn from status before allowing the next toggle.
      await qc.invalidateQueries({ queryKey: ["status"] });
      setQueueBusy(false);
    }
  };

  const toggleHold = async () => {
    setHolding(true);
    try {
      const nextHeld = c.state !== "held";
      if (!nextHeld) void callAudio.start(d.id, c.generation);
      await callAction(d.id, "hold", { held: nextHeld }, c, "owned");
      if (nextHeld && !held) callAudio.stop();
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setHolding(false);
    }
  };

  const swap = async () => {
    if (!held) return;
    setSwapping(true);
    try {
      if (held.d.id !== d.id && c.state === "active") {
        await callAction(d.id, "hold", { held: true }, c, "owned");
      }
      await callAction(held.d.id, "hold", { held: false }, held.c, "owned");
      void callAudio.start(held.d.id, held.c.generation);
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSwapping(false);
    }
  };

  const hangupHeld = async () => {
    if (!held) return;
    try {
      await callAction(held.d.id, "hangup", {}, held.c, "owned");
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const takeOver = async () => {
    setTaking(true);
    // Audio starts inside the click so the browser lets it play.
    try {
      if (!mine) await callAudio.start(d.id, c.generation, true);
      await callAction(d.id, "takeover", {}, c, "assistant");
      callAudio.takeMicrophone();
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setTaking(false);
    }
  };

  const hangup = async () => {
    setHanging(true);
    try {
      await callAction(d.id, "hangup", {}, c, ai ? "assistant" : "owned");
      qc.invalidateQueries({ queryKey: ["status"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setHanging(false);
      if (!progress) callAudio.stop();
    }
  };
  const dtmf = async (key: string) => {
    try {
      await callAction(d.id, "dtmf", { key }, c);
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  function audioNote() {
    if (queued && mine && audio.phase === "live") return "麦克风已静音";
    if (ai) return mine ? "正在旁听，对方听不到你" : "可以旁听或接过通话";
    if (!mine) return "声音未接到这个页面";
    if (audio.phase === "connecting") return "正在连接声音…";
    if (audio.phase === "error") return audio.error;
    if (d.audio.error) return d.audio.error;
    if (!d.audio.active) return "等待模组的声音…";
    if (!audio.rx) return "已连接，还没有收到对方的声音";
    if (!audio.micOk) return audio.error;
    return audio.muted ? "已静音" : "声音已连接";
  }

  // handoff: the owner's voice is not reaching the call; a microphone takes a moment to open
  const unheard = useLasting(mine && !ai && (audio.phase === "error" || (!queued && audio.phase === "live" && !audio.micOk)), 2000);

  return (
    <div className="fixed inset-x-0 bottom-20 z-[60] flex max-h-[calc(100dvh-6rem)] flex-col items-center gap-2 overflow-y-auto px-4 py-1 lg:bottom-6">
      {held && (
        <div className="animate-in flex w-full max-w-xl shrink-0 items-center gap-3 rounded-2xl bg-panel-solid px-4 py-2 shadow-lg ring-1 ring-line">
          <Pause className="size-4 shrink-0 text-warn" />
          <p className="min-w-0 flex-1 truncate text-xs font-medium tabular-nums">
            已保持 · {held.c.name || held.c.number || "未知号码"}
            <span className="font-normal text-muted"> · {held.d.name}</span>
          </p>
          <Button size="sm" variant="ghost" icon={Repeat2} loading={swapping} onClick={swap}>
            {swapping ? "切换中…" : "切换"}
          </Button>
          <Button size="sm" variant="hangup" icon={PhoneOff} onClick={hangupHeld}>
            挂断
          </Button>
        </div>
      )}
      <div className="animate-in flex w-full max-w-xl shrink-0 flex-wrap items-center gap-3 rounded-3xl bg-panel-solid px-4 py-3 shadow-2xl ring-1 ring-accent/40">
        {ai && <AssistantTranscript ai={ai} />}
        <div className={clsx("flex size-10 shrink-0 items-center justify-center rounded-2xl", ai ? "bg-accent/15 text-accent" : "bg-ok/15 text-ok")}>
          {ai ? <Bot className="size-5" /> : c.state === "active" ? <Volume2 className="size-5" /> : <Loader2 className="size-5 animate-spin" />}
        </div>
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-semibold tabular-nums">
            {c.name || c.number || "未知号码"} <span className="font-normal text-muted">· {d.name}</span>
          </p>
          <p className="truncate text-xs text-muted">
            {ai && <span className="font-medium text-accent">{assistantPhase[ai.phase] || "AI 接听中"} · </span>}
            <span className={clsx("font-medium tabular-nums", c.state === "active" && !swapping ? "text-ok" : "text-fg")}>{swapping ? "切换中…" : c.state === "active" ? duration(c.answeredAt) : stateLabel[c.state]}</span>
            {soundLabel(c) && (
              <span className="text-subtle" title="对方声音的编码和采样率">
                {" · "}
                {soundLabel(c)}
              </span>
            )}
            <span className="text-subtle"> · {audioNote()}</span>
          </p>
          {unheard && (
            <p role="alert" className="text-xs font-medium text-bad">
              对方听不到你：
              {audio.phase === "error"
                ? "通话声音没接上，请点「接入声音」重连"
                : "网页没接上麦克风，请在浏览器地址栏旁允许麦克风，或在“电话”页换一个麦克风"}
            </p>
          )}
          {mine && audio.micSilent && !queued && (
            <p className="truncate text-[11px] font-medium text-warn" title="macOS：系统设置 → 隐私与安全性 → 麦克风，打开浏览器；系统设置 → 声音 → 输入，确认选对麦克风">
              没有检测到麦克风声音：请检查系统的麦克风权限和输入设备，或在“电话”页换一个麦克风
            </p>
          )}
          {d.audio.active && (
            <p className={clsx("truncate font-mono text-[10px]", d.audio.rxPerSecond < 1.6 * d.audio.rate || d.audio.maxGapMs > 200 ? "text-warn" : "text-subtle")} title={`下行字节数（正常约 ${2 * d.audio.rate}/秒）、最长中断、网页麦克风帧数 / 程序补的静音帧数`}>
              下行 {d.audio.rxPerSecond} B/s · 最长中断 {d.audio.maxGapMs} ms · 麦克风 {d.audio.micFrames} / 静音 {d.audio.fillFrames} · 已收 {audio.rx} 帧
            </p>
          )}
          {mine && audio.micInfo && (
            <p className="truncate font-mono text-[10px] text-subtle" title="正在使用的麦克风和采样率">
              {audio.micInfo}
            </p>
          )}
        </div>
        {mine && audio.phase === "live" && audio.micOk && !queued && (
          <div className="hidden h-6 w-1.5 flex-col justify-end overflow-hidden rounded-full bg-line-strong sm:flex" title="麦克风音量">
            <div className="w-full rounded-full bg-ok transition-all" style={{ height: `${Math.round(audio.level * 100)}%` }} />
          </div>
        )}
        <div className="flex flex-wrap items-center justify-end gap-1 max-sm:w-full">
          {(!mine || audio.phase === "error") && !(hanging && progress) && (
            <Button size="sm" icon={Headphones} onClick={() => callAudio.start(d.id, c.generation, !!ai)}>
              {ai ? "旁听" : "接入声音"}
            </Button>
          )}
          {ai && (
            <Button size="sm" variant="success" icon={Hand} loading={taking} onClick={takeOver}>
              我来接
            </Button>
          )}
          {!ai && mine && audio.micOk && !queued && <IconButton icon={audio.muted ? MicOff : Mic} label={audio.muted ? "取消静音" : "静音"} onClick={() => callAudio.setMuted(!audio.muted)} className={clsx(audio.muted && "bg-warn/15 text-warn")} />}
          {!ai && (c.state === "active" || c.state === "held") && (
            <Button size="sm" variant={c.state === "held" ? "success" : "ghost"} icon={c.state === "held" ? Play : Pause} loading={holding} onClick={toggleHold}>
              {c.state === "held" ? "继续" : "保持"}
            </Button>
          )}
          {c.state === "active" && !queued && <IconButton ref={padAnchor} icon={Grid3x3} label="拨号盘" onClick={() => setPad(!pad)} />}
          <Button variant="hangup" size="sm" icon={PhoneOff} loading={hanging} onClick={hangup}>
            {progress ? "停止重拨" : "挂断"}
          </Button>
        </div>
        {progress && (
          <p className="flex w-full items-center gap-2 text-xs font-medium text-accent tabular-nums">
            <Repeat2 className="size-4" />{progress}
          </p>
        )}
        {canQueue && (
          <section aria-label="AI 排队" className={clsx("w-full space-y-2 rounded-2xl px-3 py-2", alert ? "bg-warn/15 ring-1 ring-warn/50" : "bg-accent/10")}>
            {!queued && c.queueFeatures && <QueueGreeting />}
            <div className="flex items-center justify-between gap-2">
              <div className="min-w-0 text-xs leading-relaxed" role={alert ? "alert" : "status"}>
                {queued ? (
                  <>
                    <p className={clsx("font-semibold", alert ? "text-warn" : "text-accent")}>
                      {alert || (c.queue ? queueProgress(c.queue) : queueBusy ? "正在更新排队状态…" : "未能确认排队状态，请接手")}
                    </p>
                    <p className="text-muted">
                      {alert ? "已恢复对方声音。" : c.queue?.state === "waiting" ? "已静音排队声，请保持本页打开。" : ""}
                      {audio.muted ? "接手后麦克风仍静音。" : audio.micOk ? "接手后可说话和按键。" : "麦克风未连接。"}
                    </p>
                    {greetingStatus(c.queue) && <p className="text-fg">{greetingStatus(c.queue)}</p>}
                  </>
                ) : (
                  <p className="text-muted">
                    百炼实时识别对方语音，可能收费。仅按明确提示继续排队。请保持本页打开。
                    {!c.queueFeatures && speakOnHuman && "当前网关不支持请客服稍等。"}
                  </p>
                )}
              </div>
              <Button variant={queued ? "success" : "primary"} icon={queued ? Hand : Bot} size="sm" className="shrink-0" loading={queueBusy} disabled={holding || swapping || hanging} onClick={toggleQueue}>
                {queued ? "接手" : "AI 帮我等"}
              </Button>
            </div>
            {allowReplay && alert && c.queueFeatures && c.queue?.canReplay && audio.queueBlocked && !queueBusy && !holding && !swapping && !hanging && (
              <QueueOpening path={callPath(d.id, "queue/replay", c)} generation={c.generation} />
            )}
          </section>
        )}
      </div>
      <Popover anchor={padAnchor} open={pad && !queued && c.state === "active"} onClose={() => setPad(false)} width={220} align="end">
        <div className="grid grid-cols-3 gap-2 p-1">
          {keys.map((k) => (
            <button key={k} type="button" onClick={() => dtmf(k)} className="h-11 rounded-xl bg-panel-2 text-lg font-semibold ring-1 ring-line transition hover:bg-accent/10 active:scale-95">
              {k}
            </button>
          ))}
        </div>
      </Popover>
    </div>
  );
}

const assistantPhase: Record<AssistantLive["phase"], string> = {
  "": "",
  connecting: "AI 助手连接中",
  talking: "AI 助手通话中",
  ending: "AI 助手正在道别",
};

// AssistantTranscript shows the live conversation above the call bar.
function AssistantTranscript({ ai }: { ai: AssistantLive }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    box.current?.scrollTo({ top: box.current.scrollHeight });
  }, [ai.lines.length, ai.lines[ai.lines.length - 1]?.text]);
  return (
    <div className="w-full">
      {ai.error && <p className="mb-2 rounded-xl bg-bad/10 px-3 py-1.5 text-xs text-bad">{ai.error}</p>}
      <div ref={box} className="max-h-44 space-y-1.5 overflow-y-auto rounded-2xl bg-panel-2 p-3 text-sm ring-1 ring-line">
        {ai.lines.length === 0 ? (
          <p className="text-xs text-subtle">{ai.phase === "connecting" ? "正在连接 AI 模型…" : "等待对方说话…"}</p>
        ) : (
          ai.lines.map((l, i) => (
            <p key={i} className={clsx("leading-relaxed", !l.final && "opacity-60")}>
              <span className={clsx("mr-1.5 text-xs font-semibold", l.role === "caller" ? "text-ok" : "text-accent")}>{l.role === "caller" ? "对方" : "AI"}</span>
              {l.text}
            </p>
          ))
        )}
      </div>
    </div>
  );
}
