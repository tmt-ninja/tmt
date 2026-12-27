import { readFileSync } from 'node:fs';
const policySource = readFileSync(
  new URL('../../../../../go/internal/adapters/colab/serve/assets.go', import.meta.url),
  'utf8',
);
function constant(name: string): string {
  const value = policySource.match(new RegExp(`^const ${name} = "([^"]+)"$`, 'm'))?.[1];
  if (!value) throw new Error(`Missing native Colab policy ${name}`);
  return value;
}
/** Today's app document policy and the renderer's, from their one native owner. */
export const APP_POLICY = constant('policy');
export const RENDERER_POLICY = constant('rendererPolicy');

/** Whether `actual` allows nothing that `baseline` does not: every baseline directive is present
 * and each of its sources is a source of the baseline, or the directive is `'none'`. Extra
 * directives only narrow what a document may do. */
export function atLeastAsStrict(actual: string, baseline: string): string[] {
  const parse = (policy: string) =>
    new Map(
      policy
        .split(';')
        .map((directive) => directive.trim().split(/\s+/))
        .filter((parts) => parts[0])
        .map(([name, ...sources]) => [name!.toLowerCase(), new Set(sources)] as const),
    );
  const have = parse(actual);
  const problems: string[] = [];
  for (const [name, allowed] of parse(baseline)) {
    // A directive the page leaves out falls back to its default-src.
    const sources = have.get(name) ?? (name.endsWith('-src') ? have.get('default-src') : undefined);
    if (!sources) {
      problems.push(`${name} is missing`);
      continue;
    }
    if (sources.has("'none'") && sources.size === 1) continue;
    for (const source of sources)
      if (!allowed.has(source)) problems.push(`${name} allows ${source}`);
  }
  return problems;
}
