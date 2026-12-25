// `pnpm test`
import assert from "node:assert/strict";
import test from "node:test";
import { soundLabel } from "../src/lib/format.ts";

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
