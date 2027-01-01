import clsx from "clsx";
import { useEffect, useLayoutEffect, useRef, useState, type UIEvent } from "react";
import { useLocation } from "react-router-dom";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Bot, Grip, Hand, Headphones, Loader2, Mic, MicOff, Pause, Phone, PhoneOff, Play, Repeat2 } from "lucide-react";
import { api, type AssistantLive, type DeviceStatus, type LiveCall } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { assistantQuery } from "../lib/queries";
import { callAudio, micTrouble, pageStream, useCallAudio, type MicProblem } from "../lib/callAudio";
import { cardTaken, hasSound, heldLegs, inTheWay, isMine, leave, makeWay, phoneTalks, refused, shouldFollow, shownLeg, takeableLegs, withAI } from "../lib/callFocus";
import { useAudioFollowsCall } from "../lib/useAudioFollowsCall";
import { useLasting } from "../lib/useLasting";
import { startRingtone, stopRingtone } from "../lib/ringtone";
import { knownDevices } from "../lib/devices";
import { phoneNumber, soundLabel } from "../lib/format";
import { pageTitle } from "../lib/pageTitle";
import { reception } from "../lib/callQuality";
import { greetingStatus, queueAlert, queueProgress, queueRequest, redialProgress } from "../lib/outbound";
import { Button, IconButton, NameAvatar, PeerAvatar, useToast } from "./ui";
import { usePrefs } from "../lib/prefs";
import { QueueGreeting, QueueOpening } from "./QueueHandoff";
import { Popover } from "./Popover";
import { SignalBars } from "./Visuals";
import { CardName } from "./DeviceIdentity";
import { TonePad } from "./Keypad";
import { MicSwitch } from "./MicCheck";
import { Transcript } from "./Transcript";

const stateLabel: Record<LiveCall["state"], string> = {
  dialing: "正在呼叫…",
  alerting: "对方响铃中…",
  active: "通话中",
  held: "已保持",
  incoming: "来电",
  waiting: "来电等待",
  answering: "正在接听",
};

type CallActionName = "answer" | "decline" | "hangup" | "dial" | "redial" | "queue" | "dtmf" | "hold" | "assistant" | "assistant/skip" | "takeover";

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

type CallLeg = { d: DeviceStatus; c: LiveCall };
// What a click does to a call. It reports what went wrong itself.
type Act = (work: () => Promise<unknown>) => Promise<void>;

// holdFor puts a call on hold while another one is connected, see makeWay.
function holdFor({ d, c }: CallLeg, connect: () => Promise<unknown>, failed: (e: Error) => void) {
  const hold = async (held: boolean) => {
    await callAction(d.id, "hold", { held }, c);
    if (held) callAudio.stop();
    else void callAudio.start(d.id, c.generation);
  };
  return makeWay(hold, connect, failed);
}

// takeOver makes the assistant's call this page's.
async function takeOver({ d, c }: CallLeg, listening: boolean) {
  callAudio.prepare();
  if (!listening) await callAudio.start(d.id, c.generation, true);
  callAudio.keep(c.generation);
  try {
    await callAction(d.id, "takeover", {}, c, "assistant");
  } catch (e) {
    if (refused(e)) callAudio.forget(c.generation);
    throw e;
  }
  callAudio.takeMicrophone();
}

// What decides whether the AI takes a call that is declined, as the gateway
// does. It is read ahead, to be there when a call rings, and then read again.
const callRules = { queryKey: ["call-rules"], queryFn: () => api.get<{ decline: string }>("/api/settings/calls") };
const cardAssistant = (id: string) => ({ queryKey: ["card-assistant", id], queryFn: () => api.get<{ enabled: boolean }>(`/api/devices/${encodeURIComponent(id)}/assistant`) });

// CallCenter shows the incoming-call dialog and the in-call bar on every page.
export function CallCenter({ liveUpdates }: { liveUpdates: boolean }) {
  const { data: status, refetch, isError: statusUnavailable } = useStatus();
  const { pathname } = useLocation();
  const toast = useToast();
  const qc = useQueryClient();
  const devices = knownDevices(status);
  useQuery(callRules);
  useQuery(assistantQuery);
  useQueries({ queries: devices.map((d) => cardAssistant(d.id)) });
  const live = devices.flatMap((d) => d.calls.map((c) => ({ d, c })));
  const ringing = live.find(({ c }) => c.state === "incoming" || c.state === "waiting");
  const audio = useCallAudio();
  const current = shownLeg(live, audio);
  const rival = ringing && [current, ...live].find((leg) => leg && leg.c.generation !== ringing.c.generation && inTheWay(ringing, leg, audio));

  const ownQueue = current?.c.state === "active" && current.d.id === audio.deviceId && current.c.generation === audio.generation &&
    (audio.phase === "live" || audio.queueBlocked) ? current.c.queue : undefined;
  const alert = queueAlert(ownQueue);
  const needsRefresh = !!ownQueue || (!!current?.c.redial && !current.c.answeredAt);

  // From the click until the status was read after it.
  const [acting, setActing] = useState(0);
  const act: Act = async (work) => {
    setActing((n) => n + 1);
    try {
      await work();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      callAudio.release();
      void qc.invalidateQueries({ queryKey: ["status"] }).then(() => setActing((n) => n - 1));
    }
  };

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

  const follow = shouldFollow(live, current, audio, acting > 0);
  useEffect(() => {
    if (follow && current) void callAudio.start(current.d.id, current.c.generation);
  }, [follow, current?.d.id, current?.c.generation]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    // Keep reminding until takeover, call end, or a change of audio owner.
    if (alert) startRingtone(5500);
    else if (ringing && !ringing.c.silent && !current) startRingtone();
    return stopRingtone;
  }, [ringing?.c.generation, ringing?.c.silent, current?.c.generation, alert]); // eslint-disable-line react-hooks/exhaustive-deps

  // Tab title flashes while the call needs attention, even in the background.
  useEffect(() => {
    if (!ringing && !alert) return;
    const label = alert || `来电 ${ringing?.c.name || ringing?.c.number || ""}`;
    const base = pageTitle(pathname);
    let on = false;
    const id = setInterval(() => {
      on = !on;
      document.title = on ? label : base;
    }, 1000);
    return () => {
      clearInterval(id);
      document.title = base;
    };
  }, [ringing?.c.recordId, alert, pathname]); // eslint-disable-line react-hooks/exhaustive-deps

  // Audio follows the call: stop when the call that used it is gone or alone on hold.
  useAudioFollowsCall(audio.phase, audio.deviceId, hasSound(live, audio)); // handoff: see useAudioFollowsCall.ts

  return (
    <>
      {ringing && <IncomingCall d={ringing.d} c={ringing.c} current={rival} act={act} />}
      {current && <CallBar key={current.c.generation} d={current.d} c={current.c} allowReplay={!statusUnavailable && live.length === 1} fresh={liveUpdates && !statusUnavailable} held={heldLegs(live, current)} takeable={takeableLegs(live, current)} act={act} />}
    </>
  );
}

// CallTexts shows the class 0 SMS that came with a call. Anyone can send one,
// so it says who did.
function CallTexts({ c, className }: { c: LiveCall; className?: string }) {
  return c.flash?.map((f, i) => (
    <div key={i} className={clsx("min-w-0 text-sm", className)}>
      <p className="line-clamp-4 whitespace-pre-line break-words" title={f.text}>{f.text}</p>
      <p className="truncate text-[11px] text-subtle">{f.from ? `短信来自 ${f.name || f.from}` : "对方发来的短信"}</p>
    </div>
  ));
}

function IncomingCall({ d, c, current, act }: CallLeg & { current?: CallLeg; act: Act }) {
  const toast = useToast();
  const [busy, setBusy] = useState<string | null>(null);
  const due = d.assistant?.answerAt;
  useTicker(!!due);
  // The agent gives up well within this (8 s for the model, 10 s for the
  // modem); past it the call is the owner's, whatever a stale status says.
  const answerAt = due && Date.now() - new Date(due).getTime() < assistantGiveUpMs ? due : undefined;
  const left = answerAt ? Math.max(0, Math.ceil((new Date(answerAt).getTime() - Date.now()) / 1000)) : 0;
  const sameCard = !!current && current.d.id === d.id;
  const others = d.calls.filter((o) => o.generation !== c.generation);
  const blocked = phoneTalks({ d, c });
  const rules = useQuery(callRules).data;
  const assistant = useQuery(assistantQuery).data;
  const onCard = useQuery(cardAssistant(d.id)).data;
  // With another call on the card, a declined one just ends.
  const declineToAI = !others.length && rules?.decline === "assistant" && !!assistant?.enabled && !assistant.problem && !!onCard?.enabled;
  const run = async (key: string, work: () => Promise<unknown>) => {
    setBusy(key);
    await act(work);
    setBusy(null);
  };
  const send = (action: CallActionName) => run(action, () => callAction(d.id, action, {}, c, "ringing"));
  const answer = (hold = true, key = "answer") =>
    run(key, async () => {
      // Audio starts inside the click: browsers require a user gesture.
      callAudio.prepare();
      const away = current && !sameCard ? current : undefined;
      // Only the call the button is about ends. One on hold on this card stays,
      // and the assistant's there becomes this page's.
      const keep = hold || !!away;
      const claimed = [...(keep ? others.filter((o) => withAI({ d, c: o })) : []), c].map((o) => o.generation);
      const connect = async () => {
        callAudio.keep(...claimed);
        // A card gives its sound to the new call only once that is through.
        if (!others.length) void callAudio.start(d.id, c.generation);
        try {
          await callAction(d.id, "answer", { hold: keep }, c, "ringing");
        } catch (e) {
          if (!others.length) callAudio.stop();
          if (refused(e)) callAudio.forget(...claimed);
          throw e;
        }
        if (others.length) void callAudio.start(d.id, c.generation);
      };
      // A call on another card goes on hold or ends first, but an assistant
      // there may go on talking.
      if (away && !hold) await leave(() => callAction(away.d.id, "hangup", {}, away.c, withAI(away) ? "assistant" : "owned"));
      if (away && hold && away.c.state === "active" && !withAI(away)) await holdFor(away, connect, (e) => toast.error(e.message));
      else await connect();
    });
  const crossCardAI = !!current && !sameCard && withAI(current);
  const holds = !crossCardAI && current?.c.state === "active";
  return (
    <div className="fixed inset-x-0 top-4 z-[65] flex justify-center px-4" role="alertdialog" aria-label="来电">
      <div className="animate-in max-h-[calc(100dvh-2rem)] w-full max-w-sm overflow-y-auto rounded-lg bg-panel p-5 shadow-float ring-1 ring-line">
        <div className="flex items-center gap-4">
          <NameAvatar src={c.avatar} name={c.name} size="xl" />
          <div className="min-w-0">
            <p className="flex items-center gap-1.5 text-[13px] text-muted">
              {current ? "新来电" : "来电"}
              <CardName id={d.id} />
            </p>
            <p className="truncate text-2xl font-semibold tracking-tight tabular-nums">{c.name || phoneNumber(c.number) || "未知号码"}</p>
            {c.name && <p className="truncate text-sm text-muted tabular-nums">{phoneNumber(c.number)}</p>}
            {crossCardAI && !blocked && <p className="mt-0.5 text-xs text-muted">另一张卡上的 AI 会继续说</p>}
            {sameCard && holds && withAI(current) && !blocked && <p className="mt-0.5 text-xs text-muted">保持后 AI 会退出，原来那通转给你</p>}
            {blocked && <p className="mt-0.5 text-xs text-muted">iPhone 正在用这张卡通话，要在 iPhone 上接</p>}
            {c.silent && <p className="mt-0.5 text-xs text-muted">按你的设置，没有响铃</p>}
            {declineToAI && <p className="mt-0.5 text-xs text-muted">拒接后交给 AI</p>}
          </div>
        </div>
        <CallTexts c={c} className="mt-3" />
        {blocked ? (
          <Button variant="hangup" size="lg" className="mt-5 w-full" icon={PhoneOff} loading={busy === "decline"} onClick={() => send("decline")}>
            拒接
          </Button>
        ) : current ? (
          // The same order as in the app, so that nobody hits the wrong one.
          <div className="mt-5 grid gap-2">
            <Button variant="secondary" size="lg" icon={Phone} loading={busy === "answer-end"} onClick={() => answer(false, "answer-end")}>
              挂断并接听
            </Button>
            <Button variant="hangup" size="lg" icon={PhoneOff} loading={busy === "decline"} onClick={() => send("decline")}>
              拒接
            </Button>
            <Button variant="success" size="lg" icon={Phone} loading={busy === "answer-hold"} onClick={() => answer(true, "answer-hold")}>
              {holds ? "保持并接听" : "接听"}
            </Button>
          </div>
        ) : (
          <div className="mt-5 grid grid-cols-2 gap-3">
            <Button variant="hangup" size="lg" icon={PhoneOff} loading={busy === "decline"} onClick={() => send("decline")}>
              拒接
            </Button>
            <Button variant="success" size="lg" icon={Phone} loading={busy === "answer"} onClick={() => answer()}>
              接听
            </Button>
          </div>
        )}
        {!others.length && (answerAt || !declineToAI) && (
          <div className="mt-4 flex items-center justify-between gap-2 border-t border-line pt-2 text-[13px]">
            <span className="text-muted tabular-nums">{answerAt ? (left > 0 ? `${left} 秒后 AI 接` : "AI 正在接…") : ""}</span>
            <span className="-mr-3 flex">
              {answerAt && (
                <Button size="sm" variant="ghost" loading={busy === "assistant/skip"} onClick={() => send("assistant/skip")}>
                  这次不用 AI
                </Button>
              )}
              {!declineToAI && (
                <Button size="sm" variant="ghost" loading={busy === "assistant"} onClick={() => send("assistant")}>
                  {answerAt ? "让 AI 现在接" : "让 AI 接"}
                </Button>
              )}
            </span>
          </div>
        )}
      </div>
    </div>
  );
}

const assistantGiveUpMs = 20_000;

function CallBar({ d, c, held, takeable, allowReplay, fresh, act }: CallLeg & { held: CallLeg[]; takeable: CallLeg[]; allowReplay: boolean; fresh: boolean; act: Act }) {
  const toast = useToast();
  const qc = useQueryClient();
  const audio = useCallAudio();
  const [hanging, setHanging] = useState(false);
  const [holding, setHolding] = useState(false);
  const [swapping, setSwapping] = useState(""); // to this call
  const [pad, setPad] = useState(false);
  const padAnchor = useRef<HTMLButtonElement>(null);
  const [offer, setOffer] = useState(false); // to let the AI wait in the queue
  const offerAnchor = useRef<HTMLSpanElement>(null);
  useTicker(true);
  const mine = audio.deviceId === d.id && audio.generation === c.generation && audio.phase !== "idle";
  const ai = withAI({ d, c }) ? d.assistant : null;
  const taken = cardTaken({ d, c });
  const [taking, setTaking] = useState(false);
  const [queueBusy, setQueueBusy] = useState<"" | "start" | "stop">("");
  const { speakOnHuman, pro } = usePrefs();
  const queued = !!c.queue || (mine && audio.queueBlocked);
  const canQueue = !ai && !c.incoming && c.state === "active" && mine && audio.phase === "live" && (queued || d.calls.length === 1);
  const alert = queueAlert(c.queue);
  const progress = redialProgress(c);

  const toggleQueue = async () => {
    if (!canQueue || queueBusy) return;
    setPad(false);
    setOffer(false);
    setQueueBusy(queued ? "stop" : "start");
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
      if (!queued && refused(e)) {
        callAudio.setQueueBlocked(c.generation, false);
      }
      toast.error((e as Error).message);
    } finally {
      // Read the new turn from status before allowing the next toggle.
      await qc.invalidateQueries({ queryKey: ["status"] });
      setQueueBusy("");
    }
  };

  const toggleHold = async () => {
    const nextHeld = c.state !== "held";
    setHolding(true);
    await act(async () => {
      if (!nextHeld) callAudio.prepare();
      await callAction(d.id, "hold", { held: nextHeld }, c);
      if (nextHeld) callAudio.stop();
      else void callAudio.start(d.id, c.generation);
    });
    setHolding(false);
  };

  const swap = async (to: CallLeg) => {
    setSwapping(to.c.generation);
    await act(async () => {
      callAudio.prepare();
      const resume = async () => {
        await callAction(to.d.id, "hold", { held: false }, to.c);
        void callAudio.start(to.d.id, to.c.generation);
      };
      // On the same card the line holds this one for the other by itself.
      if (to.d.id !== d.id && c.state === "active") await holdFor({ d, c }, resume, (e) => toast.error(e.message));
      else await resume();
    });
    setSwapping("");
  };

  const take = async (leg: CallLeg, listening: boolean) => {
    setTaking(true);
    await act(() => takeOver(leg, listening));
    setTaking(false);
  };

  const hangup = async () => {
    setHanging(true);
    await act(async () => {
      try {
        await callAction(d.id, "hangup", {}, c, ai ? "assistant" : "owned");
      } finally {
        // The line resumes a call on hold by itself, and the sound follows it.
        if (!progress) callAudio.stop();
      }
    });
    setHanging(false);
  };
  const dtmf = async (key: string) => {
    try {
      await callAction(d.id, "dtmf", { key }, c);
      return true;
    } catch (e) {
      toast.error((e as Error).message);
      return false;
    }
  };

  // handoff: the owner's voice is not reaching the call; a microphone takes a moment to open
  const unheard = useLasting(mine && !ai && (audio.phase === "error" || (!queued && audio.phase === "live" && !audio.micOk)), 2000);

  function audioNote() {
    if (unheard) return ""; // it has a line of its own
    if (c.onPhone) return "在 iPhone 上";
    if (c.state === "held") return taken ? "这张卡上还有别的通话，结束后再继续" : "声音已暂停";
    if (queued && mine && audio.phase === "live") return "麦克风已静音";
    if (!mine) return ai ? "" : "声音不在这个网页";
    if (audio.phase === "connecting") return "正在连接声音…";
    if (audio.phase === "error") return audio.error;
    if (ai) return "正在旁听，对方听不到你";
    if (d.audio.error) return d.audio.error;
    if (!d.audio.active) return "正在连接声音…";
    if (!audio.rx) return "还没听到对方的声音";
    if (!audio.micOk) return audio.micProblem === "asking" ? "正在打开麦克风…" : "";
    return audio.muted ? "已静音" : ""; // the sound is there: nothing to say
  }

  const note = audioNote();
  // Nothing is said of the way while its sound is cut off, nor from an old status.
  const signal =
    c.state === "active" && !swapping && (!mine || audio.phase === "live")
      ? reception(fresh ? c.quality : undefined, mine ? callAudio.arrival() : undefined, mine ? "你这边" : c.onPhone ? "手机" : "接听的一方")
      : null;
  const signalTone = signal?.bars === 4 ? "ok" : signal?.bars === 2 ? "warn" : "bad";

  // The page and the toasts keep clear of the bar by its height.
  const bar = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const root = document.documentElement.style;
    const watch = new ResizeObserver(() => root.setProperty("--call-bar", `${bar.current?.offsetHeight ?? 0}px`));
    watch.observe(bar.current!);
    return () => {
      watch.disconnect();
      root.setProperty("--call-bar", "0px");
    };
  }, []);

  return (
    <div ref={bar} className="fixed inset-x-0 bottom-20 z-[60] flex max-h-[calc(100dvh-6rem)] flex-col items-center gap-2 overflow-y-auto px-4 py-1 lg:bottom-6">
      {held.map((h) => (
        <div key={h.c.generation} className="animate-in flex w-full max-w-xl shrink-0 items-center gap-3 rounded-lg bg-panel px-4 py-2 shadow-float ring-1 ring-line">
          <Pause className="mx-0.5 size-4 shrink-0 text-warn" />
          <p className="flex min-w-0 flex-1 items-center gap-2 text-xs font-medium tabular-nums">
            <span className="min-w-0 truncate">已保持 · {h.c.name || phoneNumber(h.c.number) || "未知号码"}</span>
            <CardName id={h.d.id} short />
          </p>
          {isMine(audio, h) && !cardTaken(h) && (
            <Button size="sm" variant="ghost" icon={Repeat2} loading={swapping === h.c.generation} onClick={() => swap(h)}>
              {swapping === h.c.generation ? "切换中…" : "切换"}
            </Button>
          )}
          <Button size="sm" variant="danger" icon={PhoneOff} onClick={() => act(() => callAction(h.d.id, "hangup", {}, h.c))}>
            挂断
          </Button>
        </div>
      ))}
      {takeable.map((a) => (
        <div key={a.c.generation} className="animate-in flex w-full max-w-xl shrink-0 items-center gap-3 rounded-lg bg-panel px-4 py-2 shadow-float ring-1 ring-line">
          <Bot className="mx-0.5 size-4 shrink-0 text-accent" />
          <p className="flex min-w-0 flex-1 items-center gap-2 text-xs font-medium tabular-nums">
            <span className="min-w-0 truncate">
              {withAI(a) ? assistantPhase[a.d.assistant?.phase ?? ""] || "AI 在通话" : "没有人在接听"} · {a.c.name || phoneNumber(a.c.number) || "未知号码"}
            </span>
            <CardName id={a.d.id} short />
          </p>
          <Button size="sm" variant="success" icon={Hand} loading={taking} onClick={() => (withAI(a) ? take(a, false) : callAudio.start(a.d.id, a.c.generation))}>
            我来接
          </Button>
          <Button size="sm" variant="danger" icon={PhoneOff} onClick={() => act(() => callAction(a.d.id, "hangup", {}, a.c, withAI(a) ? "assistant" : "owned"))}>
            挂断
          </Button>
        </div>
      ))}
      <div className="animate-in flex w-full max-w-xl shrink-0 flex-wrap items-center gap-3 rounded-lg bg-panel px-4 py-3 shadow-float ring-1 ring-line">
        {ai && <AssistantTranscript ai={ai} />}
        {c.avatar ? <PeerAvatar src={c.avatar} /> : ai ? <Bot className="size-5 shrink-0 text-muted" /> : c.state === "active" ? <Phone className="size-5 shrink-0 text-ok" /> : <Loader2 className="size-5 shrink-0 animate-spin text-muted" />}
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <p className="min-w-0 truncate text-sm font-semibold tabular-nums">{c.name || phoneNumber(c.number) || "未知号码"}</p>
            <CardName id={d.id} short />
            {signal && <SignalBars bars={signal.bars} tone={signalTone} label={signal.label} className="h-3 shrink-0" />}
          </div>
          <p className="truncate text-xs text-muted">
            {ai && <span className="font-medium text-fg">{assistantPhase[ai.phase] || "AI 在通话"} · </span>}
            <span className={clsx("font-medium tabular-nums", c.state === "active" && !swapping ? "text-ok" : "text-fg")}>{swapping ? "切换中…" : c.state === "active" ? duration(c.answeredAt) : stateLabel[c.state]}</span>
            {pro && soundLabel(c) && (
              <span className="text-subtle" title="对方声音的编码和采样率">
                {" · "}
                {soundLabel(c)}
              </span>
            )}
            {note && <span className="text-subtle"> · {note}</span>}
          </p>
          {unheard && (
            <div className="text-xs font-medium text-bad">
              <span role="alert" title={audio.error || undefined}>
                {audio.phase === "error" ? "声音没接上，你和对方互相听不到" : `对方听不到你：${micTrouble[audio.micProblem || "other"]}`}
              </span>
              {audio.phase === "live" && <MicFix problem={audio.micProblem} />}
            </div>
          )}
          {signal?.note && (
            <p role={signal.gone ? "alert" : "status"} className={clsx("text-xs font-medium", signalTone === "warn" ? "text-warn" : "text-bad")}>
              {signal.note}
            </p>
          )}
          {mine && !ai && audio.micSilent && !queued && !unheard && (
            <div className="text-xs font-medium text-warn">
              <span role="status">对方可能听不到你：麦克风没有声音</span>
              <MicSwitch />
            </div>
          )}
          {pro && d.audio.active && (
            <p className={clsx("truncate text-[11px] tabular-nums", d.audio.rxPerSecond < 1.6 * d.audio.rate || d.audio.maxGapMs > 200 ? "text-warn" : "text-subtle")} title={`下行字节数（正常约 ${2 * d.audio.rate}/秒）、最长中断、网页麦克风帧数 / 程序补的静音帧数`}>
              下行 {d.audio.rxPerSecond} B/s · 最长中断 {d.audio.maxGapMs} ms · 麦克风 {d.audio.micFrames} / 静音 {d.audio.fillFrames} · 已收 {audio.rx} 帧
            </p>
          )}
          {pro && mine && audio.micInfo && (
            <p className="truncate text-[11px] text-subtle" title="正在使用的麦克风和采样率">
              {audio.micInfo}
            </p>
          )}
        </div>
        {mine && audio.phase === "live" && audio.micOk && !queued && (
          <div className="hidden h-6 w-1.5 flex-col justify-end overflow-hidden rounded-full bg-line-strong sm:flex" title="麦克风音量">
            <div className="w-full bg-ok-fill transition-all" style={{ height: `${Math.round(audio.level * 100)}%` }} />
          </div>
        )}
        {!c.onPhone && (
          <div className="flex flex-wrap items-center justify-end gap-1 max-sm:w-full">
            {c.state !== "held" && (!mine || audio.phase === "error") && !(hanging && progress) && (
              <Button size="sm" icon={Headphones} onClick={() => callAudio.start(d.id, c.generation, !!ai)}>
                {mine ? "重新连接" : ai ? "旁听" : "连接声音"}
              </Button>
            )}
            {ai && (
              <Button size="sm" variant="success" icon={Hand} loading={taking} onClick={() => take({ d, c }, mine)}>
                我来接
              </Button>
            )}
            {!ai && mine && audio.micOk && !queued && <IconButton icon={audio.muted ? MicOff : Mic} label={audio.muted ? "取消静音" : "静音"} onClick={() => callAudio.setMuted(!audio.muted)} className={clsx(audio.muted && "bg-warn/15 text-warn")} />}
            {!ai && (c.state === "active" || c.state === "held") && (
              <Button size="sm" variant={c.state === "held" ? "success" : "secondary"} icon={c.state === "held" ? Play : Pause} loading={holding} disabled={c.state === "held" && taken} onClick={toggleHold}>
                {c.state === "held" ? "继续" : "保持"}
              </Button>
            )}
            {!ai && c.state === "active" && !queued && <IconButton ref={padAnchor} icon={Grip} label="拨号盘" onClick={() => setPad(!pad)} />}
            {canQueue && !queued && (
              <span ref={offerAnchor}>
                <Button size="sm" variant="ghost" className="max-sm:px-2!" aria-haspopup="menu" aria-expanded={offer} onClick={() => setOffer(!offer)}>
                  AI 帮我等
                </Button>
              </span>
            )}
            <Button variant="hangup" size="sm" icon={PhoneOff} loading={hanging} onClick={hangup}>
              {progress ? "停止重拨" : "挂断"}
            </Button>
          </div>
        )}
        <CallTexts c={c} className="w-full" />
        {progress && (
          <p className="flex w-full items-center gap-3 text-[13px] tabular-nums">
            <Repeat2 className="mx-0.5 size-4 shrink-0" />{progress}
          </p>
        )}
        {canQueue && queued && (
          <section aria-label="AI 排队" className={clsx("w-full space-y-1.5", alert ? "rounded-md bg-warn/12 px-3 py-2" : "border-t border-line pt-2")}>
            <div className="flex items-center justify-between gap-2">
              <div className="min-w-0 text-xs leading-relaxed" role={alert ? "alert" : "status"}>
                <p className={clsx("font-semibold", alert && "text-warn")}>
                  {alert || (c.queue ? queueProgress(c.queue) : queueBusy ? (queueBusy === "start" ? "正在交给 AI…" : "正在接手…") : "不确定 AI 有没有开始等，可以先接手")}
                </p>
                {!alert && c.queue?.state === "waiting" && <p className="text-muted">听不到排队声是正常的，别关这个网页</p>}
                {!audio.micOk ? (
                  <div className="text-muted">
                    麦克风没接上
                    <MicFix problem={audio.micProblem} />
                  </div>
                ) : (
                  audio.muted && <p className="text-muted">接手后还是静音，要自己打开麦克风</p>
                )}
                {greetingStatus(c.queue) && <p className="text-fg">{greetingStatus(c.queue)}</p>}
              </div>
              <Button variant="success" icon={Hand} size="sm" className="shrink-0" loading={!!queueBusy} disabled={holding || !!swapping || hanging} onClick={toggleQueue}>
                接手
              </Button>
            </div>
            {allowReplay && alert && c.queueFeatures && c.queue?.canReplay && audio.queueBlocked && !queueBusy && !holding && !swapping && !hanging && (
              <QueueOpening path={callPath(d.id, "queue/replay", c)} generation={c.generation} />
            )}
          </section>
        )}
      </div>
      <Popover anchor={padAnchor} open={pad && !ai && !queued && c.state === "active"} onClose={() => setPad(false)} width={220} align="end">
        <div className="p-2">
          <TonePad send={dtmf} />
        </div>
      </Popover>
      <Popover anchor={offerAnchor} open={offer && canQueue && !queued} onClose={() => setOffer(false)} width={280} align="end">
        <div className="space-y-2 p-2">
          <p className="text-[13px] leading-relaxed text-muted">对方的声音会传给阿里云百炼识别，可能收费。对方要求按键时，AI 会按。别关这个网页。</p>
          {c.queueFeatures ? <QueueGreeting /> : speakOnHuman && <p className="text-xs text-muted">号码托管更新后才会请客服稍等</p>}
          <Button variant="primary" className="w-full" disabled={holding || !!swapping || hanging} onClick={toggleQueue}>
            开始等
          </Button>
        </div>
      </Popover>
    </div>
  );
}

// MicFix is the way out of a microphone that is not open, where there is one.
function MicFix({ problem }: { problem: MicProblem | "" }) {
  if (problem === "asking" || problem === "insecure") return null;
  if (problem !== "denied") return <MicSwitch />;
  return (
    <button type="button" onClick={() => callAudio.restartMicrophone()} className="ml-2 text-accent hover:underline">
      再试一次
    </button>
  );
}

const assistantPhase: Record<AssistantLive["phase"], string> = {
  "": "",
  connecting: "AI 正在接",
  talking: "AI 在通话",
  ending: "AI 正在道别",
};

// AssistantTranscript shows the live conversation above the call bar.
function AssistantTranscript({ ai }: { ai: AssistantLive }) {
  const box = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true); // someone reading further up is left there
  useEffect(() => {
    if (atEnd.current) box.current?.scrollTo({ top: box.current.scrollHeight });
  }, [ai.lines.length, ai.lines[ai.lines.length - 1]?.text]);
  const scrolled = ({ currentTarget: b }: UIEvent<HTMLDivElement>) => {
    atEnd.current = b.scrollHeight - b.scrollTop - b.clientHeight < 60;
  };
  const talk = ai.lines.length > 0 || ai.phase !== "connecting";
  if (!talk && !ai.error) return null;
  return (
    <div className="w-full">
      {ai.error && <p className={clsx("text-[13px] text-bad", talk && "mb-2")}>{ai.error}</p>}
      {talk && (
        <div ref={box} onScroll={scrolled} className="scroll-thin max-h-52 overflow-y-auto border-b border-line pb-3">
          {ai.lines.length === 0 ? <p className="text-[13px] text-subtle">等对方说话…</p> : <Transcript lines={ai.lines.map((l) => ({ ...l, final: !!l.final }))} />}
        </div>
      )}
    </div>
  );
}
