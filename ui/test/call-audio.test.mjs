// Runs src/lib/callAudio.ts with stand-ins for the browser: `pnpm test`.
import assert from "node:assert/strict";
import test from "node:test";

const opus = "audio-format:opus";
let nodes = {};
let sockets = [];
let codecs = [];

class Context {
  audioWorklet = { addModule: async () => {} };
  sampleRate = 48000;
  destination = {};
  resume = async () => {};
  close = async () => {};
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
globalThis.window = { isSecureContext: true };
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
