// Validate localized UI string source claims against the English source.
import { createHash } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const BLOB_SHA = /^[0-9a-f]{40}$/;
const STRINGS_SOURCE = "site/src/lang/strings.ts";
const STRINGS_CLAIM = "$source";

/** The id `git hash-object` gives these bytes, so no git history is needed. */
export function blobSha(bytes) {
  return createHash("sha1").update(`blob ${bytes.length}\0`).update(bytes).digest("hex");
}

/**
 * Compares one translated file's source claim with the English file it names.
 * `expectedSource` is the only source the file may name.
 */
function checkSource(repository, path, fields, expectedSource, { errors, stale }) {
  const { source, sourceRevision } = fields;
  if (source !== expectedSource) {
    errors.push({ path, message: `source must be ${expectedSource}` });
    return;
  }
  if (!existsSync(join(repository, source))) {
    errors.push({ path, message: `source ${source} does not exist` });
    return;
  }
  if (!BLOB_SHA.test(sourceRevision ?? "")) {
    errors.push({
      path,
      message: `sourceRevision must be a 40-character git blob SHA (git hash-object ${source})`,
    });
    return;
  }
  const current = blobSha(readFileSync(join(repository, source)));
  if (current !== sourceRevision) {
    stale.push({
      path,
      message: `is stale: written from ${sourceRevision.slice(0, 7)}, ${source} is now ${current.slice(0, 7)} (update the translation, then set sourceRevision to ${current})`,
    });
  }
}

/**
 * @param repository absolute repository root
 * @param languages directory (repository relative) to HTML language tag, from the
 *   layout allowlist's `languageExceptions`
 */
export function checkTranslations(repository, languages) {
  const results = { errors: [], stale: [] };
  const { errors } = results;
  for (const directory of Object.keys(languages).filter((path) =>
    path.startsWith("site/src/i18n/"),
  )) {
    const stringsPath = `${directory}/strings.json`;
    if (existsSync(join(repository, stringsPath))) {
      let data;
      try {
        data = JSON.parse(readFileSync(join(repository, stringsPath), "utf8"));
      } catch {
        errors.push({ path: stringsPath, message: "is not valid JSON" });
        continue;
      }
      const claim = data?.[STRINGS_CLAIM];
      if (!claim || typeof claim !== "object" || Array.isArray(claim)) {
        errors.push({
          path: stringsPath,
          message: `needs a top-level "${STRINGS_CLAIM}" object with source and sourceRevision`,
        });
        continue;
      }
      checkSource(repository, stringsPath, claim, STRINGS_SOURCE, results);
    }
  }
  return results;
}

function main() {
  const repository = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
  const layout = JSON.parse(
    readFileSync(join(repository, ".github", "repository-layout.json"), "utf8"),
  );
  const { errors, stale } = checkTranslations(repository, layout.languageExceptions ?? {});
  const annotate = process.env.GITHUB_ACTIONS === "true";
  // Escape the characters GitHub's workflow commands treat as delimiters.
  const escape = (text) => text.replace(/%/g, "%25").replace(/\r/g, "%0D").replace(/\n/g, "%0A");
  for (const [level, items] of [
    ["error", errors],
    ["warning", stale],
  ]) {
    for (const { path, message } of items) {
      if (annotate)
        console.log(`::${level} file=${path},title=UI strings translation::${escape(message)}`);
      console.log(`${level}: ${path} ${message}`);
    }
  }
  if (errors.length) process.exit(1);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) main();
