import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Ear, Square } from "lucide-react";
import { api } from "../lib/api";
import { callAudio } from "../lib/callAudio";
import { greetingLine } from "../lib/outbound";
import { usePrefs } from "../lib/prefs";
import { parseQueueReplay, QueuePlayer, type QueueReplay } from "../lib/queueReplay";
import { pauseRingtone } from "../lib/ringtone";
import { Button, Switch } from "./ui";

const greetingLabel = "接通后请客服稍等";

export function QueueGreeting() {
  const { speakOnHuman, setSpeakOnHuman } = usePrefs();
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between gap-3">
        <span className="text-sm font-medium">{greetingLabel}</span>
        <Switch checked={speakOnHuman} onChange={setSpeakOnHuman} label={greetingLabel} />
      </div>
      <p className="text-xs leading-relaxed text-muted">
        仅在此浏览器开启「AI 帮我等」并确认人工接听时播报一次。
        {speakOnHuman && <span className="block text-fg">「{greetingLine}」</span>}
      </p>
    </div>
  );
}

// The parent only mounts this view for an alert on the currently owned,
// mic-blocked call. A hidden tab keeps ringing but discards private content.
export function QueueOpening({ path, generation }: { path: string; generation: string }) {
  const [visible, setVisible] = useState(() => !document.hidden);
  useEffect(() => {
    const changed = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", changed);
    return () => document.removeEventListener("visibilitychange", changed);
  }, []);
  return visible ? <Opening key={path} path={path} generation={generation} /> : null;
}

function Opening({ path, generation }: { path: string; generation: string }) {
  const [clip, setClip] = useState<QueueReplay | null>(null);
  const [playing, setPlaying] = useState(false);
  const [failed, setFailed] = useState(false);
  const player = useRef<QueuePlayer | null>(null);
  const resume = useRef<(() => void) | null>(null);
  const [attempt, setAttempt] = useState(0);

  useLayoutEffect(() => {
    const controller = new AbortController();
    let disposed = false;
    const timeout = window.setTimeout(() => controller.abort(), 6000);
    async function load() {
      try {
        // Let StrictMode finish its initial mount/unmount before requesting.
        await Promise.resolve();
        if (disposed || document.hidden || !callAudio.canReplay(generation)) return;
        const result = await api.privatePost<QueueReplay>(path, controller.signal);
        if (disposed || document.hidden || !callAudio.canReplay(generation)) return;
        setClip(parseQueueReplay(result));
      } catch {
        // Do not surface a server payload, URL or transcript as an error.
        if (!disposed) setFailed(true);
      } finally {
        window.clearTimeout(timeout);
      }
    }
    void load();
    return () => {
      disposed = true;
      controller.abort();
      window.clearTimeout(timeout);
      player.current?.stop();
      player.current = null;
      resume.current?.();
      resume.current = null;
    };
  }, [path, generation, attempt]);

  const stop = () => {
    player.current?.stop();
    player.current = null;
    resume.current?.();
    resume.current = null;
    setPlaying(false);
  };
  const toggle = async () => {
    if (player.current) return stop();
    const permitted = () => !document.hidden && callAudio.canReplay(generation);
    if (!clip?.audio || !permitted()) return;
    const playback = player.current = new QueuePlayer();
    setPlaying(true);
    resume.current = pauseRingtone();
    try {
      if (!await playback.play(clip.audio, permitted, stop) && player.current === playback) stop();
    } catch {
      if (player.current === playback) {
        stop();
        setFailed(true);
      }
    }
  };

  if (!clip && failed) {
    return (
      <div className="flex items-center justify-between gap-2 border-t border-line pt-2 text-xs text-muted">
        开场白暂时不可用，可直接接手。
        <Button size="sm" variant="ghost" onClick={() => { setFailed(false); setAttempt((i) => i + 1); }}>重试</Button>
      </div>
    );
  }
  if (!clip) return <p className="text-xs text-muted">正在读取开场白…</p>;
  if (!clip.text && !clip.audio) return null;
  return (
    <div className="space-y-1.5 border-t border-line pt-2 text-xs">
      <div className="flex items-center justify-between gap-2">
        <span className="font-medium text-fg">对方刚才说</span>
        {clip.audio && (
          <Button size="sm" icon={playing ? Square : Ear} onClick={toggle}>
            {playing ? "停止回听" : "回听开场白"}
          </Button>
        )}
      </div>
      {clip.text && <blockquote className="max-h-20 overflow-y-auto leading-relaxed break-words text-fg">{clip.text}</blockquote>}
      <p className="text-subtle">{failed ? "回听失败，可直接接手。" : "仅本次提醒可用，接手后清除。"}</p>
    </div>
  );
}
