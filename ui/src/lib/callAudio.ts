import { useSyncExternalStore } from "react";
import type { LiveCall } from "./api";
import { ArrivalMeter, type Level } from "./callQuality.ts";

// CallAudio connects the browser's speaker and microphone to a device's call
// audio over a WebSocket. One instance for the whole app: only one call can
// be heard at a time.

export type AudioPhase = "idle" | "connecting" | "live" | "error";

// Why the microphone is not open. gone: the one that was chosen is not there.
export type MicProblem = "asking" | "denied" | "missing" | "gone" | "insecure" | "other";

export const micTrouble: Record<MicProblem, string> = {
  asking: "浏览器在问能不能用麦克风，点“允许”",
  denied: "浏览器没允许用麦克风，在地址栏旁边打开",
  missing: "没找到麦克风",
  gone: "上次选的麦克风不在了",
  insecure: "这个网址用不了麦克风，要用 https:// 开头的地址",
  other: "麦克风打不开",
};

export interface AudioSnapshot {
  phase: AudioPhase;
  deviceId: string;
  generation: string;
  operation: string;
  muted: boolean;
  queueBlocked: boolean;
  micOk: boolean; // false: listening only
  micProblem: MicProblem | ""; // why not, where a microphone is wanted
  error: string; // of phase "error"
  level: number; // 0..1 microphone level, for the meter
  rx: number; // frames received from the call, to tell silence from no audio
  // micSilent is set when the microphone delivered only silence for a few
  // seconds: on macOS a missing system permission looks exactly like that.
  micSilent: boolean;
  // micInfo describes the capture, e.g. "MacBook Pro 麦克风 · 48000 Hz".
  micInfo: string;
  // had are the calls this page answered, dialed or took over, by generation;
  // the one heard last is at the end.
  had: string[];
}

// Each page has its own media identity, even for two tabs sharing a session.
export const callID = () => Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");

// A reload keeps that identity and the page's calls: the gateway gives a call's
// sound only to the page that answered it. They are stored only while the page
// is away, so that a duplicated tab does not get them too.
const storeKey = "haobot.calls";
function recall(): { stream: string; had: string[] } {
  try {
    const kept = JSON.parse(sessionStorage.getItem(storeKey) ?? "null");
    sessionStorage.removeItem(storeKey);
    if (kept) return kept;
  } catch {
    /* private mode */
  }
  return { stream: callID(), had: [] };
}
const page = recall();
export const pageStream = page.stream;
window.addEventListener("pagehide", () => {
  try {
    sessionStorage.setItem(storeKey, JSON.stringify({ stream: pageStream, had: state.had }));
  } catch {
    /* private mode */
  }
});
window.addEventListener("pageshow", (e) => {
  if (e.persisted) recall(); // came back as it was
});

// A held call can resume on a new socket. Keep the user's own mute choice
// independent of the temporary queue gate until this generation ends.
const mutes = new Map<string, { muted: boolean; queueBlocked: boolean }>();
const openMic = { muted: false, queueBlocked: false };
let state: AudioSnapshot = { phase: "idle", deviceId: "", generation: "", operation: "", ...openMic, micOk: false, micProblem: "", error: "", level: 0, rx: 0, micSilent: false, micInfo: "", had: page.had };
let rx = 0;
// Before the answer and between two attempts of a redial there are gaps which
// are nobody's fault, so only the sound of a call that is up counts.
let arrivals = new ArrivalMeter();
let up: string[] = []; // the calls that are, by generation
const inCall = () => up.includes(state.generation);
const listeners = new Set<() => void>();
const set = (patch: Partial<AudioSnapshot>) => {
  state = { ...state, ...patch };
  listeners.forEach((l) => l());
};

function changeMute(generation: string, patch: Partial<typeof openMic>) {
  if (!generation) return;
  if (generation !== state.generation && !mutes.has(generation)) return;
  const previous = mutes.get(generation) ?? { muted: state.muted, queueBlocked: state.queueBlocked };
  const next = { ...previous, ...patch };
  mutes.set(generation, next);
  if (generation === state.generation) set({ ...next, level: 0, micSilent: false });
}

// The last few are enough, and a call may be missing from one status.
const withHad = (...generations: string[]) => [...state.had.filter((g) => !generations.includes(g)), ...generations.filter(Boolean)].slice(-20);

let ctx: AudioContext | null = null;
let spare: AudioContext | null = null; // see prepare
let ws: WebSocket | null = null;
let mic: MediaStream | null = null;
let player: AudioWorkletNode | null = null;
let recorder: AudioWorkletNode | null = null;
// Capture runs in its own context, created after the microphone opened:
// opening a headset's microphone can switch the audio device (Bluetooth
// goes to its call profile at another sample rate), and a context created
// before that switch receives only silence from it.
let captureCtx: AudioContext | null = null;
let micSource: MediaStreamAudioSourceNode | null = null; // kept so it is not collected
// The rate of the frames the gateway sends: 48000 with Opus, 8000 on a module's
// call, and otherwise 16000. We speak at the same.
let rate = 8000;

// On a call that carries more than 8 kHz, a browser with WebCodecs gets Opus
// and speaks it too: one packet of 20 ms a message. The gateway says so with
// this text before its first packet, and hears the same before ours.
const opusFormat = "audio-format:opus";
const opusSound = { codec: "opus", sampleRate: 48000, numberOfChannels: 1 };
const opusSpeech: AudioEncoderConfig = { ...opusSound, bitrate: 64000, opus: { frameDuration: 20000 } };
const opusWorks = (async () => {
  try {
    const [hear, speak] = await Promise.all([AudioDecoder.isConfigSupported(opusSound), AudioEncoder.isConfigSupported(opusSpeech)]);
    return !!hear.supported && !!speak.supported;
  } catch {
    return false; // no WebCodecs: Firefox on Android, Safari before 26, plain HTTP
  }
})();
let opus = false; // agreed on for this socket
let decoder: AudioDecoder | null = null;
let encoder: AudioEncoder | null = null;
let spoken = 0; // packets, which is their clock

function hearOpus(data: ArrayBuffer) {
  // Chrome closes a decoder for good at the first broken packet.
  if (!decoder || decoder.state === "closed") {
    decoder = new AudioDecoder({
      output: (a) => {
        const pcm = new Float32Array(a.numberOfFrames);
        a.copyTo(pcm, { planeIndex: 0, format: "f32-planar" });
        a.close();
        player?.port.postMessage(pcm, [pcm.buffer]);
      },
      error: (e) => console.warn("opus decoder", e),
    });
    decoder.configure(opusSound);
  }
  decoder.decode(new EncodedAudioChunk({ type: "key", timestamp: rx * 20000, data }));
}

function speakOpus(socket: WebSocket, pcm: Int16Array<ArrayBuffer>) {
  if (pcm.length !== 960) return; // recorded before Opus was agreed on
  if (!encoder || encoder.state === "closed") {
    encoder = new AudioEncoder({
      output: (chunk) => {
        const packet = new Uint8Array(chunk.byteLength);
        chunk.copyTo(packet);
        // Encoding may have finished after muting or switching calls.
        if (ws === socket && !state.muted && !state.queueBlocked && socket.readyState === WebSocket.OPEN) socket.send(packet);
      },
      error: (e) => console.warn("opus encoder", e),
    });
    encoder.configure(opusSpeech);
  }
  const a = new AudioData({ format: "s16", sampleRate: 48000, numberOfFrames: 960, numberOfChannels: 1, timestamp: spoken++ * 20000, data: pcm });
  encoder.encode(a);
  a.close();
}

function setRate(now: number) {
  if (now === rate) return;
  rate = now;
  recorder?.port.postMessage(rate);
}

export function micFailure(e: unknown): MicProblem {
  if (!window.isSecureContext) return "insecure";
  const name = (e as DOMException)?.name;
  if (name === "NotAllowedError") return "denied";
  if (name === "NotFoundError") return "missing";
  if (name === "OverconstrainedError") return "gone";
  return "other";
}

const inputKey = "haobot.mic";

// The microphone chosen in a MicPicker; "" means the system default.
export function preferredInput(): string {
  try {
    return localStorage.getItem(inputKey) ?? "";
  } catch {
    return "";
  }
}

export function setPreferredInput(id: string) {
  try {
    localStorage.setItem(inputKey, id);
  } catch {
    /* ignore */
  }
}

export function micConstraints(): MediaTrackConstraints {
  const id = preferredInput();
  return { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1, ...(id ? { deviceId: { exact: id } } : {}) };
}

// Below this peak level (about -54 dBFS) a microphone is delivering silence.
const silentPeak = 0.002;

let micTurn = 0; // counts the openings of the microphone; only the last one goes on

function dropMic() {
  if (recorder) recorder.port.onmessage = null;
  mic?.getTracks().forEach((t) => t.stop());
  captureCtx?.close().catch(() => {});
  mic = null;
  captureCtx = null;
  micSource = null;
  recorder = null;
}

async function attachMic(socket: WebSocket) {
  const turn = ++micTurn;
  const wanted = () => ws === socket && turn === micTurn;
  set({ micOk: false, micProblem: "asking", level: 0, micSilent: false, micInfo: "" });
  try {
    const stream = await navigator.mediaDevices.getUserMedia({ audio: micConstraints() });
    if (!wanted() || !ctx) {
      stream.getTracks().forEach((t) => t.stop()); // the call ended meanwhile
      return;
    }
    mic = stream;
    const track = stream.getAudioTracks()[0];
    const micRate = track?.getSettings().sampleRate;
    let capture: AudioContext;
    try {
      capture = micRate ? new AudioContext({ sampleRate: micRate }) : new AudioContext();
    } catch {
      capture = new AudioContext(); // the browser refused that rate
    }
    captureCtx = capture;
    await capture.audioWorklet.addModule("/pcm-worklet.js");
    if (!wanted()) return;
    recorder = new AudioWorkletNode(capture, "pcm-recorder");
    recorder.port.postMessage(rate);
    micSource = capture.createMediaStreamSource(stream);
    micSource.connect(recorder);
    // The recorder must be pulled by the graph; route it to a muted sink.
    const sink = capture.createGain();
    sink.gain.value = 0;
    recorder.connect(sink).connect(capture.destination);
    await capture.resume();
    if (!wanted()) return;
    let peak = 0;
    let frames = 0;
    let quietFrames = 0;
    recorder.port.onmessage = (e) => {
      if (!wanted()) return;
      if (state.muted || state.queueBlocked) {
        quietFrames = peak = 0;
        return;
      }
      const pcm = new Int16Array(e.data);
      let framePeak = 0;
      for (let i = 0; i < pcm.length; i++) framePeak = Math.max(framePeak, Math.abs(pcm[i]) / 32768);
      peak = Math.max(peak, framePeak);
      quietFrames = framePeak < silentPeak ? quietFrames + 1 : 0;
      if (++frames % 5 === 0) {
        // 200 frames = 4 s of nothing but silence.
        set({ level: Math.min(1, peak * 2), micSilent: quietFrames >= 200 });
        peak = 0;
      }
      if (socket.readyState !== WebSocket.OPEN) return;
      if (opus) speakOpus(socket, pcm);
      else socket.send(e.data);
    };
    set({ micOk: true, micProblem: "", micInfo: `${track?.label || "麦克风"} · ${micRate ?? "?"} Hz → ${capture.sampleRate} Hz` });
  } catch (e) {
    if (!wanted()) return;
    dropMic();
    set({ micProblem: micFailure(e) });
  }
}

export const callAudio = {
  // The dial socket opens by operation. Bind it once and keep it through
  // every retry, even when the gateway assigns a new call record.
  syncCalls(calls: LiveCall[]) {
    for (const id of mutes.keys()) {
      if (!calls.some((c) => c.generation === id)) mutes.delete(id);
    }
    if (state.operation && !state.generation && state.phase !== "idle") {
      const call = calls.find((c) => !c.incoming && c.operation === state.operation);
      if (call) set({ generation: call.generation, had: withHad(call.generation) });
    }
    const before = inCall();
    up = calls.filter((c) => c.state === "active").map((c) => c.generation);
    if (!before) arrivals = new ArrivalMeter();
  },

  // keep marks calls as this page's before their sound starts, in case the
  // gateway's reply gets lost; forget takes that back when it refused.
  keep(...generations: string[]) {
    set({ had: withHad(...generations) });
  },

  forget(...generations: string[]) {
    set({ had: state.had.filter((g) => !generations.includes(g)) });
  },

  // prepare opens the audio inside the click, for a start that has to wait for
  // the gateway; release closes it if none came.
  prepare() {
    spare ??= new AudioContext({ latencyHint: "interactive" });
    void spare.resume();
  },

  release() {
    spare?.close().catch(() => {});
    spare = null;
  },

  // start must run inside a click handler: browsers only allow audio after a
  // user gesture.
  async start(deviceId: string, generation = "", listening = false, operation = "") {
    if (state.phase !== "idle" && state.phase !== "error" && state.deviceId === deviceId && state.generation === generation) return;
    callAudio.stop();
    set({ phase: "connecting", deviceId, generation, operation, error: "", ...(mutes.get(generation) ?? openMic), micOk: false, micProblem: "", rx: 0, micSilent: false, micInfo: "" });
    let starting: AudioContext | null = null;
    try {
      ctx = starting = spare ?? new AudioContext({ latencyHint: "interactive" });
      spare = null;
      const [canOpus] = await Promise.all([opusWorks, ctx.audioWorklet.addModule("/pcm-worklet.js")]);
      if (ctx !== starting) return;
      player = new AudioWorkletNode(ctx, "pcm-player", { outputChannelCount: [1] });
      player.connect(ctx.destination);

      const proto = location.protocol === "https:" ? "wss:" : "ws:";
      const query = new URLSearchParams({ stream: pageStream, generation, operation, state: listening ? "assistant" : "owned", rate: "16000", ...(canOpus ? { codec: "opus" } : {}) });
      const socket = new WebSocket(`${proto}//${location.host}/api/devices/${encodeURIComponent(deviceId)}/call/audio?${query}`);
      ws = socket;
      socket.binaryType = "arraybuffer";
      rx = 0;
      arrivals = new ArrivalMeter();
      rate = 8000;
      opus = false;
      spoken = 0;
      socket.onmessage = (e) => {
        if (ws !== socket) return;
        if (typeof e.data === "string") {
          if (e.data === opusFormat && !opus) {
            opus = true;
            socket.send(opusFormat);
            setRate(48000);
          }
          return;
        }
        if (opus) hearOpus(e.data);
        else {
          setRate(e.data.byteLength === 640 ? 16000 : 8000); // a frame is 20 ms
          player?.port.postMessage(e.data, [e.data]);
        }
        if (inCall()) arrivals.frame(performance.now());
        // Publishing every frame would re-render 50 times a second.
        if (++rx === 1 || rx % 25 === 0) set({ rx });
      };
      socket.onclose = () => {
        if (ws === socket && (state.phase === "live" || state.phase === "connecting")) set({ phase: "error", error: "声音断了" });
      };
      // The speaker works as soon as the socket is open; the microphone
      // joins when the permission prompt is answered, so an unanswered
      // prompt never blocks hearing the other side.
      socket.onopen = () => {
        // Only now is it known that the call is this page's: the gateway
        // refuses the sound of another one's.
        if (ws === socket) set({ phase: "live", ...(listening ? {} : { had: withHad(state.generation) }) });
      };
      if (!listening) void attachMic(socket);
      await ctx.resume();
    } catch (e) {
      if (ctx !== starting) return;
      callAudio.stop();
      set({ phase: "error", deviceId, generation, operation, error: `声音没打开：${(e as Error).message}` });
    }
  },

  // takeMicrophone turns listening to the assistant's call into talking on it.
  takeMicrophone() {
    if (state.phase === "error") void callAudio.start(state.deviceId, state.generation);
    else if (ws && !mic) void attachMic(ws);
  },

  // restartMicrophone opens the microphone anew on the call that is up: the one
  // just chosen, or after the browser was told to allow it. The call's own
  // sound goes on, and so do the mute and the queue's gate.
  restartMicrophone() {
    if (!ws || state.phase !== "live") return;
    dropMic();
    void attachMic(ws);
  },

  stopRedial(operation?: string, generation?: string) {
    if (state.generation && generation) {
      if (state.generation === generation) callAudio.stop();
    } else if (operation) {
      callAudio.stop(operation);
    }
  },

  stop(operation?: string) {
    if (operation && operation !== state.operation) return;
    if (ws) {
      ws.onclose = null;
      ws.close();
    }
    for (const c of [decoder, encoder]) if (c && c.state !== "closed") c.close();
    dropMic();
    ctx?.close().catch(() => {});
    ws = null;
    decoder = null;
    encoder = null;
    ctx = null;
    player = null;
    if (state.phase !== "idle") set({ phase: "idle", generation: "", operation: "", level: 0, error: "" });
  },

  // How the call's voice gets to this page; undefined until that is known.
  arrival(): Level | undefined {
    return state.phase === "live" && inCall() ? arrivals.level(performance.now()) : undefined;
  },

  setMuted(muted: boolean) {
    if (state.generation) changeMute(state.generation, { muted });
    else set({ muted, level: 0, micSilent: false });
  },

  canReplay(generation: string) {
    return !!generation && state.phase === "live" && state.generation === generation && state.queueBlocked;
  },

  setQueueBlocked(generation: string, queueBlocked: boolean) {
    changeMute(generation, { queueBlocked });
  },
};

export function useCallAudio(): AudioSnapshot {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => state,
  );
}
