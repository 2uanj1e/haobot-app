// `pnpm test`
import assert from "node:assert/strict";
import test from "node:test";
import { callProblem, deviceHealth, mendPath, sendState } from "../src/lib/devices.ts";

// card is one that works, with changes.
const card = ({ modem, health, voice, ...change } = {}) => ({
  id: "one",
  online: true,
  connected: true,
  enabled: true,
  smsReady: true,
  modem: { sim: "READY", functionality: 1, registered: true, ...modem },
  health: { level: "ok", summary: "", suspended: false, pingFailures: 0, ...health },
  voice: { state: "ok", line: "host", using: "host", detail: "", ...voice },
  ...change,
});

test("names what is wrong with a card, and whether it can text and call", () => {
  for (const [change, tone, label, texts, calls] of [
    [{}, "ok", "正常", true, true],
    [{ online: false, connected: false }, "muted", "没找到模组", false, false],
    [{ connected: false }, "bad", "模组断开了", false, false],
    [{ enabled: false }, "muted", "已停用", false, false],
    [{ modem: { sim: "SIM PIN" } }, "bad", "需要 PIN", false, false],
    [{ modem: { sim: "SIM PUK" } }, "bad", "需要 PUK", false, false],
    [{ modem: { sim: "NOT INSERTED" } }, "bad", "未插卡", false, false],
    [{ smsReady: false }, "warn", "准备中", false, true],
    [{ modem: { functionality: 4 } }, "bad", "飞行模式", false, false],
    [{ modem: { registered: false } }, "bad", "无服务", true, false],
    [{ health: { level: "bad", suspended: true } }, "bad", "自动修不好", true, true],
    [{ health: { level: "bad", pingFailures: 2 } }, "bad", "模组没反应", true, true],
    [{ health: { level: "bad" } }, "bad", "短信收发不正常", true, true],
    [{ health: { level: "warn", summary: "模组反应慢" } }, "warn", "模组反应慢", true, true],
    [{ voice: { state: "down" } }, "bad", "接不到电话", false, false],
    [{ voice: { state: "starting" } }, "warn", "准备中", false, false],
    [{ voice: { state: "switching" } }, "info", "切换中", false, false],
    [{ voice: { using: "module", line: "module", state: "down" } }, "bad", "接不到电话", false, true],
    [{ modem: { registered: false }, voice: { state: "down" } }, "bad", "无服务", false, false],
    [{ voice: { using: "module" } }, "ok", "正常", true, true],
    [{ connected: false, voice: { state: "switching" } }, "info", "切换中", false, false],
    [{ modem: { sim: "SIM PIN" }, voice: { state: "switching" } }, "bad", "需要 PIN", false, false],
    [{ modem: { registered: false }, voice: { state: "switching" } }, "info", "切换中", false, false],
  ]) {
    const d = card(change);
    const about = JSON.stringify(change);
    assert.deepEqual(deviceHealth(d), { tone, label }, about);
    assert.equal(sendState(d).ok, texts, about);
    assert.equal(callProblem(d) === "", calls, about);
  }
  assert.equal(mendPath(card({ voice: { state: "down" } })), "/device?d=one&tab=calls");
  assert.equal(mendPath(card({ modem: { sim: "SIM PIN" }, voice: { state: "down" } })), "/device?d=one");
  assert.equal(sendState(card({ modem: { registered: false }, voice: { state: "down" } })).reason, "无服务");
  assert.ok(callProblem(undefined));
  assert.ok(sendState(undefined).reason);
});
