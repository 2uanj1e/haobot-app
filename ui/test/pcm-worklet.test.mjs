// Runs public/pcm-worklet.js outside a browser: `pnpm test`.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(new URL("../public/pcm-worklet.js", import.meta.url), "utf8");

// load gives the processors as a context of that sample rate has them.
function load(sampleRate) {
  const processors = {};
  class AudioWorkletProcessor {
    constructor() {
      this.sent = [];
      this.port = { postMessage: (data) => this.sent.push(new Int16Array(data)) };
    }
  }
  new Function("sampleRate", "AudioWorkletProcessor", "registerProcessor", source)(sampleRate, AudioWorkletProcessor, (name, c) => (processors[name] = c));
  return processors;
}

// 440 Hz, which every call carries, and 6 kHz, which one at 8 kHz cannot.
const twoTones = (rate, seconds, high = rate > 12000) =>
  Float32Array.from({ length: rate * seconds }, (_, i) => {
    const at = (2 * Math.PI * i) / rate;
    return 0.4 * Math.sin(440 * at) + (high ? 0.3 * Math.sin(6000 * at) : 0);
  });

const level = (x, hz, rate) => {
  let re = 0;
  let im = 0;
  x.forEach((v, i) => {
    const at = (2 * Math.PI * hz * i) / rate;
    re += v * Math.cos(at);
    im += v * Math.sin(at);
  });
  return (2 * Math.hypot(re, im)) / x.length;
};

const near = (got, want, by, what) => assert.ok(Math.abs(got - want) <= by, `${what}: ${got.toFixed(4)}, want ${want}`);

// play posts frames at the pace of a call and returns what comes out.
function play(player, frames, sampleRate) {
  const heard = [];
  let due = 0;
  for (const f of frames) {
    player.port.onmessage({ data: f instanceof Float32Array ? f : f.buffer });
    for (due += sampleRate / 50; due >= 128; due -= 128) {
      const out = new Float32Array(128);
      player.process([], [[out]]);
      heard.push(...out);
    }
  }
  return heard;
}

const cut = (x, size) => Array.from({ length: x.length / size }, (_, i) => Int16Array.from(x.subarray(i * size, (i + 1) * size), (v) => v * 32767));

// Opus is 48 kHz: the browser's decoder gives floats, its encoder takes PCM.
const decoded = (x) => Array.from({ length: x.length / 960 }, (_, i) => x.slice(i * 960, (i + 1) * 960));

for (const sampleRate of [48000, 44100, 24000]) {
  for (const rate of [8000, 16000, 48000]) {
    test(`plays ${rate} Hz at ${sampleRate}`, () => {
      const player = new (load(sampleRate)["pcm-player"])();
      const heard = play(player, rate === 48000 ? decoded(twoTones(rate, 2)) : cut(twoTones(rate, 2), rate / 50), sampleRate).slice(sampleRate / 2, sampleRate * 1.5);
      near(level(heard, 440, sampleRate), 0.4, 0.02, "440 Hz");
      near(level(heard, 6000, sampleRate), rate > 8000 ? 0.3 : 0, 0.02, "6 kHz");
      // A wrong rate would put it an octave off; the image of 440 Hz at 8 kHz is 7560.
      for (const hz of [220, 880, 7560]) near(level(heard, hz, sampleRate), 0, 0.002, `${hz} Hz`);
      assert.ok(Math.max(...heard.slice(1).map((v, i) => Math.abs(v - heard[i]))) < 0.6, "a jump between frames");
    });

    test(`records ${rate} Hz from ${sampleRate}`, () => {
      const recorder = new (load(sampleRate)["pcm-recorder"])();
      if (rate !== 8000) recorder.port.onmessage({ data: rate });
      const mic = twoTones(sampleRate, 2);
      for (let i = 0; i + 128 <= mic.length; i += 128) recorder.process([[mic.subarray(i, i + 128)]]);
      assert.ok(recorder.sent.length >= 99 && recorder.sent.length <= 100, `${recorder.sent.length} frames`);
      assert.ok(recorder.sent.every((f) => f.length === rate / 50));
      const said = recorder.sent.slice(10, 60).flatMap((f) => Array.from(f, (v) => v / 32768));
      near(level(said, 440, rate), 0.4, 0.02, "440 Hz");
      // 6 kHz goes along above 8 kHz; there it is gone, not turned into 2 kHz.
      if (rate > 8000) near(level(said, 6000, rate), 0.3, 0.02, "6 kHz");
      else near(level(said, 2000, rate), 0, 0.002, "2 kHz");
    });
  }
}

test("goes on when the rate changes", () => {
  const { "pcm-player": Player, "pcm-recorder": Recorder } = load(48000);
  const heard = play(new Player(), [...cut(twoTones(8000, 1), 160), ...cut(twoTones(16000, 1), 320), ...decoded(twoTones(48000, 1))], 48000);
  near(level(heard.slice(20000, 40000), 440, 48000), 0.4, 0.02, "440 Hz before");
  near(level(heard.slice(60000, 90000), 440, 48000), 0.4, 0.02, "440 Hz after");
  near(level(heard.slice(60000, 90000), 6000, 48000), 0.3, 0.02, "6 kHz after");
  near(level(heard.slice(108000, 138000), 440, 48000), 0.4, 0.02, "440 Hz decoded");
  near(level(heard.slice(108000, 138000), 6000, 48000), 0.3, 0.02, "6 kHz decoded");
  const recorder = new Recorder();
  const mic = twoTones(48000, 1);
  for (let i = 0; i + 128 <= mic.length; i += 128) {
    if (i === 128 * 100) recorder.port.onmessage({ data: 16000 });
    recorder.process([[mic.subarray(i, i + 128)]]);
  }
  const sizes = recorder.sent.map((f) => f.length);
  assert.ok(sizes[0] === 160 && sizes.at(-1) === 320 && sizes.join().split("160,320").length === 2, sizes.join());
});

test("a stall fades out and starts again", () => {
  const player = new (load(48000)["pcm-player"])();
  const frames = cut(twoTones(16000, 1), 320);
  play(player, frames.slice(0, 20), 48000);
  const silence = [];
  for (let i = 0; i < 100; i++) {
    const out = new Float32Array(128);
    player.process([], [[out]]);
    silence.push(...out);
  }
  assert.ok(silence.slice(-1000).every((v) => v === 0));
  assert.ok(level(play(player, frames.slice(20), 48000).slice(-9600), 440, 48000) > 0.38);
});

test("never lags more than 400 ms", () => {
  const player = new (load(48000)["pcm-player"])();
  for (const f of cut(twoTones(16000, 1), 320)) player.port.onmessage({ data: f.buffer });
  assert.ok(player.available() <= 48000 * 0.4, String(player.available()));
});
