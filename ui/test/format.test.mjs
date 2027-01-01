// `pnpm test`
import assert from "node:assert/strict";
import test from "node:test";
import { bareNumber, durationText, phoneNumber, shortTime, signal, soundLabel } from "../src/lib/format.ts";

test("names what a call's voice came in", () => {
  for (const [call, label] of [
    [{ codec: "EVS", rate: 32000 }, "EVS · 32 kHz"],
    [{ codec: "AMR-WB", rate: 16000 }, "AMR-WB · 16 kHz"],
    [{ codec: "AMR", rate: 8000 }, "AMR · 8 kHz"],
    [{ codec: "EVS" }, "EVS"], // nothing heard yet
    [{ rate: 8000 }, "8 kHz"], // a module's
    [{}, ""],
  ])
    assert.equal(soundLabel(call), label);
});

test("dates a list by the day it was", (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: new Date(2027, 0, 5, 9, 0) }); // a Tuesday
  for (const [at, text] of [
    [new Date(2027, 0, 5, 0, 5), "00:05"],
    [new Date(2027, 0, 4, 23, 59), "昨天"],
    [new Date(2027, 0, 3, 0, 1), "周日"],
    [new Date(2026, 11, 30, 23, 0), "周三"], // 6 days ago, last year
    [new Date(2026, 11, 29, 23, 0), "2026/12/29"],
    [new Date(2027, 0, 5, 9, 1), "09:01"], // a gateway clock slightly ahead
  ])
    assert.equal(shortTime(at.toISOString()), text);

  t.mock.timers.setTime(new Date(2026, 11, 28, 9, 0).getTime());
  assert.equal(shortTime(new Date(2026, 11, 21, 9, 0).toISOString()), "12月21日");
});

test("spaces a number the way it is read aloud", () => {
  for (const [raw, shown] of [
    ["13800138000", "138 0013 8000"],
    ["+86 138-0013-8000", "138 0013 8000"],
    ["8613800138000", "138 0013 8000"],
    ["0755-12345678", "0755 1234 5678"],
    ["(0755)1234567", "0755 123 4567"],
    ["01012345678", "010 1234 5678"],
    ["02112345678", "021 1234 5678"],
    ["4008123123", "400 812 3123"],
    ["8008101234", "800 810 1234"],
    ["95588", "95588"],
    ["106912345678", "106912345678"],
    ["+14155550123", "+14155550123"],
    ["中国移动", "中国移动"],
    ["", ""],
  ])
    assert.equal(phoneNumber(raw), shown);
});

test("compares numbers however they are written", () => {
  for (const [raw, bare] of [
    ["+86 138-0013-8000", "13800138000"],
    ["8613800138000", "13800138000"],
    ["+86 (0755) 1234 5678", "075512345678"],
    ["8675512345678", "8675512345678"], // no mobile number: 86 may be part of it
    ["+14155550123", "+14155550123"],
    ["95588", "95588"],
  ])
    assert.equal(bareNumber(raw), bare);
});

test("colours a signal only when it is weak", () => {
  for (const [m, bars, tone] of [
    [{ csq: 10 }, 2, "ok"],
    [{ csq: 9 }, 1, "warn"],
    [{ csq: 0 }, 0, "warn"],
    [{ csq: 99 }, 0, "muted"],
    [{ csq: 31, cell: { valid: true, rsrp: -105 } }, 2, "ok"],
    [{ csq: 31, cell: { valid: true, rsrp: -106 } }, 1, "warn"],
  ]) {
    const s = signal(m);
    assert.deepEqual([s.bars, s.tone], [bars, tone], JSON.stringify(m));
  }
});

test("says how long a call was", () => {
  for (const [seconds, text] of [
    [0, "0 秒"],
    [45, "45 秒"],
    [120, "2 分钟"],
    [133, "2 分 13 秒"],
    [4503, "1 小时 15 分"],
    [7200, "2 小时"],
  ])
    assert.equal(durationText(seconds), text);
});
