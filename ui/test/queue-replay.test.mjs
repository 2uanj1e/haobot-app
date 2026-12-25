import assert from "node:assert/strict";
import test from "node:test";
import { parseQueueReplay, QueuePlayer } from "../src/lib/queueReplay.ts";
import { startRingtone, stopRingtone, pauseRingtone } from "../src/lib/ringtone.ts";
import { api } from "../src/lib/api.ts";

const wav = btoa("RIFF0000WAVE");
let connected, stopped, closed, resolveDecode;
let lastContext;
class Context {
  constructor() { lastContext = this; }
  destination = {};
  createBufferSource() {
    return {
      connect(target) { connected = target; },
      start() {}, stop() { stopped++; }, disconnect() { connected = null; },
    };
  }
  resume() { this.resumes = (this.resumes || 0) + 1; return Promise.resolve(); }
  suspend() { return Promise.resolve(); }
  close() { closed++; return Promise.resolve(); }
  decodeAudioData() { return new Promise((resolve) => { resolveDecode = (seconds = 7) => resolve({ numberOfChannels: 1, duration: seconds }); }); }
}
globalThis.AudioContext = Context;

test("a private POST uses no browser cache and permits cancellation", async () => {
  const controller = new AbortController();
  globalThis.fetch = async (path, request) => {
    assert.equal(path, "/local");
    assert.equal(request.signal, controller.signal);
    assert.equal(request.credentials, "same-origin");
    assert.equal(request.method, "POST");
    assert.equal(request.cache, "no-store");
    assert.equal(request.redirect, "error");
    assert.equal(request.body, "{}");
    return new Response('{"text":"hello","audio":""}');
  };
  assert.deepEqual(await api.privatePost("/local", controller.signal), { text: "hello", audio: "" });
});

test("clip parsing accepts text or mono audio alone and bounds retained data", () => {
  assert.deepEqual(parseQueueReplay({ text: "  hello " }), { text: "hello", audio: "" });
  assert.deepEqual(parseQueueReplay({ audio: wav }), { text: "", audio: wav });
  assert.deepEqual(parseQueueReplay({ text: "a".repeat(600), audio: "b".repeat(360000) }), { text: "a".repeat(500), audio: "" });
});

test("playback is local only, closes on stop and rechecks permission after asynchronous decode", async () => {
  let allowed = false;
  const permitted = () => allowed;
  const finished = () => assert.fail("obsolete replay completed");
  const player = new QueuePlayer();
  connected = null; stopped = closed = 0;
  assert.equal(await player.play(wav, permitted, finished), false);
  allowed = true;
  const stale = player.play(wav, permitted, finished);
  allowed = false; resolveDecode();
  assert.equal(await stale, false);
  assert.equal(connected, null);
  allowed = true;
  const aborted = player.play(wav, permitted, finished);
  player.stop(); resolveDecode();
  assert.equal(await aborted, false);
  assert.equal(connected, null);
  const malformed = player.play(wav, permitted, finished);
  resolveDecode(9);
  await assert.rejects(malformed);
  assert.equal(connected, null);
  const live = player.play(wav, permitted, finished);
  resolveDecode();
  assert.equal(await live, true);
  assert.equal(connected, lastContext.destination);
  player.stop(); player.stop();
  assert.equal(connected, null);
  assert.equal(stopped, 1);
  assert.equal(closed, 4);
});

test("alert repeats until takeover and does not restart after a paused call ends", () => {
  let tick, count = 0, clear = 0;
  globalThis.window = {
    setInterval(callback, frequency) {
      tick = callback; assert.equal(frequency, 5500); return 7;
    },
    clearInterval(id) { assert.equal(id, 7); clear++; },
  };
  Context.prototype.createOscillator = () => ({
    frequency: {}, connect(gain) { return gain; }, start() { count++; }, stop() {},
  });
  Context.prototype.createGain = () => ({ gain: { setValueAtTime() {}, linearRampToValueAtTime() {} }, connect() {} });
  startRingtone(5500);
  assert.equal(count, 4);
  for (let i = 0; i < 10; i++) tick();
  assert.equal(count, 44);
  const resume = pauseRingtone();
  tick();
  assert.equal(count, 44);
  resume(); tick();
  assert.equal(count, 48);
  const stale = pauseRingtone();
  stopRingtone();
  stale(); tick();
  assert.equal(lastContext.resumes, 1);
  assert.equal(clear, 1);
  assert.equal(count, 48);
});
