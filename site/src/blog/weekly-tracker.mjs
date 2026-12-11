import { readFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";
import { escapeHtml as escape } from "./site.mjs";

const width = 640;
const baseline = 224;
const dollars = new Intl.NumberFormat("en-US");

const palette = {
  paper: "#f1ede4",
  muted: "#8a857c",
  accent: "#e2452c",
  coral: "#f0a08f",
  blue: "#5b7fa6",
};

function money(observation) {
  const { usd, qualifier, upperUsd } = observation;
  if (upperUsd !== undefined) return `$${dollars.format(usd)}–${dollars.format(upperUsd)}`;
  return `${qualifier === "upper-bound" ? "≤" : ""}$${dollars.format(usd)}`;
}

function coordinate(value) {
  return Number(value.toFixed(2));
}

function validate({ plans, weeks, resets = [] }) {
  if (
    !Array.isArray(plans) ||
    !plans.length ||
    !Array.isArray(weeks) ||
    !weeks.length ||
    weeks.length > 14
  )
    throw new Error("The weekly tracker needs plans and between 1 and 14 weeks");
  const ids = new Set();
  for (const plan of plans) {
    if (
      typeof plan.label !== "string" ||
      !plan.label.trim() ||
      !/^[a-z][a-z0-9-]*$/.test(plan.id) ||
      ids.has(plan.id) ||
      !Object.hasOwn(palette, plan.color)
    )
      throw new Error("Invalid or repeated weekly tracker plan");
    ids.add(plan.id);
  }
  const labels = new Set();
  for (const { label, observations } of weeks) {
    if (typeof label !== "string" || !label.trim() || labels.has(label))
      throw new Error("Weekly tracker needs distinct week labels");
    labels.add(label);
    for (const [plan, entries] of Object.entries(observations)) {
      if (!ids.has(plan) || !Array.isArray(entries) || !entries.length || entries.length > 4)
        throw new Error("Invalid weekly tracker observation list");
      const intervals = new Set();
      for (const { usd, upperUsd, qualifier, interval } of entries) {
        if (
          !Number.isSafeInteger(usd) ||
          usd < 0 ||
          (upperUsd !== undefined && (!Number.isSafeInteger(upperUsd) || upperUsd <= usd)) ||
          ![undefined, "upper-bound", "partial"].includes(qualifier) ||
          (upperUsd !== undefined && qualifier !== undefined)
        )
          throw new Error("Invalid weekly tracker USD value");
        if (
          entries.length > 1 &&
          (typeof interval !== "string" || !interval.trim() || intervals.has(interval))
        )
          throw new Error("Independent weekly tracker observations need distinct interval labels");
        intervals.add(interval);
      }
    }
  }
  for (const { before, label } of resets) {
    if (
      !labels.has(before) ||
      before === weeks[0].label ||
      typeof label !== "string" ||
      !label.trim()
    )
      throw new Error("A weekly tracker reset must label a boundary between weeks");
  }
}

function tableCell(entries = []) {
  if (!entries.length) return '<td><span aria-label="Not run or unmeasured">—</span></td>';
  return `<td>${entries
    .map((entry) => {
      const qualifier = entry.qualifier === "partial" ? " (partial)" : "";
      const label = entry.interval ? ` (${escape(entry.interval)})` : "";
      return `${money(entry)}${label}${qualifier}`;
    })
    .join("<br>")}</td>`;
}

// Produce admitted article markup. Missing observations break paths and independent
// intervals are never joined, even when they use the same plan and week.
export function renderWeeklyTracker(data) {
  validate(data);
  const { plans, weeks, resets = [], axisNote = "week starting" } = data;
  const all = weeks.flatMap(({ observations }) => Object.values(observations).flat());
  const maximum = Math.max(1, ...all.map((p) => p.upperUsd ?? p.usd));
  const tick = 10 ** Math.max(0, Math.floor(Math.log10(maximum / 4)));
  const step = Math.ceil(maximum / (4 * tick)) * tick;
  const top = Math.ceil(maximum / step) * step;
  const x = (index) => (weeks.length === 1 ? width / 2 : 84 + (index * 512) / (weeks.length - 1));
  const y = (usd) => coordinate(baseline - (usd * 200) / top);
  const grid = [];
  for (let usd = 0; usd <= top; usd += step)
    grid.push(
      `<line class="g" x1="56" x2="628" y1="${y(usd)}" y2="${y(usd)}"></line><text class="ax" x="50" y="${y(usd) + 4}">$${dollars.format(usd)}</text>`,
    );
  const boundaries = new Set(resets.map(({ before }) => before));
  const rules = resets.map(({ before, label }, i) => {
    const index = weeks.findIndex((week) => week.label === before);
    const position = coordinate((x(index - 1) + x(index)) / 2 + 4);
    const nearRight = position > 480;
    return `<line class="sw" x1="${position}" x2="${position}" y1="18" y2="${baseline}"></line>
<text class="pl" x="${position + (nearRight ? -4 : 4)}" y="${22 + (i % 2) * 12}" style="text-anchor:${nearRight ? "end" : "start"};fill:${palette.accent}">${escape(label)}</text>`;
  });
  const lines = [];
  const marks = [];
  const accessible = [];
  for (const plan of plans) {
    const color = palette[plan.color];
    let run = [];
    const finishRun = () => {
      if (run.length > 1)
        lines.push(
          `<polyline fill="none" stroke="${color}" stroke-width="2" points="${run.join(" ")}"></polyline>`,
        );
      run = [];
    };
    for (const [index, week] of weeks.entries()) {
      const entries = week.observations[plan.id] ?? [];
      const single = entries.length === 1 ? entries[0] : undefined;
      const connected = plan.connect && single && !single.interval && single.upperUsd === undefined;
      if (!connected || boundaries.has(week.label)) finishRun();
      if (connected) run.push(`${coordinate(x(index))},${y(single.usd)}`);
      for (const [offset, item] of entries.entries()) {
        const position = coordinate(x(index) + 10 * (offset - (entries.length - 1) / 2));
        const center =
          item.upperUsd === undefined
            ? y(item.usd)
            : coordinate((y(item.usd) + y(item.upperUsd)) / 2);
        const detail = item.detail ? ` (${escape(item.detail)})` : "";
        const interval = item.interval ? ` · ${escape(item.interval)}` : "";
        const title = `${escape(week.label)} · ${escape(plan.label)}${interval}: ${money(item)}${detail}`;
        const fill = item.interval ? "none" : color;
        accessible.push(title);
        if (item.upperUsd !== undefined) {
          marks.push(
            `<line x1="${position}" x2="${position}" y1="${y(item.upperUsd)}" y2="${y(item.usd)}" stroke="${color}" stroke-width="3"></line>`,
          );
        }
        marks.push(
          `<circle cx="${position}" cy="${center}" r="4.5" fill="${fill}" stroke="${color}" stroke-width="${item.interval ? 2 : 0}"><title>${title}</title></circle>`,
        );
        if (item.annotation)
          marks.push(
            `<text class="ut" x="${position}" y="${center - 9}">${escape(item.annotation)}</text>`,
          );
      }
    }
    finishRun();
  }
  const axis = weeks.map(
    ({ label }, i) => `<text x="${coordinate(x(i))}" y="244">${escape(label)}</text>`,
  );
  const legend = [...plans]
    .sort((a, b) => (a.legendOrder ?? 0) - (b.legendOrder ?? 0))
    .map(
      ({ color, legend, label }) =>
        `<span><i style="background:${palette[color]}"></i>${escape(legend ?? label)}</span>`,
    );
  const rows = weeks.map(
    ({ label, observations }) =>
      `<tr><th scope="row">${escape(label)}</th>${plans.map(({ id }) => tableCell(observations[id])).join("")}</tr>`,
  );
  const tableHeading = plans.map(({ label }) => `<th scope="col">${escape(label)}</th>`).join("");
  return `<style>
#blog-article .weekly-tracker, #blog-article .weekly-tracker-summary, #blog-article .weekly-tracker-legend { max-width: 760px; margin: 24px auto; }
#blog-article .weekly-tracker-scroll, #blog-article .weekly-tracker-summary { max-width: 100%; overflow-x: auto; }
#blog-article .weekly-tracker-summary { max-width: min(760px, 100%); }
#blog-article .weekly-tracker-scroll svg { display: block; min-width: 640px; height: auto; font: 12px ui-monospace, SFMono-Regular, Menlo, monospace; }
#blog-article .weekly-tracker text { fill: var(--tmt-ui-color-text, #f2efe9); text-anchor: middle; }
#blog-article .weekly-tracker .ax { text-anchor: end; }
#blog-article .weekly-tracker .pl { font-size: 10px; }
#blog-article .weekly-tracker .ut { font-size: 11px; }
#blog-article .weekly-tracker .g { stroke: var(--tmt-ui-color-border, #262626); }
#blog-article .weekly-tracker .sw { stroke: var(--tmt-ui-color-accent, #e2452c); stroke-dasharray: 4 3; }
#blog-article .weekly-tracker-legend { display: flex; flex-wrap: wrap; gap: 6px 16px; font-size: 13px; }
#blog-article .weekly-tracker-legend i { display: inline-block; width: .75em; height: .75em; margin-right: .4em; }
#blog-article .weekly-tracker-summary table { border-collapse: collapse; width: 100%; font-size: 13px; }
#blog-article .weekly-tracker-summary caption { text-align: left; padding: 8px; }
#blog-article .weekly-tracker-summary th, #blog-article .weekly-tracker-summary td { padding: 8px; border-bottom: 1px solid var(--tmt-ui-color-border, #262626); white-space: nowrap; text-align: right; }
#blog-article .weekly-tracker-summary th:first-child { text-align: left; }
</style>
<figure class="usage-chart weekly-tracker">
<div class="weekly-tracker-scroll" role="region" aria-label="Weekly tracker chart" tabindex="0">
<svg viewBox="0 0 640 276" width="100%" role="img" aria-label="Weekly tracker in API-equivalent USD per 100% window. ${accessible.join("; ")}">
${[...grid, ...rules, ...lines, ...marks, ...axis].join("\n")}
<text class="pl" x="340" y="264">${escape(axisNote)}</text>
</svg>
</div>
<figcaption>Estimated API-equivalent dollars per full 100% weekly window, by plan. Blank weeks indicate missing measurements. Hollow dots show independent intervals. Scroll horizontally on narrow screens.</figcaption>
</figure>
<p class="usage-legend weekly-tracker-legend">${legend.join("")}</p>
<details class="usage-table weekly-tracker-summary"><summary>Show full ${weeks.length}-week tracker table</summary>
<table>
<caption>Weekly 100%-window API-equivalent USD by plan (blank = not run or unmeasured)</caption>
<thead><tr><th scope="col">Week</th>${tableHeading}</tr></thead>
<tbody>
${rows.join("\n")}
</tbody>
</table>
</details>`;
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  if (process.argv.length !== 3) throw new Error("Usage: node weekly-tracker.mjs TRACKER.json");
  const data = JSON.parse(await readFile(process.argv[2], "utf8"));
  process.stdout.write(renderWeeklyTracker(data) + "\n");
}
