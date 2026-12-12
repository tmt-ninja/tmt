import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { blobSha, checkTranslations } from "./i18n-sync.mjs";

const languages = { "site/src/i18n/ja": "ja", "site/src/i18n/zh-hant": "zh-Hant" };

// A repository root with English and locale UI strings.
function fixture(files, run) {
  const root = mkdtempSync(join(tmpdir(), "i18n-sync-"));
  try {
    for (const [path, text] of Object.entries(files)) {
      mkdirSync(join(root, path, ".."), { recursive: true });
      writeFileSync(join(root, path), text);
    }
    return run(root);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
}

test("blobSha equals git hash-object, with no history needed", () => {
  for (const text of ["", "one line\n", "日本語のページ\n"]) {
    const expected = execFileSync("git", ["hash-object", "--stdin"], { input: text })
      .toString()
      .trim();
    assert.equal(blobSha(Buffer.from(text)), expected);
  }
});

const strings = (claim) => JSON.stringify({ $source: claim, home: { title: "ホーム" } });
const STRINGS_TS = "export const english = {};\n";

test("strings.json follows site/src/lang/strings.ts through its $source claim", () => {
  const sha = blobSha(Buffer.from(STRINGS_TS));
  const run = (json) =>
    fixture(
      { "site/src/lang/strings.ts": STRINGS_TS, "site/src/i18n/ja/strings.json": json },
      (root) => checkTranslations(root, languages),
    );
  const fresh = run(strings({ source: "site/src/lang/strings.ts", sourceRevision: sha }));
  assert.deepEqual([fresh.errors, fresh.stale], [[], []]);

  const stale = run(
    strings({ source: "site/src/lang/strings.ts", sourceRevision: "c".repeat(40) }),
  );
  assert.deepEqual(stale.errors, []);
  assert.equal(stale.stale.length, 1);
  assert.equal(stale.stale[0].path, "site/src/i18n/ja/strings.json");
  assert.match(
    stale.stale[0].message,
    /is stale: written from ccccccc, site\/src\/lang\/strings\.ts/,
  );
});

test("a strings.json without a usable $source is an error", () => {
  const sha = "d".repeat(40);
  const cases = [
    ["{ not json", /is not valid JSON/],
    [JSON.stringify({ home: {} }), /needs a top-level "\$source" object/],
    [
      JSON.stringify({ $source: "site/src/lang/strings.ts" }),
      /needs a top-level "\$source" object/,
    ],
    [
      strings({ source: "site/src/lang/other.ts", sourceRevision: sha }),
      /source must be site\/src\/lang\/strings\.ts/,
    ],
    [
      strings({ source: "site/src/lang/strings.ts", sourceRevision: "short" }),
      /40-character git blob SHA/,
    ],
  ];
  for (const [json, pattern] of cases) {
    const result = fixture(
      {
        "site/src/lang/strings.ts": STRINGS_TS,
        "site/src/i18n/zh-hant/strings.json": json,
      },
      (root) => checkTranslations(root, languages),
    );
    assert.equal(result.errors.length, 1, json);
    assert.match(result.errors[0].message, pattern);
    assert.equal(result.errors[0].path, "site/src/i18n/zh-hant/strings.json");
  }
});

test("a missing strings.ts is reported once as a dangling source", () => {
  const result = fixture(
    {
      "site/src/i18n/ja/strings.json": strings({
        source: "site/src/lang/strings.ts",
        sourceRevision: "e".repeat(40),
      }),
    },
    (root) => checkTranslations(root, languages),
  );
  assert.deepEqual(
    result.errors.map((error) => error.message),
    ["source site/src/lang/strings.ts does not exist"],
  );
});
