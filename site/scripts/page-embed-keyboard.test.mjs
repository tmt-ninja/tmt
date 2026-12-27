import assert from "node:assert/strict";
import { test } from "node:test";
import { isPagesShortcut, isImeConfirmation } from "../src/components/page-embed/keyboard.ts";

test("IME Enter confirms text without submitting, including Safari's ending keydown", () => {
  assert.equal(isImeConfirmation({ isComposing: false, keyCode: 13 }, false), false);
  assert.equal(isImeConfirmation({ isComposing: true, keyCode: 13 }, false), true);
  assert.equal(isImeConfirmation({ isComposing: false, keyCode: 13 }, true), true);
  assert.equal(isImeConfirmation({ isComposing: false, keyCode: 229 }, false), true);
});

test("Pages shortcut ignores editable targets, composition, repeats and other modifiers", () => {
  const key = {
    code: "KeyC",
    altKey: false,
    shiftKey: false,
    ctrlKey: false,
    metaKey: false,
    repeat: false,
  };
  assert.equal(isPagesShortcut(key, false), true);
  assert.equal(isPagesShortcut(key, true), false);
  for (const change of [
    { repeat: true },
    { isComposing: true },
    { keyCode: 229 },
    { ctrlKey: true },
    { metaKey: true },
    { shiftKey: true },
    { altKey: true },
    { code: "KeyV" },
  ]) {
    assert.equal(isPagesShortcut({ ...key, ...change }, false), false);
  }
});
