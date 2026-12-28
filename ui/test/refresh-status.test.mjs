import assert from "node:assert/strict";
import test from "node:test";
import { QueryClient, QueryObserver, focusManager } from "@tanstack/react-query";
import { refreshStatus } from "../src/lib/refreshStatus.ts";

const settle = () => new Promise((r) => setTimeout(r, 5));

// watch shows the status on a page; its requests stay open until answered.
function watch(t, options = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, ...options } } });
  const requests = [];
  const seen = [];
  const queryFn = () => new Promise((resolve, reject) => requests.push({ resolve, reject }));
  const stop = new QueryObserver(qc, { queryKey: ["status"], queryFn }).subscribe(({ data }) => data && seen.push(data));
  t.after(() => (stop(), qc.clear()));
  const answer = async (i, data) => (requests[i].resolve(data), settle());
  return { qc, requests, seen, answer };
}

test("events do not cancel a slow status, and one more is read for all of them", async (t) => {
  const { qc, requests, seen, answer } = watch(t);
  await answer(0, "idle");
  refreshStatus(qc);
  for (let i = 0; i < 3; i++) refreshStatus(qc);
  assert.equal(requests.length, 2);
  await answer(1, "ringing");
  assert.equal(seen.at(-1), "ringing");
  assert.equal(requests.length, 3, "for what changed since");
  let read = false;
  refreshStatus(qc).then(() => (read = true)); // while that one is under way
  await answer(2, "talking");
  assert.equal(read, false);
  assert.equal(requests.length, 4);
  await answer(3, "over");
  assert.equal(seen.at(-1), "over");
  assert.equal(read, true);
  assert.equal(requests.length, 4);
});

test("an event before the first status, or as the page reads it anew itself, is not lost", async (t) => {
  const { qc, requests, seen, answer } = watch(t);
  refreshStatus(qc);
  await answer(0, "one");
  assert.equal(requests.length, 2);
  refreshStatus(qc);
  qc.invalidateQueries({ queryKey: ["status"] }); // after a click
  assert.equal(requests.length, 3);
  await answer(1, "cancelled");
  await answer(2, "three");
  assert.equal(seen.includes("cancelled"), false);
  assert.equal(seen.at(-1), "three");
  assert.equal(requests.length, 3);
});

test("an event does not wait for the next try after a failure, nor for a hidden page to be looked at", async (t) => {
  focusManager.setFocused(false);
  t.after(() => focusManager.setFocused(undefined));
  for (const retryDelay of [1, 500]) {
    const { qc, requests, seen, answer } = watch(t, { retry: 2, retryDelay });
    await answer(0, "idle");
    refreshStatus(qc);
    requests[1].reject(new Error("offline"));
    await settle();
    assert.equal(requests.length, 2);
    refreshStatus(qc);
    assert.equal(requests.length, 3);
    await answer(2, "ringing");
    assert.equal(seen.at(-1), "ringing");
  }
});
