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

const numbers = (value) => value.match(/-?[\d.]+/g).map(Number);

// Read a drawing back into data: which week, how many dollars, which plan colour. `money` and
// `week` name the axes, because the phone drawing is turned on its side.
function readBack(svg, money, week) {
  const labels = nodes(svg, (node) => node.tagName === "text");
  const grid = nodes(svg, (node) => {
    if (node.tagName === "line") return attr(node, "class") === "g";
    return node.tagName === "path" && attr(node, "stroke") === "#505556";
  }).map((node) => {
    if (node.tagName === "line") return Number(attr(node, "y1"));
    const [x, y] = numbers(attr(node, "d"));
    return money === "x" ? x : y;
  });
  const dollars = labels.map(text).filter((label) => /^\$\d(,000)?$/.test(label));
  assert.deepEqual(dollars, ["$0", "$1,000", "$2,000", "$3,000", "$4,000"]);
  assert.equal(grid.length, dollars.length);
  const usd = (at) => ((at - grid[0]) / (grid[4] - grid[0])) * 4000;
  const points = nodes(
    svg,
    (node) =>
      node.tagName === "circle" && node.childNodes.some((child) => child.tagName === "title"),
  );
  const positions = points.map((node) => Number(attr(node, `c${week}`)));
  const first = Math.min(...positions);
  const step = (Math.max(...positions) - first) / (fixture.weeks.length - 1);
  const weekAt = (at) => (at - first) / step;
  const resets = nodes(
    svg,
    (node) =>
      ["line", "path"].includes(node.tagName) &&
      (attr(node, "class") === "sw" || attr(node, "style")?.includes("dasharray")),
  ).map((node) => {
    if (node.tagName === "line") return weekAt(Number(attr(node, "x1")));
    const [x, y] = numbers(attr(node, "d"));
    return weekAt(week === "x" ? x : y);
  });
  return {
    points: points
      .map((node) => ({
        week: weekAt(Number(attr(node, `c${week}`))),
        usd: usd(Number(attr(node, `c${money}`))),
        fill: attr(node, "fill"),
      }))
      .sort((a, b) => a.fill.localeCompare(b.fill) || a.week - b.week),
    resets,
    weeks: labels.map(text).filter((label) => /^\d\d\/\d\d\*?$/.test(label)),
    values: labels
      .map(text)
      .filter((label) => /^[$≤]/.test(label) && !dollars.includes(label))
      .sort(),
  };
}

test("both published tracker drawings show the measured values, weeks and resets", () => {
  assert.deepEqual(rowValues(markup), rowValues(published));
  const only = (root, filter) => {
    const found = nodes(root, (node) => node.tagName === "svg" && filter(attr(node, "class")));
    assert.equal(found.length, 1);
    return found[0];
  };
  const data = readBack(
    only(tracker(markup), () => true),
    "y",
    "x",
  );
  assert.equal(data.points.length, 17);
  for (const [name, money, week] of [
    ["wide", "y", "x"],
    ["phone", "x", "y"],
  ]) {
    const drawn = readBack(
      only(tracker(published), (value) => value === name),
      money,
      week,
    );
    assert.deepEqual(drawn.weeks, data.weeks, name);
    assert.deepEqual(drawn.values, data.values, name);
    assert.equal(drawn.points.length, data.points.length, name);
    drawn.points.forEach((point, index) => {
      const expected = data.points[index];
      assert.equal(point.fill, expected.fill, name);
      assert.ok(Math.abs(point.week - expected.week) < 0.01, `${name}: week ${point.week}`);
      assert.ok(Math.abs(point.usd - expected.usd) < 2, `${name}: ${point.usd} ${expected.usd}`);
    });
    assert.equal(drawn.resets.length, data.resets.length, name);
    drawn.resets.forEach((reset, index) =>
      assert.ok(Math.abs(reset - data.resets[index]) < 0.1, `${name}: reset ${reset}`),
    );
  }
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
