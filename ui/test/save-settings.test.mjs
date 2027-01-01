import assert from "node:assert/strict";
import test from "node:test";
import { QueryClient } from "@tanstack/react-query";
import { saveSettings } from "../src/lib/saveSettings.ts";

const settle = () => new Promise((r) => setTimeout(r, 5));

// gateway keeps settings as it does: it takes them whole.
function gateway(t, stored) {
  const qc = new QueryClient();
  t.after(() => qc.clear());
  const sent = [];
  const query = { queryKey: ["settings"], queryFn: async () => ({ ...gate.stored }) };
  const gate = {
    stored,
    sent,
    shown: () => qc.getQueryData(["settings"]),
    save: (change, answer = async () => {}) =>
      saveSettings(qc, query, async (saved) => {
        const next = { ...saved, ...change };
        sent.push(next);
        await answer();
        return (gate.stored = next);
      }),
  };
  return gate;
}

test("changes made quickly go one after the other, each on top of the one before", async (t) => {
  const gate = gateway(t, { sms: true, missed: true, ringing: false });
  let answer;
  const first = gate.save({ sms: false }, () => new Promise((r) => (answer = r)));
  const second = gate.save({ ringing: true });
  await settle();
  assert.equal(gate.sent.length, 1);
  answer();
  await Promise.all([first, second]);
  assert.deepEqual(gate.sent[1], { sms: false, missed: true, ringing: true });
  assert.deepEqual(gate.shown(), gate.stored);
});

test("what a phone saved in the meantime is kept", async (t) => {
  const gate = gateway(t, { voice: "Tina", greeting: "喂" });
  await gate.save({ voice: "Mia" });
  gate.stored = { ...gate.stored, greeting: "您好" };
  await gate.save({ voice: "Ryan" });
  assert.deepEqual(gate.stored, { voice: "Ryan", greeting: "您好" });
});

test("a change that fails is not sent again with the next one", async (t) => {
  const gate = gateway(t, { sms: true, missed: true });
  const failed = gate.save({ sms: false }, async () => {
    throw new Error("没存上");
  });
  const next = gate.save({ missed: false });
  await assert.rejects(failed, /没存上/);
  await next;
  assert.deepEqual(gate.stored, { sms: true, missed: false });
  assert.deepEqual(gate.shown(), gate.stored);
});
