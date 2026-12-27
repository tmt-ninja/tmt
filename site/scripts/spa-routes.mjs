// Publish locale Homes and the English Pages landing. Historical chapters remain redirects.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Preserve the noindex redirects emitted before the chapter sources were retired.
const historicalChapterPaths = [
  "/",
  "/concepts",
  "/working",
  "/drivers",
  "/extensions",
  "/develop/extensions",
  "/design",
  "/working/settings",
  "/drivers/tmux",
  "/drivers/claude-code",
  "/drivers/codex",
  "/extensions/squad",
  "/working/orchestration",
  "/extensions/colab",
  "/extensions/meet",
  "/extensions/remote",
  "/develop/drivers",
];

const languages = [
  { prefix: "", htmlLang: "en" },
  { prefix: "ja", htmlLang: "ja" },
  { prefix: "zh-hant", htmlLang: "zh-Hant" },
  { prefix: "zh-hans", htmlLang: "zh-Hans" },
];
const escape = (value) =>
  value.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;");

export function writeRoutes(site, { base = "/tmt/", origin = "", hashed = false } = {}) {
  const dist = join(site, "dist");
  const template = readFileSync(join(dist, "index.html"), "utf8");
  const absolute = base.startsWith("/") && !hashed;
  const homeHref = (prefix) => `${origin.replace(/\/+$/, "")}${base}${prefix ? `${prefix}/` : ""}`;
  const write = (directory, html) => {
    const target = join(dist, directory, "index.html");
    mkdirSync(dirname(target), { recursive: true });
    writeFileSync(target, html);
  };
  for (const language of languages) {
    let html = template.replace(/<html lang="[^"]*"/, `<html lang="${language.htmlLang}"`);
    if (absolute) {
      const links = languages.map(
        (other) =>
          `<link rel="alternate" hreflang="${other.htmlLang}" href="${escape(homeHref(other.prefix))}" />`,
      );
      links.push(`<link rel="alternate" hreflang="x-default" href="${escape(homeHref(""))}" />`);
      links.push(`<link rel="canonical" href="${escape(homeHref(language.prefix))}" />`);
      html = html.replace("</head>", `${links.join("\n")}\n</head>`);
    }
    write(language.prefix, html);
  }
  let page = template.replace(/<title>[^<]*<\/title>/, "<title>Pages · Terminal Tunnel</title>");
  if (absolute) {
    page = page.replace(
      "</head>",
      `<link rel="canonical" href="${escape(`${homeHref("")}page/`)}" /></head>`,
    );
  }
  write("page", page);
  // Read the escaped destination from the link. In hash previews the router
  // expects the query inside the fragment, immediately after the route.
  function writePageRedirect(directory, lang, canonical, section = "") {
    const url = escape(canonical);
    const target = url + section;
    const suffix = section ? '"#page"' : "location.hash";
    write(
      directory,
      `<!doctype html><html lang="${lang}"><head><meta charset="utf-8"><meta name="robots" content="noindex"><link rel="canonical" href="${url}"><noscript><meta http-equiv="refresh" content="0;url=${target}"></noscript><title>Pages</title></head><body><a href="${target}">Pages</a><script>location.replace(document.querySelector("link").href + location.search + ${suffix})</script></body></html>`,
    );
  }
  writePageRedirect(
    "colab",
    "en",
    absolute ? homeHref("page") : hashed ? "../#/page/" : "../page/",
  );
  let redirects = 1;
  for (const language of [...languages, { prefix: "zh", htmlLang: "zh-Hant" }]) {
    for (const path of historicalChapterPaths) {
      if (path === "/" && language.prefix !== "zh") continue;
      const directory = [language.prefix, path.replace(/^\/+/, "")].filter(Boolean).join("/");
      const prefix = language.prefix === "zh" ? "zh-hant" : language.prefix;
      // Relative previews need a path back to their own deployment root.
      const target = absolute
        ? homeHref(prefix)
        : `${"../".repeat(directory.split("/").length)}${hashed ? `#/${prefix}` : prefix ? `${prefix}/` : ""}`;
      if (path === "/extensions/colab") {
        writePageRedirect(directory, language.htmlLang, target, "#page");
        redirects += 1;
        continue;
      }
      const url = escape(target);
      write(
        directory,
        `<!doctype html><html lang="${language.htmlLang}"><head><meta charset="utf-8"><meta name="robots" content="noindex"><link rel="canonical" href="${url}"><meta http-equiv="refresh" content="0;url=${url}"><title>tmt</title></head><body><a href="${url}">tmt</a></body></html>`,
      );
      redirects += 1;
    }
  }
  // Unknown deep links load the router, which normalizes them to the locale Home.
  writeFileSync(
    join(dist, "404.html"),
    template.replace("</head>", '<meta name="robots" content="noindex"></head>'),
  );
  return { homes: languages.length, redirects };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const result = writeRoutes(dirname(dirname(fileURLToPath(import.meta.url))), {
    base: process.env.SITE_BASE ?? "/tmt/",
    origin: process.env.SITE_ORIGIN ?? "",
    hashed: process.env.VITE_SITE_HISTORY === "hash",
  });
  console.log(
    `spa-routes: ${result.homes} Home routes, Pages landing, ${result.redirects} legacy redirects and 404.html`,
  );
}
