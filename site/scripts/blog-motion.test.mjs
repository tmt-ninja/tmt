import assert from "node:assert/strict";
import test from "node:test";
import journal from "../src/blog/motion/data/journal.json" with { type: "json" };

// Drive the real player by hand. Only the SVG nodes and visibility observer need stand-ins.
globalThis.matchMedia = () => ({ matches: false });
globalThis.IntersectionObserver = class {
  observe() {}
  unobserve() {}
};
globalThis.document = {
  addEventListener() {},
  createElementNS: () => ({
    style: {},
    append() {},
    setAttribute(name, value) {
      this[name] = value;
    },
  }),
};
const { animate } = await import("../src/blog/motion/tmt-animate.js");

for (const direction of ["older", "newer"]) {
  test(`the Journal cat pulls once for ${direction}, then leaves the handle alone`, () => {
    const cat = animate({ replaceChildren() {} }, journal);
    const grip = cat.parts.find((part) => part.n === "grip-1").node;
    const idle = grip.d;
    const [start, end] = journal.clips[direction];
    const half = (end - start) / journal.fps / 2;

    cat.start(direction, 0.08);
    cat.step(half);
    assert.notEqual(grip.d, idle);
    cat.step(half);
    assert.equal(grip.d, idle);
    cat.step(half);
    assert.equal(grip.d, idle);
    assert.equal(cat.clip, "rest");
    cat.remove();
  });
}
