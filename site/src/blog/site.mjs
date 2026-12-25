import { existsSync, readFileSync } from "node:fs";
import { readFile, readdir } from "node:fs/promises";
import { join } from "node:path";
import { metadata, validateApproval, validateStoredArticle, withEditorial } from "./content.mjs";
import { languages, languageInfo, indexPath, postPath } from "./languages.mjs";
import { tagPath } from "./tags.mjs";
import { stats } from "./stats.mjs";
import { escapeHtml } from "./escape.mjs";
import { journalBody, tagLinks, wordmark } from "./journal.mjs";

export { escapeHtml };
export const csp =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'";

// Where a local run (dev server, demo, unit test) claims to live. A production build names its own
// origin (SITE_ORIGIN) and never falls back to this.
export const localOrigin = "https://localhost";

export function assertSiteOrigin(origin) {
  const url = URL.canParse(origin) ? new URL(origin) : null;
  if (url?.origin !== origin || url.protocol !== "https:")
    throw new Error("SITE_ORIGIN must be an HTTPS origin without a trailing slash or path");
}

export function repositoryUrl(
  repository = process.env.SITE_REPOSITORY || process.env.GITHUB_REPOSITORY,
) {
  if (
    !/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository ?? "") ||
    repository.split("/").some((part) => part === "." || part === "..")
  )
    throw new Error("SITE_REPOSITORY or GITHUB_REPOSITORY must name owner/repository");
  return `https://github.com/${repository}`;
}

export function locationConfig({ base, origin = localOrigin, repository } = {}) {
  if (!/^\/(?:[A-Za-z0-9_-]+\/)*$/.test(base))
    throw new Error("SITE_BASE must be an absolute directory path ending in /");
  assertSiteOrigin(origin);
  return {
    siteBase: base,
    base: base + "blog/",
    origin,
    url: origin + base + "blog/",
    repository: repositoryUrl(
      repository ||
        process.env.SITE_REPOSITORY ||
        process.env.GITHUB_REPOSITORY ||
        "example/repository",
    ),
  };
}

export async function filesBelow(root, prefix = "") {
  const result = {};
  for (const item of await readdir(root, { withFileTypes: true })) {
    const relative = prefix + item.name;
    const path = join(root, item.name);
    if (item.isSymbolicLink()) throw new Error(`Symlink not allowed: ${relative}`);
    if (item.isDirectory()) Object.assign(result, await filesBelow(path, relative + "/"));
    else if (item.isFile()) result[relative] = await readFile(path);
    else throw new Error(`Unsupported file: ${relative}`);
  }
  return result;
}

export async function readPosts(directory) {
  const posts = [];
  for (const item of await readdir(directory, { withFileTypes: true })) {
    if (item.name === ".gitkeep") continue;
    if (!item.isDirectory() || item.isSymbolicLink())
      throw new Error(`Unexpected post entry: ${item.name}`);
    const allFiles = await filesBelow(join(directory, item.name));
    for (const language of languages) {
      const prefix = language.id === "en" ? "" : language.id + "/";
      const files = Object.fromEntries(
        Object.entries(allFiles)
          .filter(([path]) =>
            prefix
              ? path.startsWith(prefix)
              : !languages.some(({ id }) => id !== "en" && path.startsWith(id + "/")),
          )
          .map(([path, bytes]) => [path.slice(prefix.length), bytes]),
      );
      if (prefix && !Object.keys(files).length) continue;
      for (const required of ["meta.json", "article.html", "approval.json"])
        if (!files[required]) throw new Error(`${item.name}: missing ${required}`);
      const approved = metadata(JSON.parse(files["meta.json"]));
      if (approved.slug !== item.name) throw new Error("Post directory must match slug");
      if (approved.language !== language.id) throw new Error("Post directory must match language");
      const html = files["article.html"].toString("utf8");
      const approval = JSON.parse(files["approval.json"]);
      const assets = Object.fromEntries(
        Object.entries(files).filter(
          ([path]) =>
            !["meta.json", "article.html", "approval.json", "editorial.json"].includes(path),
        ),
      );
      validateStoredArticle(html, assets);
      validateApproval(approval, approved, html, assets);
      // Tags and key numbers are editorial: editorial.json overrides them without a new approval.
      const meta = files["editorial.json"]
        ? withEditorial(approved, JSON.parse(files["editorial.json"]))
        : approved;
      posts.push({ meta, html, assets });
    }
  }
  return posts.sort(
    // Story numbers follow this order, so two stories of one day must never swap.
    (a, b) => b.meta.date.localeCompare(a.meta.date) || b.meta.slug.localeCompare(a.meta.slug),
  );
}

export function shareMetaTags({
  site,
  location,
  title,
  description,
  pageUrl = location.url,
  shareImage,
  type = "website",
}) {
  const e = escapeHtml;
  const image = location.url + (shareImage ?? "og.png");
  const imageAlt = shareImage ? title : `${site.title}: ${site.description}`;
  const og = [
    ["og:type", type],
    ["og:site_name", site.title],
    ["og:title", title],
    ["og:description", description],
    ["og:url", pageUrl],
    ["og:image", image],
    ["og:image:width", "1200"],
    ["og:image:height", "630"],
    ["og:image:alt", imageAlt],
  ].map(([property, content]) => `<meta property="${property}" content="${e(content)}">`);
  const twitter = [
    ["twitter:card", "summary_large_image"],
    ["twitter:title", title],
    ["twitter:description", description],
    ["twitter:image", image],
    ["twitter:image:alt", imageAlt],
  ].map(([name, content]) => `<meta name="${name}" content="${e(content)}">`);
  return [...og, ...twitter].join("");
}

export function layout({
  site,
  location,
  title,
  shareTitle = title,
  shareImage,
  description,
  path = "",
  language = "en",
  body,
  demo = false,
  development = false,
  requestedLanguage = "en",
  alternates = [],
  canonicalPath = path,
  fallback = false,
  translated = true,
  slug,
  tag,
  kind = slug ? "post" : tag ? "topic" : "journal",
}) {
  const e = escapeHtml;
  const policy = development
    ? csp.replace("connect-src 'none'", "connect-src 'self' ws://127.0.0.1:*")
    : csp;
  const languageIndex = location.base + indexPath(requestedLanguage);
  const published = site.published;
  if (
    !published ||
    ["product", "journal", "colab", "github"].some((key) => typeof published[key] !== "boolean")
  )
    throw new Error("Site navigation requires explicit published destination booleans");
  const x = site.xHandle ? `<a href="https://x.com/${e(site.xHandle)}">X</a>` : "";
  const github = published.github ? `<a href="${e(location.repository)}">GitHub</a>` : "";
  const home = kind === "team";
  const filmFile = new URL(`./motion/data/stories/${slug}.json`, import.meta.url);
  // The film travels in its page: inert text, so it needs no request, loader or inline script.
  const film =
    slug && existsSync(filmFile)
      ? e(JSON.stringify(JSON.parse(readFileSync(filmFile, "utf8"))))
      : "";
  const motion = film ? "post" : ["team", "journal"].includes(kind) ? kind : "";
  const mark = home
    ? `<a class="mark" href="${e(location.siteBase)}">${wordmark}</a>`
    : `<a class="mark" href="${e(languageIndex)}">${wordmark}Journal</a>`;
  const nav = home
    ? `<a href="${e(location.base)}">Journal</a>`
    : `<a href="${e(languageIndex)}#list">Stories</a><a href="${e(location.siteBase)}">The team</a>`;
  const header = `<header lang="en">${mark}<nav aria-label="Main">${nav}${github}${home ? x : ""}</nav></header>`;
  const footer = `<footer lang="en"><span>Something to ask? <a href="mailto:tofu@tmt.ninja">tofu@tmt.ninja</a></span><nav aria-label="Footer">${home || film ? '<button class="quiet" id="pause" type="button" hidden></button>' : ""}${github}${x}<a href="${e(languageIndex)}feed.xml">RSS</a></nav></footer>`;
  const alternateLinks = alternates
    .map(
      ({ language, path }) =>
        `<link rel="alternate" hreflang="${e(languageInfo(language).tag)}" href="${e(location.url + path)}">`,
    )
    .join("");
  const pageUrl =
    kind === "team" ? location.origin + location.siteBase : location.url + canonicalPath;
  const canonical = `<link rel="canonical" href="${e(pageUrl)}">`;
  // Link previews (Open Graph, X) need absolute URLs. An article may have its own card in
  // src/blog/share/<slug>.png; every other page uses the site card.
  const share = shareMetaTags({
    site,
    location,
    title: shareTitle,
    description,
    pageUrl,
    shareImage,
    type: slug ? "article" : "website",
  });
  const englishAlternate = alternates.find((item) => item.language === "en");
  const defaultAlternate = englishAlternate
    ? `<link rel="alternate" hreflang="x-default" href="${e(location.url + englishAlternate.path)}">`
    : "";
  const switcher = languages
    .map(({ id, tag: htmlTag, label }) => {
      const available = alternates.some((item) => item.language === id);
      if (tag && !available)
        return `<span aria-disabled="true" title="No ${e(label)} articles for #${e(tag)}">${e(id === "en" ? "EN" : id === "ja" ? "JA" : languageInfo(id).tag)}</span>`;
      const name = label + (available ? "" : " (English fallback)");
      const url =
        location.base + (slug ? postPath(slug, id) : tag ? tagPath(tag, id) : indexPath(id));
      return `<a href="${e(url)}"${id === requestedLanguage ? ' aria-current="page"' : ""} aria-label="${e(name)}" title="${e(name)}">${e(id === "en" ? "EN" : id === "ja" ? "JA" : htmlTag)}</a>`;
    })
    .join("");
  return `<!doctype html>
<html lang="${e(language)}"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="${e(policy)}">
<title>${e(title)}</title><meta name="description" content="${e(description)}">
${share}
${demo ? '<meta name="robots" content="noindex,nofollow">' : `${fallback ? '<meta name="robots" content="noindex,follow">' : ""}${canonical}${alternateLinks}${defaultAlternate}`}
<link vite-ignore rel="alternate" type="application/rss+xml" title="${e(site.title)}" href="${e(languageIndex)}feed.xml">
<link vite-ignore rel="icon" href="${e(location.base)}favicon.svg" type="image/svg+xml">
<link vite-ignore rel="apple-touch-icon" href="${e(location.base)}favicon.png">
<link rel="stylesheet" href="/src/blog/${kind === "topic" ? "journal" : kind}.css">
${film ? `<template id="film">${film}</template>` : ""}${motion ? `<script type="module" src="/src/blog/motion/${motion}.js"></script>` : ""}
</head><body>
<a class="skip" lang="en" href="#main">Skip to content</a>
${header}
${translated && kind !== "team" ? `<nav class="language-switcher" aria-label="${slug ? "Article" : tag ? "Topic" : "Index"} language" lang="en">${switcher}</nav>` : ""}
${demo ? '<div class="preview-notice">◇ Template preview · Example content, not a published post</div>' : ""}
<main id="main">${body}</main>
${footer}
</body></html>\n`;
}

export const indexBody = (
  posts,
  site,
  location,
  language = "en",
  fallback = false,
  { tag, all, stats: snapshot = stats } = {},
) => journalBody(posts, location, { language, fallback, tag, all, stats: snapshot });

// A story draws its own opening. Only an article without a title gets one from its metadata.
export function postBody(post, location, language = "en") {
  const e = escapeHtml;
  const { meta } = post;
  const opening = post.html.includes("<h1")
    ? ""
    : `<div class="wrap plain"><small><time datetime="${meta.date}">${meta.date}</time></small><h1>${e(meta.title)}</h1><p class="lede">${e(meta.summary)}</p></div>`;
  const notice =
    meta.language !== language
      ? `<p class="translation-notice wrap" lang="en">${e(languageInfo(language).label)} translation is not available yet. Showing the English article.</p>`
      : "";
  return `${notice}${opening}${post.html}<div class="wrap after" lang="en">${tagLinks(meta, location)}<a href="${e(location.base + indexPath(language))}">← The Workshop</a></div>`;
}

export function rss(posts, site, location, language = "en") {
  const e = escapeHtml;
  const channelPath = posts.length ? indexPath(language) : "";
  return `<?xml version="1.0" encoding="UTF-8"?>\n<rss version="2.0"><channel><title>${e(site.title)}</title><link>${e(location.url + channelPath)}</link><language>${languageInfo(language).tag}</language><description>${e(site.description)}</description>${posts.map(({ meta }) => `<item><title>${e(meta.title)}</title><link>${e(location.url + postPath(meta.slug, language))}</link><guid isPermaLink="true">${e(location.url + postPath(meta.slug, language))}</guid><description>${e(meta.summary)}</description>${(meta.tags ?? []).map((tag) => `<category>${e(tag)}</category>`).join("")}<pubDate>${new Date(meta.date + "T00:00:00Z").toUTCString()}</pubDate></item>`).join("")}</channel></rss>\n`;
}
