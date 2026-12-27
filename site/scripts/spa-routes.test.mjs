import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { writeRoutes } from "./spa-routes.mjs";

function fixture(t) {
  const site = mkdtempSync(join(tmpdir(), "tmt-home-routes-"));
  t.after(() => rmSync(site, { recursive: true, force: true }));
  mkdirSync(join(site, "dist"));
  writeFileSync(
    join(site, "dist/index.html"),
    '<html lang="en"><head><title>Terminal Tunnel</title></head><body><script src="/tmt/assets/home.js"></script></body></html>',
  );
  return { site, read: (path) => readFileSync(join(site, "dist", path), "utf8") };
}

test("locale Homes and the Pages landing contain the app; old chapters remain noindex redirects", (t) => {
  const { site, read } = fixture(t);
  assert.deepEqual(writeRoutes(site), { homes: 4, redirects: 82 });
  for (const prefix of ["", "ja/", "zh-hant/", "zh-hans/"]) {
    const home = read(`${prefix}index.html`);
    assert.match(home, /<script/);
    assert.match(home, /hreflang="x-default" href="\/tmt\/"/);
    assert.doesNotMatch(home, /href="[^"]*(?:working|squad)/);
    for (const path of ["working", "extensions/squad"]) {
      const old = read(`${prefix}${path}/index.html`);
      assert.doesNotMatch(old, /<script|hreflang/);
      assert.ok(old.includes(`content="0;url=/tmt/${prefix}"`));
      assert.match(old, /content="noindex"/);
    }
  }
  assert.match(read("zh/working/index.html"), /0;url=\/tmt\/zh-hant\//);
  const page = read("page/index.html");
  assert.match(page, /<script/);
  assert.match(page, /<title>Pages · Terminal Tunnel<\/title>/);
  assert.match(page, /rel="canonical" href="\/tmt\/page\/"/);
  assert.doesNotMatch(page, /hreflang|noindex|http-equiv="refresh"/);
  assert.match(read("404.html"), /noindex/);
});

test("custom origin and relative previews redirect within their deployment", (t) => {
  const a = fixture(t);
  writeRoutes(a.site, { base: "/", origin: "https://example.org/" });
  assert.match(a.read("ja/working/index.html"), /0;url=https:\/\/example.org\/ja\//);
  const b = fixture(t);
  writeRoutes(b.site, { base: "./", hashed: true });
  assert.match(b.read("ja/extensions/squad/index.html"), /0;url=\.\.\/\.\.\/\.\.\/#\/ja/);
  assert.doesNotMatch(b.read("index.html"), /hreflang/);
  assert.match(a.read("page/index.html"), /href="https:\/\/example.org\/page\/"/);
  assert.doesNotMatch(b.read("page/index.html"), /canonical|hreflang/);
});

test("old landing and localized chapter links go directly to Pages or the Home section", (t) => {
  for (const options of [
    { base: "/", origin: "https://example.org" },
    { base: "/tmt/" },
    { base: "./", hashed: true },
  ]) {
    const { site, read } = fixture(t);
    writeRoutes(site, options);
    const base = (options.origin ?? "") + options.base;
    const landing = options.hashed ? "../#/page/" : base + "page/";
    const old = read("colab/index.html");
    assert.ok(old.includes(`rel="canonical" href="${landing}"`));
    assert.ok(old.includes(`<a href="${landing}">`));
    assert.match(old, /content="noindex"/);
    assert.match(old, /location\.search \+ location\.hash/);
    for (const prefix of ["", "ja", "zh", "zh-hans", "zh-hant"]) {
      const locale = prefix === "zh" ? "zh-hant" : prefix;
      const chapter = read((prefix ? prefix + "/" : "") + "extensions/colab/index.html");
      const home = options.hashed
        ? "../".repeat(prefix ? 3 : 2) + "#/" + locale
        : base + (locale ? locale + "/" : "");
      assert.ok(chapter.includes(`<a href="${home}#page">`));
      assert.match(chapter, /content="noindex"/);
    }
  }
});
