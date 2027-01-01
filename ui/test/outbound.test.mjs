import assert from "node:assert/strict";
import test from "node:test";
import { greetingLine, greetingStatus, queueAlert, queueProgress, queueRequest, redialProgress } from "../src/lib/outbound.ts";

test("redial only shows unanswered outgoing legs and never assumes a retry cap", () => {
  const redial = { attempt: 67 };
  for (const state of ["dialing", "alerting"]) {
    assert.equal(redialProgress({ state, redial }), "自动重拨 · 第 67 次");
    assert.equal(redialProgress({ state, redial: { ...redial, nextAt: "2026-12-25T01:02:03Z" } }), "第 67 次没打通，马上再拨");
    assert.equal(redialProgress({ state }), "");
    assert.equal(redialProgress({ state, redial, incoming: true }), "");
  }
  for (const state of ["active", "held", "waiting", "incoming"]) assert.equal(redialProgress({ state, redial }), "");
});

test("only an active wait is silent, and each exit tells the owner to take over", () => {
  for (const queue of [undefined, { state: "starting" }, { state: "waiting", presses: 4 }]) assert.equal(queueAlert(queue), "");
  assert.match(queueAlert({ state: "human" }), /可能已接通人工客服/);
  for (const state of ["attention", "error", "timeout", "unknown"]) assert.match(queueAlert({ state }), /没法继续等了，请接手/);
  assert.match(queueProgress({ state: "waiting", presses: 3, lastKey: "#" }), /3 次，最近按了 #/);
  assert.equal(queueProgress({ state: "waiting", presses: 0 }), "AI 正在帮你排队");
});

test("only an explicit opt-in per supported queue can request the fixed line", () => {
  assert.equal(greetingLine, "您好，我是机主的电话助手，正在通知本人接听，请稍等一下。");
  for (const supported of [false, undefined, true]) {
    assert.deepEqual(queueRequest(true, supported, true), supported
      ? { enabled: false, queueRevision: 0 } : { enabled: false });
    assert.deepEqual(queueRequest(false, supported, false), supported
      ? { enabled: true, speakOnHuman: false, queueRevision: 0 } : { enabled: true });
    assert.deepEqual(queueRequest(false, supported, true), supported
      ? { enabled: true, speakOnHuman: true, queueRevision: 0 } : { enabled: true });
  }
  for (const greeting of [undefined, "off", "unknown"]) assert.equal(greetingStatus({ greeting }), "");
  for (const greeting of ["armed", "playing", "played", "interrupted"]) assert.ok(greetingStatus({ greeting }));
});

test("start and takeover keep the current gateway revision and never advance it optimistically", () => {
  const delayed = queueRequest(false, true, true, 7);
  assert.deepEqual(delayed, { enabled: true, speakOnHuman: true, queueRevision: 7 });
  assert.deepEqual(queueRequest(true, true, false, 7), { enabled: false, queueRevision: 7 });
  assert.equal(queueRequest(false, true, false, 8).queueRevision, 8);
  assert.equal(delayed.queueRevision, 7);
  for (const old of [false, undefined]) {
    assert.deepEqual(queueRequest(true, old, true, 9), { enabled: false });
    assert.deepEqual(queueRequest(false, old, true, 9), { enabled: true });
  }
});
