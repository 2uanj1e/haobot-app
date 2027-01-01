// Runs src/lib/callAudio.ts with stand-ins for the browser: `pnpm test`.
import assert from "node:assert/strict";
import test from "node:test";

const opus = "audio-format:opus";
let nodes = {};
let sockets = [];
let codecs = [];

let contexts = [];
class Context {
  constructor() {
    contexts.push(this);
  }
  audioWorklet = { addModule: async () => {} };
  sampleRate = 48000;
  destination = {};
  resume = async () => {
    this.resumed = true;
  };
  close = async () => {
    this.closed = true;
  };
  createMediaStreamSource = () => ({ connect() {} });
  createGain = () => ({ gain: {}, connect() {} });
}
class WorkletNode {
  constructor(_, name) {
    this.told = [];
    this.port = { postMessage: (data) => this.told.push(data) };
    nodes[name] = this;
  }
  connect(to) {
    return to;
  }
}
class Socket {
  static OPEN = 1;
  readyState = 1;
  sent = [];
  constructor(url) {
    this.query = new URL(url).searchParams;
    sockets.push(this);
  }
  send(data) {
    this.sent.push(data);
  }
  close() {
    this.readyState = 3;
  }
}
// Codec stands for both: what it is given comes out at once, and byte 255 is a
// broken packet, at which it closes itself as Chrome's does.
class Codec {
  state = "unconfigured";
  static isConfigSupported = async () => ({ supported: Codec.supported });
  constructor(init) {
    this.init = init;
    codecs.push(this);
  }
  configure(config) {
    this.config = config;
    this.state = "configured";
  }
  decode({ data }) {
    if (new Uint8Array(data)[0] === 255) {
      this.state = "closed";
      return this.init.error(new Error("broken"));
    }
    this.init.output({ numberOfFrames: 960, copyTo: (to) => to.fill(0.5), close() {} });
  }
  encode({ data, timestamp }) {
    this.init.output({ byteLength: 3, copyTo: (to) => to.set([data.length === 960 ? 7 : 0, timestamp / 20000, 9]) });
  }
  close() {
    this.state = "closed";
  }
}
class Plain {
  constructor(init) {
    Object.assign(this, init);
  }
  close() {}
}

Object.assign(globalThis, { AudioContext: Context, AudioWorkletNode: WorkletNode, WebSocket: Socket, AudioData: Plain, EncodedAudioChunk: Plain });
let pageEvents = {};
globalThis.window = { isSecureContext: true, addEventListener: (name, f) => (pageEvents[name] = f) };
let stored = new Map();
const storage = { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, v), removeItem: (k) => stored.delete(k) };
Object.defineProperty(globalThis, "sessionStorage", { value: storage, configurable: true });
globalThis.location = { protocol: "https:", host: "gateway.test" };
const track = { stop() {}, getSettings: () => ({ sampleRate: 48000 }), label: "" };
Object.defineProperty(globalThis, "navigator", { value: { mediaDevices: { getUserMedia: async () => ({ getTracks: () => [track], getAudioTracks: () => [track] }) } }, configurable: true });

const settle = () => new Promise((r) => setTimeout(r, 5));
let copies = 0;

// call opens the audio of a call in a browser that knows Opus or not.
async function call(webCodecs) {
  nodes = {};
  sockets = [];
  codecs = [];
  Codec.supported = webCodecs === "yes";
  for (const name of ["AudioDecoder", "AudioEncoder"]) {
    if (webCodecs === "none") delete globalThis[name];
    else globalThis[name] = Codec;
  }
  const { callAudio } = await import(`../src/lib/callAudio.ts?${copies++}`);
  await callAudio.start("dev");
  const [socket] = sockets;
  socket.onopen();
  await settle();
  return {
    callAudio,
    socket,
    player: nodes["pcm-player"],
    recorder: nodes["pcm-recorder"],
    hear: (data) => socket.onmessage({ data }),
    say: (samples) => nodes["pcm-recorder"].port.onmessage({ data: new Int16Array(samples).fill(9).buffer }),
  };
}

test("PCM where the browser has no Opus", async () => {
  for (const webCodecs of ["none", "no"]) {
    const { callAudio, socket, player, recorder, hear, say } = await call(webCodecs);
    assert.equal(socket.query.get("rate"), "16000");
    assert.equal(socket.query.get("codec"), null);
    assert.deepEqual(recorder.told, [8000]);
    hear(new ArrayBuffer(320));
    hear(new ArrayBuffer(640));
    hear(new ArrayBuffer(640));
    assert.deepEqual(recorder.told, [8000, 16000]);
    assert.deepEqual(player.told.map((p) => p.byteLength), [320, 640, 640]);
    say(320);
    assert.equal(socket.sent.length, 1);
    assert.equal(socket.sent[0].byteLength, 640);
    callAudio.stop();
    assert.equal(codecs.length, 0);
  }
});

test("PCM on a call the gateway does not pack", async () => {
  const { callAudio, socket, player, recorder, hear, say } = await call("yes");
  assert.equal(socket.query.get("rate"), "16000"); // for a gateway from before Opus
  assert.equal(socket.query.get("codec"), "opus");
  hear(new ArrayBuffer(320));
  say(160);
  assert.deepEqual(recorder.told, [8000]);
  assert.equal(player.told[0].byteLength, 320);
  assert.equal(socket.sent[0].byteLength, 320);
  callAudio.stop();
});

test("Opus both ways once the gateway says so", async () => {
  const warn = console.warn;
  console.warn = () => {};
  const { callAudio, socket, player, recorder, hear, say } = await call("yes");
  say(160); // before the first sound of the call
  hear(opus);
  hear(opus);
  assert.deepEqual(recorder.told, [8000, 48000]);
  say(160); // was on its way
  hear(new Uint8Array([1, 2, 3]).buffer);
  say(960);
  say(960);
  assert.deepEqual(socket.sent.map((m) => (typeof m === "string" ? m : m.byteLength > 3 ? m.byteLength : [...m])), [320, opus, [7, 0, 9], [7, 1, 9]]);
  assert.ok(player.told[0] instanceof Float32Array && player.told[0].length === 960);
  assert.deepEqual(codecs.map((c) => [c.config.codec, c.config.sampleRate, c.config.numberOfChannels, c.config.bitrate]), [["opus", 48000, 1, undefined], ["opus", 48000, 1, 64000]]);

  hear(new Uint8Array([255]).buffer);
  assert.equal(player.told.length, 1);
  hear(new Uint8Array([1]).buffer);
  assert.equal(player.told.length, 2);
  callAudio.setMuted(true);
  say(960);
  assert.equal(socket.sent.length, 4);
  callAudio.stop();
  assert.ok(codecs.every((c) => c.state === "closed"));

  // The next call starts from nothing.
  await callAudio.start("dev");
  const next = sockets.at(-1);
  next.onmessage({ data: new ArrayBuffer(640) });
  assert.equal(nodes["pcm-player"].told[0].byteLength, 640);
  callAudio.stop();
  console.warn = warn;
});

test("the original dial socket spans every retry; takeover preserves the owner's mute", async () => {
  for (const protocol of ["no", "yes"]) {
    const { callAudio } = await call(protocol);
    callAudio.stop();
    await callAudio.start("dev", "", false, "our-dial");
    const socket = sockets.at(-1);
    socket.onopen();
    await settle();
    if (protocol === "yes") socket.onmessage({ data: opus });
    const size = protocol === "yes" ? 960 : 160;
    const say = () => nodes["pcm-recorder"].port.onmessage({ data: new Int16Array(size).fill(9).buffer });
    const live = { incoming: false, operation: "our-dial", generation: "one" };
    callAudio.syncCalls([{ ...live, operation: "different", generation: "two" }]);
    callAudio.syncCalls([{ ...live, recordId: 1 }]);
    callAudio.setMuted(true);
    callAudio.syncCalls([{ ...live, recordId: 700 }]);
    await callAudio.start("dev", "one");
    assert.equal(sockets.at(-1), socket);
    const before = socket.sent.length;
    callAudio.setQueueBlocked("one", true);
    say();
    callAudio.setQueueBlocked("one", false);
    say();
    assert.equal(socket.sent.length, before);
    callAudio.setMuted(false);
    say();
    assert.equal(socket.sent.length, before + 1);
    callAudio.setQueueBlocked("one", true);
    callAudio.setQueueBlocked("two", false);
    say();
    assert.equal(socket.sent.length, before + 1);
    callAudio.stop("other-operation");
    assert.equal(socket.readyState, Socket.OPEN);
    callAudio.stop("our-dial");
    assert.equal(socket.readyState, 3);
  }
});

test("queue and user mutes both survive hold and switching to another caller", async () => {
  const { callAudio, say } = await call("no");
  const open = async (id) => {
    await callAudio.start("dev", id);
    const socket = sockets.at(-1);
    socket.onopen();
    await settle();
    return socket;
  };
  await open("held");
  callAudio.setMuted(true);
  callAudio.setQueueBlocked("held", true);
  const next = await open("other");
  say(160);
  assert.equal(next.sent.length, 1);
  const resumed = await open("held");
  say(160);
  callAudio.setQueueBlocked("held", false);
  say(160);
  assert.equal(resumed.sent.length, 0);
  callAudio.setMuted(false);
  say(160);
  assert.equal(resumed.sent.length, 1);
  callAudio.stop();
  callAudio.syncCalls([]);
});

test("gaps before the answer say nothing about this page's connection", async (t) => {
  const { callAudio } = await call("no");
  let now = 1000;
  t.mock.method(performance, "now", () => now);
  let socket;
  const open = async (...args) => {
    callAudio.stop();
    await callAudio.start("dev", ...args);
    socket = sockets.at(-1);
    socket.onopen();
    await settle();
  };
  await open("", false, "our-dial");
  // seconds of sound, of which only the first half comes in time
  const hear = (n, stop = 0) => {
    for (let i = 0; i < n * 50; i++) {
      now += 20;
      if (i % 50 >= stop / 20) socket.onmessage({ data: new ArrayBuffer(640) });
    }
  };
  const leg = { incoming: false, operation: "our-dial", generation: "one" };
  callAudio.syncCalls([{ ...leg, state: "alerting" }]);
  hear(8, 500);
  now += 4000;
  assert.equal(callAudio.arrival(), undefined);
  callAudio.syncCalls([{ ...leg, state: "active" }]);
  hear(4);
  assert.equal(callAudio.arrival(), "good");
  hear(8, 500);
  assert.equal(callAudio.arrival(), "poor");
  callAudio.syncCalls([{ ...leg, state: "held" }]);
  assert.equal(callAudio.arrival(), undefined);
  // A new socket on a call that is up starts afresh, without another status.
  callAudio.syncCalls([{ ...leg, state: "active" }]);
  hear(8, 500);
  await open("one");
  assert.equal(callAudio.arrival(), undefined);
  hear(4);
  assert.equal(callAudio.arrival(), "good");
  callAudio.stop();
  callAudio.syncCalls([]);
});

test("the stop button can cancel a pending dial before audio even opens", async () => {
  const { callAudio } = await call("no");
  const pending = callAudio.start("dev", "", false, "cancel-me");
  callAudio.stopRedial("cancel-me");
  await pending;
  assert.equal(sockets.length, 1);
});

test("stop redial closes only its own audio, even before the gateway answers", async () => {
  const { callAudio } = await call("no");
  callAudio.stop();
  await callAudio.start("dev", "", false, "ours");
  const pending = sockets.at(-1);
  callAudio.stopRedial("different");
  assert.equal(pending.readyState, Socket.OPEN);
  callAudio.stopRedial("ours");
  assert.equal(pending.readyState, 3);

  // A reconnect may be authorized by generation alone.
  await callAudio.start("dev", "reconnected");
  const resumed = sockets.at(-1);
  callAudio.stopRedial("ours", "earlier");
  assert.equal(resumed.readyState, Socket.OPEN);
  callAudio.stopRedial("ours", "reconnected");
  assert.equal(resumed.readyState, 3);
});

test("only the current blocked microphone authorizes a local replay", async () => {
  const { callAudio } = await call("no");
  await callAudio.start("dev", "original");
  sockets.at(-1).onopen();
  await settle();
  assert.equal(callAudio.canReplay("original"), false);
  callAudio.setQueueBlocked("original", true);
  assert.equal(callAudio.canReplay("different"), false);
  assert.equal(callAudio.canReplay("original"), true);
  callAudio.setQueueBlocked("original", false);
  assert.equal(callAudio.canReplay("original"), false);
  callAudio.setQueueBlocked("original", true);
  sockets.at(-1).onclose();
  assert.equal(callAudio.canReplay("original"), false);
  callAudio.stop();
  assert.equal(callAudio.canReplay("original"), false);
});

test("a failed start still belongs to its call", async () => {
  const { callAudio, say } = await call("no");
  globalThis.AudioContext = class extends Context {
    audioWorklet = {
      addModule: async () => {
        throw new Error("offline");
      },
    };
  };
  try {
    await callAudio.start("dev", "failed");
  } finally {
    globalThis.AudioContext = Context;
  }
  callAudio.setMuted(true); // on the call the page still shows
  await callAudio.start("dev", "failed");
  const socket = sockets.at(-1);
  socket.onopen();
  await settle();
  say(160);
  assert.equal(socket.sent.length, 0);
  callAudio.stop();
  callAudio.syncCalls([]);
});

// load opens the page anew, as a reload or another tab does.
const load = async () => {
  pageEvents = {};
  return { ...(await import(`../src/lib/callAudio.ts?${copies++}`)), events: pageEvents };
};

test("a reload keeps the page's identity and its calls, a duplicated tab gets neither", async () => {
  stored = new Map();
  const first = await load();
  await first.callAudio.start("dev", "mine");
  sockets.at(-1).onopen();
  await first.callAudio.start("dev", "listened", true);
  sockets.at(-1).onopen();
  assert.equal(stored.size, 0, "nothing for a duplicated tab to copy");
  const copy = await load();
  assert.notEqual(copy.pageStream, first.pageStream);

  first.callAudio.stop();
  first.events.pagehide();
  const reloaded = await load();
  assert.equal(reloaded.pageStream, first.pageStream);
  assert.equal(stored.size, 0);
  // The next reload still knows the call, though its sound was not opened again.
  reloaded.events.pagehide();
  const { had, stream } = JSON.parse([...stored.values()][0]);
  assert.deepEqual([had, stream], [["mine"], first.pageStream]);
  // Back from the browser's cache the page goes on as it was.
  reloaded.events.pageshow({ persisted: true });
  assert.equal(stored.size, 0);

  await reloaded.callAudio.start("dev", "mine");
  assert.equal(sockets.at(-1).query.get("stream"), first.pageStream);
  reloaded.callAudio.stop();
});

test("the page remembers a dial and a call it asked for, but not one refused", async () => {
  stored = new Map();
  const { callAudio, events } = await load();
  const had = () => {
    events.pagehide();
    return JSON.parse([...stored.values()][0]).had;
  };
  await callAudio.start("dev", "", false, "our-dial");
  assert.deepEqual(had(), []);
  callAudio.syncCalls([{ incoming: false, operation: "our-dial", generation: "dialed" }]);
  callAudio.keep("assisted", "answered");
  assert.deepEqual(had(), ["dialed", "assisted", "answered"]);
  callAudio.forget("answered");
  callAudio.syncCalls([]); // a status may miss a call for a moment
  assert.deepEqual(had(), ["dialed", "assisted"]);
  callAudio.stop();
  await callAudio.start("dev", "dialed");
  sockets.at(-1).onopen();
  assert.deepEqual(had(), ["assisted", "dialed"], "the one heard last at the end");
  // The gateway refuses the sound of a call that another page has.
  await callAudio.start("dev", "elsewhere");
  sockets.at(-1).onclose();
  assert.deepEqual(had(), ["assisted", "dialed"]);
  callAudio.stop();
});

test("taking over reconnects a sound that was lost while listening", async () => {
  const { callAudio } = await call("no");
  await callAudio.start("dev", "x", true);
  const listening = sockets.at(-1);
  listening.onopen();
  assert.equal(listening.query.get("state"), "assistant");
  const opened = sockets.length;
  callAudio.takeMicrophone();
  await settle();
  assert.equal(sockets.length, opened, "the one still open only gets the microphone");
  callAudio.stop();

  await callAudio.start("dev", "x", true);
  sockets.at(-1).onopen();
  sockets.at(-1).onclose();
  callAudio.takeMicrophone();
  await settle();
  const talking = sockets.at(-1);
  assert.equal(sockets.length, opened + 2);
  assert.deepEqual([talking.query.get("generation"), talking.query.get("state")], ["x", "owned"]);
  callAudio.stop();
});

// microphones hands out one microphone after another, each open until stopped.
function microphones(t) {
  const { mediaDevices } = navigator;
  const { getUserMedia } = mediaDevices;
  const all = [];
  mediaDevices.getUserMedia = async () => {
    const one = { open: true, stop: () => (one.open = false), getSettings: () => ({ sampleRate: 48000 }), label: "" };
    all.push(one);
    return { getTracks: () => [one], getAudioTracks: () => [one] };
  };
  t.after(() => (mediaDevices.getUserMedia = getUserMedia));
  return all;
}

test("another microphone joins the same socket, and only the last one picked is heard", async (t) => {
  const used = microphones(t);
  const { callAudio, socket, recorder } = await call("no");
  const say = (from) => from.port.onmessage?.({ data: new Int16Array(160).fill(9).buffer });
  callAudio.restartMicrophone();
  callAudio.restartMicrophone();
  await settle();
  assert.equal(sockets.length, 1);
  assert.equal(socket.readyState, Socket.OPEN);
  assert.deepEqual(used.map((m) => m.open), [false, false, true]);
  assert.notEqual(nodes["pcm-recorder"], recorder);
  say(recorder);
  assert.equal(socket.sent.length, 0);
  say(nodes["pcm-recorder"]);
  assert.equal(socket.sent.length, 1);

  callAudio.stop();
  assert.ok(used.every((m) => !m.open));
  callAudio.restartMicrophone(); // no call: nothing to open one for
  await settle();
  assert.equal(used.length, 3);
});

test("a microphone opened anew while the AI waits in the queue stays shut", async (t) => {
  microphones(t);
  const { callAudio } = await call("no");
  await callAudio.start("dev", "queued");
  const socket = sockets.at(-1);
  socket.onopen();
  await settle();
  const say = () => nodes["pcm-recorder"].port.onmessage({ data: new Int16Array(160).fill(9).buffer });
  callAudio.setQueueBlocked("queued", true);
  callAudio.restartMicrophone();
  await settle();
  say();
  assert.equal(socket.sent.length, 0);
  callAudio.setQueueBlocked("queued", false);
  say();
  assert.equal(socket.sent.length, 1);
  callAudio.stop();
  callAudio.syncCalls([]);
});

test("why there is no microphone", async (t) => {
  const { micFailure, micTrouble } = await import("../src/lib/callAudio.ts");
  t.after(() => (window.isSecureContext = true));
  const why = (name) => micFailure(Object.assign(new Error(), { name }));
  assert.deepEqual(["NotAllowedError", "NotFoundError", "OverconstrainedError", "NotReadableError"].map(why), ["denied", "missing", "gone", "other"]);
  window.isSecureContext = false;
  assert.equal(why("TypeError"), "insecure"); // there is no mediaDevices at all
  assert.match(micTrouble.insecure, /https/);
});

test("the audio opened in the click is the one the call uses", async () => {
  const { callAudio } = await call("no");
  contexts = [];
  callAudio.prepare();
  const [ready] = contexts;
  assert.ok(ready.resumed);
  callAudio.stop(); // the call before goes on hold meanwhile
  const starting = callAudio.start("dev", "x");
  callAudio.release();
  assert.equal(contexts.length, 1);
  await starting;
  assert.ok(!ready.closed);
  callAudio.stop();
  assert.ok(ready.closed);

  callAudio.prepare();
  callAudio.release(); // refused
  assert.ok(contexts.at(-1).closed);
});
