// `pnpm test`
import assert from "node:assert/strict";
import test from "node:test";
import { peerKey, splitLinks } from "../src/lib/sms.ts";

test("peerKey finds the conversation however the number is written", () => {
  for (const written of ["13900000003", "139 0000 0003", "139-0000-0003", "+86 139 0000 0003", "008613900000003", "8613900000003"]) {
    assert.equal(peerKey(written), "13900000003");
  }
  assert.equal(peerKey("(020) 1234-5678"), "02012345678");
  assert.equal(peerKey("+862012345678"), "+862012345678"); // the gateway only shortens mobile numbers
  assert.equal(peerKey("+1 415 555 0100"), "+14155550100");
  assert.equal(peerKey("95555"), "95555");
});

test("splitLinks finds the web addresses of a message", () => {
  assert.deepEqual(splitLinks("没有网址"), [{ text: "没有网址" }]);
  assert.deepEqual(splitLinks("点 https://example.com/a?b=1，明天到期"), [{ text: "点 " }, { text: "https://example.com/a?b=1", url: true }, { text: "，明天到期" }]);
  assert.deepEqual(splitLinks("(see http://example.com/x)."), [{ text: "(see " }, { text: "http://example.com/x", url: true }, { text: ")." }]);
  assert.deepEqual(splitLinks("https://a.example https://b.example"), [{ text: "https://a.example", url: true }, { text: " " }, { text: "https://b.example", url: true }]);
  assert.deepEqual(splitLinks("example.com/a javascript:alert(1) http://"), [{ text: "example.com/a javascript:alert(1) http://" }]);
});
