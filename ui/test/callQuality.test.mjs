// `pnpm test`
import assert from "node:assert/strict";
import test from "node:test";
import { ArrivalMeter, reception } from "../src/lib/callQuality.ts";

test("says whose signal is bad", () => {
  for (const [q, link, bars, note] of [
    [undefined, undefined, undefined, undefined],
    [undefined, "good", undefined, undefined],
    [undefined, "fair", 2, "你这边信号不稳"],
    [{ line: "good" }, "good", 4, ""],
    [{ line: "good", phone: "poor" }, "fair", 1, "你这边信号很差"],
    [{ line: "fair", side: "peer" }, "good", 2, "对方信号不稳"],
    [{ line: "poor", side: "home" }, undefined, 1, "家里网关信号很差"],
    [{ line: "poor" }, undefined, 1, "线路信号很差"],
    [{ line: "fair", side: "peer" }, "poor", 1, "你这边和对方信号都不好"],
    [{ line: "good", side: "peer", gone: true }, "poor", 0, "听不到对方了，对方可能已断线"],
    [{ side: "home", gone: true }, undefined, 0, "听不到对方了，家里网关信号很差"],
    [{ gone: true }, undefined, 0, "听不到对方了，电话可能已断"],
  ]) {
    const r = reception(q, link, "你这边");
    assert.deepEqual([r?.bars, r?.note], [bars, note], JSON.stringify([q, link]));
  }
});

let m;
let now = 5000;
// seconds of voice, the last `stop` ms of each held up and then there at once
const run = (n, stop = 0) =>
  Array.from({ length: n }, () => {
    for (let i = 0; i < (1000 - stop) / 20; i++) m.frame((now += 20));
    now += stop;
    for (let i = 0; i < stop / 20; i++) m.frame(now);
    return m.level(now);
  });

test("one bad moment does not show, several do", () => {
  for (const before of [0, 1, 2, 10])
    for (const stop of [300, 600, 960]) {
      m = new ArrivalMeter();
      const levels = [...run(before), ...run(1, stop), ...run(15)];
      assert.ok(levels.every((l) => !l || l === "good") && levels.at(-1) === "good", `${stop} ms after ${before} s: ${levels}`);
    }
  m = new ArrivalMeter();
  run(6);
  assert.ok(Array.from({ length: 4 }, () => [...run(1, 500), ...run(1)]).flat().includes("poor"));
  m = new ArrivalMeter();
  const stops = Array.from({ length: 4 }, () => ((now += 2500), run(6))).flat();
  assert.ok(stops.includes("poor"), "longer stops, now and then");
  m = new ArrivalMeter();
  assert.equal(run(7, 500).at(-1), "poor", "from the start");
});

test("grades how the voice arrives", () => {
  m = new ArrivalMeter();
  assert.deepEqual(run(5), [undefined, undefined, "good", "good", "good"]);
  assert.ok(run(10, 180).every((l) => l === "good"), "a short wait is not heard");
  assert.equal(run(6, 500).at(-1), "poor");
  const rising = run(20);
  assert.equal(rising[8], "poor");
  assert.equal(rising.at(-1), "good");
  assert.equal(m.level(now + 2000), "good");
  assert.equal(m.level(now + 4000), "poor", "nothing comes at all");
});
