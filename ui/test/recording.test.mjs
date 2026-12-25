import assert from "node:assert/strict";
import test from "node:test";
import { playTime, recordingLength } from "../src/lib/recording.ts";

const wav = (rate, bytes) => {
  const b = Buffer.alloc(44);
  b.write("RIFF", 0);
  b.write("WAVEfmt ", 8);
  b.writeUInt32LE(rate, 24);
  b.writeUInt32LE(2 * rate, 28);
  b.write("data", 36);
  b.writeUInt32LE(bytes, 40);
  return b;
};

const answer = (t, status, body) => t.mock.method(globalThis, "fetch", async () => new Response(body, { status }));

test("reads the length of both rates", async (t) => {
  const fetch = answer(t, 206, wav(8000, 16000 * 90));
  assert.equal(await recordingLength(7), 90);
  assert.equal(fetch.mock.calls[0].arguments[0], "/api/calls/7/recording");
  assert.equal(fetch.mock.calls[0].arguments[1].headers.Range, "bytes=0-43");
  answer(t, 206, wav(16000, 32000 * 90));
  assert.equal(await recordingLength(7), 90);
});

test("anything else is no length", async (t) => {
  for (const [status, body] of [[200, wav(8000, 16000)], [404, "gone"], [206, "short"], [206, Buffer.alloc(44)]]) {
    answer(t, status, body);
    await assert.rejects(recordingLength(7));
  }
});

test("writes it as a player does", () => {
  assert.deepEqual([0, 5.4, 59.6, 125, 3725].map(playTime), ["0:00", "0:05", "0:59", "2:05", "1:02:05"]);
});
