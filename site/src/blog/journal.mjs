// The Journal home: a cat at a cart, two belts of numbered objects, and the archive below.
import { readFileSync } from "node:fs";
import { escapeHtml as e } from "./escape.mjs";
import { indexPath, languageInfo, postPath } from "./languages.mjs";
import { tagPath } from "./tags.mjs";

const read = (path) => readFileSync(new URL(`./workshop/${path}`, import.meta.url), "utf8").trim();
const optional = (path) => {
  try {
    return read(path);
  } catch (error) {
    if (error.code === "ENOENT") return undefined;
    throw error;
  }
};
export const shelfSize = 6;
export const wordmark = read("wordmark.svg");
const months = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split(" ");
export const shortDate = (date) =>
  `${Number(date.slice(8))} ${months[Number(date.slice(5, 7)) - 1]}`;
const longDate = (date) =>
  new Date(date).toLocaleDateString("en-GB", { day: "numeric", month: "long", timeZone: "UTC" });
const number = (n) => String(n).padStart(2, "0");
// Drawings repeat on the page, so their ids go; only the animated cat keeps one.
const plain = (svg) => svg.replace(/ id="[^"]*"/g, "");
const open = (svg, tag) => svg.replace(/<svg[^>]*>/, tag);
const label = (svg, n) =>
  svg.replace(/(<g class="tag"[\s\S]*?<text[^>]*>)[^<]*/, (_, start) => start + number(n));

// A story keeps its number everywhere: 1 is the first story ever, in every list and language.
const numbered = (posts, all, language, location) =>
  posts.map(({ meta }) => ({
    meta,
    n: all.length - all.findIndex((post) => post.meta.slug === meta.slug),
    href: e(location.base + postPath(meta.slug, language)),
  }));

const link = ({ meta, n, href }) =>
  `href="${href}" aria-label="${n}. ${e(meta.title)}" data-title="${e(meta.title)}" data-ref="${number(n)} / ${shortDate(meta.date)}"`;

function thing(story, [x, y, room], [phoneX, phoneRoom]) {
  const source = optional(`objects/${story.meta.slug}.svg`) ?? read("objects/crate.svg");
  const [w, h] = source
    .match(/viewBox="0 -[\d.]+ ([\d.]+) ([\d.]+)"/)
    .slice(1)
    .map(Number);
  const art = label(
    open(plain(source), `<svg viewBox="0 ${-h} ${w} ${h}" aria-hidden="true">`),
    story.n,
  ).replace(/(<g class="tag"[^>]*>)([\s\S]*?)<\/g>/, '$1<g class="swing">$2</g></g>');
  const fit = (space) => Number(Math.min(178 / h, 1, (space - 16) / w).toFixed(4));
  return `<a class="thing" ${link(story)} style="--w:${w};--dx:${x};--dy:${y};--dz:${fit(room)};--px:${phoneX};--pz:${fit(phoneRoom)}">${art}</a>`;
}

const board = open(
  plain(read("board.svg")),
  '<svg class="board" viewBox="0 0 360 50" aria-hidden="true">',
).replace(
  /(<g transform="translate\(-?[\d.]+ -33\)[^>]*>)([\s\S]*?)<\/g>/g,
  '$1<g class="wheel">$2</g></g>',
);

// Three objects stand on each side: one centred on one board, two on the other.
const places = {
  left: [
    [90, 210, 180],
    [270, 210, 180],
    [180, 450, 360],
  ],
  right: [
    [180, 210, 360],
    [90, 450, 180],
    [270, 450, 180],
  ],
  rightPair: [
    [180, 210, 360],
    [180, 450, 360],
  ],
};

function belt(side, stories) {
  let pages = "";
  for (let from = 0; from < stories.length; from += shelfSize) {
    const six = stories.slice(from, from + shelfSize);
    const mine = side === "left" ? six.slice(0, 3) : six.slice(3);
    const desk = side === "right" && mine.length < 3 ? places.rightPair : places[side];
    const room = 360 / Math.max(mine.length, 1);
    const things = mine.map((story, i) => thing(story, desk[i], [room * (i + 0.5), room])).join("");
    pages += `<div class="page" data-page="${from / shelfSize + 1}"${from ? " hidden" : ""}>${things}</div>`;
  }
  return `<div class="belt">${board}${board}${pages}</div>`;
}

// The parcel on the cart carries the newest story's key number, or a drawing made for it.
function parcel({ slug, keyNumber }) {
  const drawn = optional(`cart/${slug}.svg`);
  if (drawn) return drawn;
  if (!keyNumber) return "";
  const line = (text, y, most, weight) => {
    const size = Math.min(most, Math.round(4100 / text.length) / 10);
    return size < 9
      ? ""
      : `<text x="11" y="${y}" font-size="${size}" fill="#16191b" font-weight="${weight}">${e(text)}</text>`;
  };
  return `<g transform="translate(68 305)"><path d="M0 2L220 0 220 80 0 81Z" fill="#f4f4ee"/>${line(keyNumber.value, 47, 40, 700)}${line(keyNumber.label, 70, 15, 600)}</g>`;
}

function cart(newest) {
  const [before, after] = plain(
    read("cart.svg").replace('id="journal"', "data-actor").replace('id="value"', "data-value"),
  )
    .replace("data-actor", 'id="journal"')
    .split("<g data-value>");
  const tag = after.slice(after.indexOf('<g class="desk-tag">'));
  const art =
    open(before, '<svg viewBox="-64 0 568 480" aria-hidden="true">') + parcel(newest.meta) + tag;
  return `<a class="cart" ${link(newest)}>${label(art, newest.n)}</a>`;
}

function shelves(stories) {
  const [newest, ...rest] = stories;
  return `<div class="shop" role="group" aria-label="Journal stories">${belt("left", rest)}<div class="mid">${cart(newest)}<button id="newer" class="pull" type="button"><span>Newer</span></button><button id="older" class="pull" type="button"><span>Older</span></button></div>${belt("right", rest)}</div>
<div class="open"><small id="ref">${number(newest.n)} / ${shortDate(newest.meta.date)}</small><a id="which" href="${newest.href}">${e(newest.meta.title)}</a><span class="where"><small id="count" aria-live="polite"></small><button class="quiet" id="pause" type="button" hidden></button></span></div>`;
}

const archive = (stories, language) =>
  `<ol reversed class="articles">${stories
    .map(
      ({ meta, n, href }) =>
        `<li lang="${languageInfo(meta.language).tag}"><a href="${href}"><b>${number(n)}</b><span>${e(meta.title)}${meta.language !== language ? ' <small lang="en">English</small>' : ""}</span><time datetime="${meta.date}">${shortDate(meta.date)}</time></a></li>`,
    )
    .join("\n")}</ol>`;

function about(stats) {
  const value = Object.fromEntries(stats.metrics.map((metric) => [metric.id, e(metric.value)]));
  const till = plain(read("till.svg")).replace(
    /(<text[^>]*>)\$[\d,]+/,
    (_, start) => start + value.subscriptions,
  );
  return `<h2>The archive</h2><p id="about">One person sets the direction and never reads the code. Our agents plan the work, write the code, review it and merge it.</p><p>How do we tell them what we mean? How much does it cost them to figure it out?</p>
<figure class="till">${till}<strong>Paid so far: ${value.subscriptions} in subscriptions</strong><small>27 September to ${longDate(stats.asOf)}</small></figure>
<details class="team-numbers"><summary>More team numbers</summary><p>Our agents merged ${value.prs} pull requests and added ${value.code} lines of hand-written code. At least one agent was active for ${value.loop}. Adding up every agent gives ${value.agents} agent-hours.</p><p>${e(stats.note)}</p></details>
<details><summary>How to read the objects</summary><p>One object per story, starting with our first letter. Look for pairs of marks on the tools. They use the ratios from that story.</p><p>On the ledger (04) we expected to have 30% of the week left. The second stroke is the 12% we actually had. The two parcels above the black box (05) show reviews per ticket falling from 1.30 to 1.02. The red arc on the clock (08) is the share of wake-ups we think we saved, 126 out of 1,128. The four rulers (13) are the average scores of four model settings, 91.8, 91.8, 90.3 and 89.8. They look alike, and we can’t rank them either. The tied sheets (14) are 102 KB of instructions, the loose ones the 28 KB we kept.</p></details>
<p class="write">Questions, or data you want us to measure? Write to <a href="mailto:tofu@tmt.ninja">tofu@tmt.ninja</a>.</p>`;
}

export function journalBody(
  posts,
  location,
  { language = "en", fallback = false, tag, stats, all = posts },
) {
  const stories = numbered(posts, all, language, location);
  const notice = fallback
    ? `<p class="translation-notice" lang="en">${e(languageInfo(language).label)} translations are not available yet. Showing the English index.</p>`
    : "";
  if (tag)
    return `<div class="wrap topic" lang="en"><h1>#${e(tag)}</h1><p>Articles tagged #${e(tag)}.</p>${archive(stories, language)}<p><a href="${e(location.base + indexPath(language))}">← The Workshop</a></p></div>`;
  const shop = stories.length
    ? shelves(stories)
    : '<div class="empty-state"><h2>The first story is on its way.</h2><p>New stories will appear here when they are ready.</p></div>';
  return `<div class="wrap" lang="en"><div class="salute"><h1>The Workshop</h1><p>We run a team of coding agents. Choose a numbered object to read its story.</p></div>${notice}${shop}</div>
<div class="sheets" id="list" lang="en"><div class="wrap"><div>${about(stats)}</div>${archive(stories, language)}</div></div>`;
}

export const tagLinks = (meta, location) =>
  meta.tags?.length
    ? `<ul class="post-tags" aria-label="Tags" lang="en">${meta.tags.map((tag) => `<li><a href="${e(location.base + tagPath(tag, meta.language))}">#${e(tag)}</a></li>`).join("")}</ul>`
    : "";
