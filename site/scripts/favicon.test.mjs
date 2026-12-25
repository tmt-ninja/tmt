import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const generated = (name) =>
  readFileSync(new URL(`../../design/browser-ui/generated/${name}.svg`, import.meta.url));

test("the site and the product use the same adaptive tab icon and header artwork", () => {
  assert.deepEqual(
    readFileSync(new URL("../src/favicon.svg", import.meta.url)),
    generated("favicon"),
  );
  assert.deepEqual(
    readFileSync(new URL("../src/blog/mark.svg", import.meta.url)),
    generated("addon-icon-small"),
  );
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const link = html.match(/<link\b[^>]*\brel="icon"[^>]*>/g);
  assert.equal(link?.length, 1);
  const href = link[0].match(/\bhref="([^"]+)"/)[1];
  assert.ok(href.startsWith("data:image/svg+xml,"));
  assert.deepEqual(
    Buffer.from(decodeURIComponent(href.slice("data:image/svg+xml,".length))),
    readFileSync(new URL("../src/favicon.svg", import.meta.url)),
  );
});
