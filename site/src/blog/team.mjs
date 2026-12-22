// The team site at the root of the domain: the workshop as a house with a room per squad.
import { readFileSync } from "node:fs";
import { escapeHtml as e } from "./escape.mjs";
import { shortDate } from "./journal.mjs";
import { postPath } from "./languages.mjs";

const house = readFileSync(new URL("./workshop/house.html", import.meta.url), "utf8").trim();
export const teamTitle = "One person and a workshop full of agents";
export const teamDescription =
  "TMT is a tool that coding agents use to talk to each other, built by a team of coding agents.";

export function teamBody(posts, location) {
  const stories = posts
    .slice(0, 3)
    .map(
      ({ meta }) =>
        `<a href="${e(location.base + postPath(meta.slug, "en"))}"><span>${e(meta.title)}</span><time datetime="${meta.date}">${shortDate(meta.date)}</time></a>`,
    )
    .join("");
  return `<div class="wrap"><div class="lead"><h1>${teamTitle}</h1><p>TMT began as a question: how far can you get building a product from documents and specs alone? We put a team of agents on it. What they are building is TMT, the tool they use to talk to each other.</p></div>${house}
<div class="lower"><section><h2>Try it</h2><p>TMT is an early alpha. Commands and storage still change often.</p><code>curl -fsSL https://install.tmt.ninja | sh</code><small>(macOS and Linux)</small></section>
<section class="stories"><h2>From the Journal</h2>${stories}</section></div></div>`;
}
