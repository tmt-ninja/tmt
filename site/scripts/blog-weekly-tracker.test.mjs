import assert from "node:assert/strict";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { parse } from "parse5";
import { draft, importAuthorized } from "../src/blog/colab.mjs";
import { articleFromSource, attr, walk } from "../src/blog/content.mjs";
import { renderWeeklyTracker } from "../src/blog/weekly-tracker.mjs";

const read = (path) => readFile(new URL(path, import.meta.url), "utf8");
const fixture = JSON.parse(await read("./fixtures/blog/weekly-tracker-after-october.json"));
const published = await read("../src/posts/what-one-percent-buys-after-october/article.html");
const markup = renderWeeklyTracker(fixture);

function nodes(root, filter) {
  const result = [];
  walk(root, (node) => {
    if (filter(node)) result.push(node);
  });
  return result;
}

function text(node) {
  return nodes(node, (child) => child.nodeName === "#text")
    .map((child) => child.value)
    .join("");
}

function tracker(html) {
  return nodes(
    parse(html),
    (node) => node.tagName === "figure" && attr(node, "class")?.includes("usage-chart"),
  )[0];
}

function rowValues(html) {
  const table = nodes(parse(html), (node) => node.tagName === "table")[0];
  return nodes(table, (node) => node.tagName === "tr").map((row) =>
    row.childNodes
      .filter((node) => ["th", "td"].includes(node.tagName))
      .map((cell) => text(cell).replace(/ \(partial\)$/, "")),
  );
}

test("regenerates the published tracker values, axis labels, reset markers and points", () => {
  assert.deepEqual(rowValues(markup), rowValues(published));
  const before = tracker(published);
  const after = tracker(markup);
  for (const condition of [
    (node) => node.tagName === "text" && attr(node, "y") === "244",
    (node) => node.tagName === "text" && attr(node, "style")?.includes("text-anchor:"),
    (node) => node.tagName === "text" && attr(node, "class") === "ax",
    (node) => node.tagName === "text" && attr(node, "y") === "264",
    (node) => node.tagName === "text" && /^[$≤]/.test(text(node)),
  ]) {
    assert.deepEqual(
      nodes(after, condition).map(text).sort(),
      nodes(before, condition).map(text).sort(),
    );
  }
  const pointLocations = (root) =>
    nodes(root, (node) => node.tagName === "circle")
      .map((point) =>
        [
          Number(attr(point, "cx")),
          Number(Number(attr(point, "cy")).toFixed(1)),
          attr(point, "fill"),
        ].join(":"),
      )
      .sort();
  assert.deepEqual(pointLocations(after), pointLocations(before));
  assert.deepEqual(
    nodes(after, (node) => node.tagName === "line" && attr(node, "class") === "sw").map((n) =>
      attr(n, "x1"),
    ),
    nodes(before, (node) => node.tagName === "line" && attr(node, "class") === "sw").map((n) =>
      attr(n, "x1"),
    ),
  );
});

test("missing measurements, independent intervals and reset boundaries do not join chart paths", () => {
  const data = {
    plans: [{ id: "plan", label: "Plan", color: "paper", connect: true }],
    weeks: [
      { label: "A", observations: { plan: [{ usd: 100 }] } },
      { label: "B", observations: { plan: [{ usd: 200 }] } },
      { label: "C", observations: {} },
      { label: "D", observations: { plan: [{ usd: 150 }] } },
      { label: "E", observations: { plan: [{ usd: 400 }] } },
      {
        label: "F",
        observations: {
          plan: [
            { usd: 250, interval: "Before" },
            { usd: 320, interval: "After" },
          ],
        },
      },
    ],
    resets: [{ before: "E", label: "Reset" }],
  };
  const rendered = renderWeeklyTracker(data);
  const svg = tracker(rendered);
  assert.equal(nodes(svg, (node) => node.tagName === "polyline").length, 1);
  assert.equal(
    nodes(svg, (node) => node.tagName === "circle" && attr(node, "fill") === "none").length,
    2,
  );
  assert.match(rendered, /Not run or unmeasured">—/);
  assert.match(rendered, /\$250 \(Before\)<br>\$320 \(After\)/);
  data.weeks[5].observations.plan[1].interval = "Before";
  assert.throws(() => renderWeeklyTracker(data), /distinct interval labels/);
});

test("the static tracker survives the Colab draft and blog import boundary unchanged", async () => {
  const root = await mkdtemp(join(tmpdir(), "tmt-weekly-tracker-"));
  const pageId = "10000000-0000-4000-8000-000000000001";
  const meta = {
    slug: "tracker-fixture",
    title: "Tracker fixture",
    summary: "Test fixture.",
    date: "2026-11-22",
    language: "en",
  };
  const sourcePath = join(root, "draft-article.html");
  const article = `<article id="blog-article">${markup}</article>`;
  let pageSource;
  const call = async (...args) => {
    if (args[0] === "page" && args[1] === "create") {
      assert.ok(args.includes("--strict"));
      assert.ok(args.includes("--no-open"));
      pageSource = await readFile(args[args.indexOf("--file") + 1], "utf8");
      return { pageId };
    }
    if (args[0] === "project" && args[1] === "add") return {};
    assert.deepEqual(args, ["page", "read", pageId]);
    return { pageId, source: pageSource, revision: "fixture", epoch: "1" };
  };
  try {
    await mkdir(join(root, "src/blog"), { recursive: true });
    await mkdir(join(root, "src/posts"), { recursive: true });
    for (const name of ["shell.css", "post.css"])
      await writeFile(join(root, "src/blog", name), await read(`../src/blog/${name}`));
    await writeFile(sourcePath, article);
    await draft({ root, sourcePath, meta, call });
    const post = await importAuthorized({
      root,
      pageId,
      meta,
      approvedBy: "Fixture owner",
      instruction: "Fixture only.",
      call,
    });
    const stored = await readFile(join(post.path, "article.html"), "utf8");
    assert.equal(articleFromSource(stored), articleFromSource(pageSource));
    assert.deepEqual(rowValues(stored), rowValues(published));
    assert.doesNotMatch(stored, /<script|<iframe|https?:\/\//i);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
