import assert from "node:assert/strict";
import test from "node:test";
import { cardTaken, hasSound, heldLegs, inTheWay, isMine, leave, makeWay, phoneTalks, shouldFollow, shownLeg, takeableLegs } from "../src/lib/callFocus.ts";

const leg = (id, generation, state, ai = false) => ({ d: { id, assistant: { active: ai } }, c: { generation, state } });
const onPhone = (id, generation, state) => ({ d: { id, assistant: { active: false } }, c: { generation, state, onPhone: true } });
const live = { phase: "live", deviceId: "card2", generation: "web", had: ["first", "web"] };
const none = { phase: "idle", deviceId: "", generation: "", had: [] };
const stopped = { ...live, phase: "idle", generation: "" }; // as callAudio.stop leaves it

test("a call on another device never takes this page's sound", () => {
  const phone = leg("card1", "iphone", "active");
  const own = leg("card2", "web", "active");
  assert.equal(shownLeg([phone, own], live), own);
  assert.equal(shouldFollow([phone, own], own, live), false);
  // Not even when it is the only one still connected.
  const held = leg("card2", "web", "held");
  assert.equal(shownLeg([phone, held], live), held);
  assert.equal(shouldFollow([phone, held], phone, live), false);
  assert.equal(shownLeg([leg("card1", "ai", "active", true), phone], none), phone);
});

test("the sound follows the call the line resumes on the same card", () => {
  const first = leg("card2", "first", "active");
  for (const phase of ["live", "error"]) {
    assert.equal(shouldFollow([first], first, { ...live, phase }), true);
    assert.equal(shouldFollow([first, leg("card2", "web", "held")], first, { ...live, phase }), true);
  }
  assert.equal(shouldFollow([first], first, { ...live, phase: "connecting" }), false);
  assert.equal(shouldFollow([first], first, { ...live, generation: "first" }), false);
  assert.equal(shouldFollow([first], first, { ...live, generation: "" }), false, "a dial not in the status yet");
  assert.equal(shouldFollow([leg("card2", "first", "held")], undefined, live), false);
});

test("the sound outlives its call while another one waits on hold", () => {
  assert.equal(hasSound([leg("card2", "first", "held")], live), true);
  assert.equal(hasSound([leg("card2", "web", "held")], live), false);
  assert.equal(hasSound([leg("card1", "first", "held")], live), false);
  assert.equal(hasSound([], live), false);
});

test("only a call this page can hold or end is in the way of answering", () => {
  const ringing = leg("card1", "new", "incoming");
  assert.equal(inTheWay(ringing, leg("card2", "iphone", "active"), none), false);
  assert.equal(inTheWay(ringing, onPhone("card1", "iphone", "active"), none), false);
  assert.equal(inTheWay(ringing, leg("card2", "web", "active"), live), true);
  assert.equal(inTheWay(ringing, leg("card2", "ai", "active", true), none), true);
  assert.equal(inTheWay(ringing, leg("card1", "iphone", "active"), none), true);
});

test("the page's own call on hold stays in reach while an iPhone or the assistant talks", () => {
  const own = leg("card2", "web", "held");
  for (const other of [onPhone("card1", "p", "active"), onPhone("card1", "p", "held"), leg("card1", "ai", "active", true)]) {
    assert.equal(shownLeg([other, own], stopped), own);
    // Nobody may hold, resume or end the other one here.
    assert.deepEqual(heldLegs([other, own], own), []);
  }
  // Without a call of its own the page shows what goes on, first what it can act on.
  const phone = onPhone("card1", "p", "active");
  const ai = leg("card2", "ai", "active", true);
  assert.equal(shownLeg([phone], none), phone);
  assert.equal(shownLeg([phone, ai], none), ai);
  const left = leg("card2", "x", "held"); // by a page closed since
  assert.equal(shownLeg([phone, left], none), left);
  assert.equal(shownLeg([onPhone("card1", "p", "held")], none)?.c.generation, "p");
});

test("the call the line resumes is shown while an iPhone talks on another card", () => {
  const phone = onPhone("card1", "p", "active");
  const first = leg("card2", "first", "active");
  for (const audio of [live, { ...live, phase: "error" }, stopped]) {
    assert.equal(shownLeg([phone, first], audio), first);
    assert.equal(shouldFollow([phone, first], first, audio), true);
  }
  // Nor does another page's call come before it, or one of its own elsewhere.
  assert.equal(shownLeg([leg("card1", "other", "active"), first], live), first);
  const audio = { ...live, had: ["third", "first", "web"] };
  assert.equal(shownLeg([leg("card1", "third", "active"), first], audio), first);
  assert.equal(shownLeg([leg("card1", "other", "active"), leg("card3", "third", "active")], audio)?.c.generation, "third");
});

test("every call on hold is listed, except an iPhone's", () => {
  const first = leg("card2", "first", "held");
  const other = leg("card1", "other", "held");
  const now = leg("card1", "web", "active");
  const audio = { ...live, deviceId: "card1" };
  assert.equal(shownLeg([other, now, first], audio), now);
  assert.deepEqual(heldLegs([other, now, first], now), [other, first]);
  assert.deepEqual(heldLegs([onPhone("card1", "p", "held"), first, leg("card1", "x", "waiting")], undefined), [first]);
  // With nobody talking, the one heard last is at hand.
  const web = leg("card1", "web", "held");
  assert.equal(shownLeg([first, web], stopped), web);
  assert.deepEqual(heldLegs([first, web], web), [first]);
  assert.equal(isMine(live, other), false, "another page's call has no sound here");
});

test("the sound never follows a call that somebody else answered", () => {
  const taken = [onPhone("card2", "x", "active"), leg("card2", "x", "active"), leg("card2", "x", "active", true)];
  for (const x of taken) {
    for (const phase of ["live", "error"]) {
      assert.equal(shouldFollow([x], x, { ...live, phase }), false);
      assert.equal(hasSound([x], { ...live, phase }), false, "the microphone is freed");
      assert.equal(hasSound([leg("card2", "web", "held"), x], { ...live, phase }), false);
    }
    assert.equal(shouldFollow([x], x, stopped), false);
  }
  assert.equal(hasSound([leg("card2", "x", "waiting")], live), false);
  // A call of its own that an iPhone or the assistant has now is not one any more.
  const audio = { ...live, had: ["first", "web", "x"] };
  assert.equal(shouldFollow(taken.slice(0, 1), taken[0], audio), false);
  assert.equal(shouldFollow(taken.slice(2), taken[2], audio), false);
  assert.equal(hasSound([onPhone("card2", "web", "active")], live), false);
});

test("the sound comes back with a call that somebody else put on hold", () => {
  const own = leg("card2", "web", "active");
  assert.equal(shouldFollow([own], own, stopped), true);
  assert.equal(shouldFollow([own], own, { ...stopped, deviceId: "card1" }), true);
  assert.equal(shouldFollow([own], own, { ...none, had: live.had }), false, "after a reload browsers want a click");
  assert.equal(shouldFollow([leg("card2", "web", "held")], leg("card2", "web", "held"), stopped), false);
});

test("a status from before the page's own action moves no sound", () => {
  // Just switched to the first call; the status still has the other one talking.
  const before = [leg("card2", "first", "held"), leg("card2", "web", "active")];
  const audio = { ...live, generation: "first", had: ["web", "first"] };
  assert.equal(shouldFollow(before, before[1], audio), true);
  assert.equal(shouldFollow(before, before[1], audio, true), false);
  assert.equal(hasSound(before, audio), true);
});

test("listening to the assistant is sound too, until somebody takes over", () => {
  const audio = { ...none, phase: "live", deviceId: "card2", generation: "x" };
  assert.equal(hasSound([leg("card2", "x", "active", true)], audio), true);
  assert.equal(hasSound([leg("card2", "x", "active")], { ...audio, had: ["x"] }), true);
  assert.equal(hasSound([leg("card2", "x", "active")], audio), false);
  assert.equal(hasSound([onPhone("card2", "x", "active")], { ...audio, had: ["x"] }), false);
});

test("the assistant's call can be taken over while the page's own is on hold", () => {
  const own = leg("card2", "web", "held");
  const ai = leg("card1", "ai", "active", true);
  assert.deepEqual(takeableLegs([ai, own, onPhone("card3", "p", "active")], own), [ai]);
  assert.deepEqual(takeableLegs([ai], ai), []);
  for (const id of ["card1", "card2"]) {
    const lost = { d: { id, assistant: { active: false } }, c: { generation: "lost", state: "active", unowned: true } };
    assert.deepEqual(takeableLegs([lost, own, leg("card3", "another page", "active")], own), [lost], "one the assistant lost");
  }
  const talking = leg("card2", "web", "active");
  assert.deepEqual(takeableLegs([ai, talking], talking), [], "one conversation at a time");
});

test("the assistant has one call of a card, not the one on hold there", () => {
  const d = { id: "card2", assistant: { active: true, recordId: 7 } };
  const own = { d, c: { generation: "web", state: "held", recordId: 6 } };
  const ai = { d, c: { generation: "ai", state: "active", recordId: 7 } };
  assert.equal(shownLeg([ai, own], stopped), own);
  assert.equal(isMine({ ...live, had: ["ai"] }, ai), false);
});

test("a call that would put an iPhone's on hold is neither answered nor resumed", () => {
  const card = (state, more) => {
    const d = { id: "card1", assistant: { active: !!more.ai, recordId: 1 }, calls: [{ generation: "p", state: "active", recordId: 1, ...more }, { generation: "x", state, recordId: 2 }] };
    return { d, c: d.calls[1] };
  };
  assert.equal(phoneTalks(card("waiting", { onPhone: true })), true);
  assert.equal(cardTaken(card("held", { onPhone: true })), true);
  assert.equal(phoneTalks(card("waiting", { onPhone: true, state: "held" })), false);
  assert.equal(phoneTalks(card("waiting", { ai: true })), false, "the assistant's may give way to the owner");
  assert.equal(cardTaken(card("held", { ai: true })), true);
  assert.equal(cardTaken(card("held", {})), false);
  const { d, c } = card("waiting", { onPhone: true, state: "held" });
  assert.equal(inTheWay({ d, c }, { d, c: d.calls[0] }, live), false);
});

test("the page's own call is in the way even before its sound is back", () => {
  const ringing = leg("card1", "new", "incoming");
  const reloaded = { ...none, had: ["web"] };
  assert.equal(inTheWay(ringing, leg("card2", "web", "active"), reloaded), true);
  assert.equal(inTheWay(ringing, leg("card2", "web", "held"), reloaded), false);
});

test("the call put on hold comes back when the other one is refused", async () => {
  for (const [status, want] of [[422, ["hold", "connect", "resume"]], [503, ["hold", "connect", "resume"]], [0, ["hold", "connect"]], [502, ["hold", "connect"]]]) {
    const did = [];
    const connect = async () => {
      did.push("connect");
      throw Object.assign(new Error("no"), { status });
    };
    await assert.rejects(makeWay(async (held) => did.push(held ? "hold" : "resume"), connect, assert.fail), /no/);
    assert.deepEqual(did, want);
  }
  // Nothing was held, so nothing is connected or resumed.
  await assert.rejects(makeWay(async () => { throw new Error("busy"); }, assert.fail, assert.fail), /busy/);
  // The first call ended a moment ago: the other one is connected all the same.
  const over = Object.assign(new Error("通话已变化，请刷新后重试"), { status: 422 });
  assert.equal(await leave(async () => { throw over; }), false);
  assert.equal(await leave(async () => {}), true);
  for (const connect of [async () => {}, async () => { throw Object.assign(new Error("no"), { status: 422 }); }]) {
    const did = [];
    const hold = async (held) => { did.push(held ? "hold" : "resume"); throw over; };
    await makeWay(hold, () => { did.push("connect"); return connect(); }, assert.fail).catch((e) => assert.equal(e.message, "no"));
    assert.deepEqual(did, ["hold", "connect"]);
  }
  const failed = [];
  const hold = async (held) => { if (!held) throw new Error("gone"); };
  await assert.rejects(makeWay(hold, async () => { throw Object.assign(new Error("no"), { status: 422 }); }, (e) => failed.push(e.message)), /no/);
  assert.deepEqual(failed, ["gone"]);
});
