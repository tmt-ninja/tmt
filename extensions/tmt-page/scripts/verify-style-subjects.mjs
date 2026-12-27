// Checks that no built rule asks `:has()` (#9083) or looks at the element before (#9243) and then
// styles elements it does not name. For `.bar:has(.tabs) > *` and `.body > * + *` the browser cannot
// tell which elements an insertion may concern, so each insertion anywhere computes the style of
// everything after it, up to the whole page. One such rule is enough. `:not(:first-child)` spaces
// the elements of a body without that.
// Usage: node verify-style-subjects.mjs <app dist directory>
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const closing = { '(': ')', '[': ']', '{': '}' };

/** The index after the string, comment or bracket that starts at `at`, else after one character. */
function skip(text, at) {
  const first = text[at];
  if (first === '\\') return at + 2;
  if (first === '/' && text[at + 1] === '*') return text.indexOf('*/', at + 2) + 2 || text.length;
  if (first === '"' || first === "'") {
    let end = at + 1;
    while (end < text.length && text[end] !== first) end += text[end] === '\\' ? 2 : 1;
    return end + 1;
  }
  if (!Object.hasOwn(closing, first)) return at + 1;
  let end = at + 1;
  while (end < text.length && text[end] !== closing[first]) end = skip(text, end);
  return end + 1;
}

/** `text` cut at every top-level character `separates` accepts. */
function split(text, separates) {
  const parts = [''];
  for (let at = 0; at < text.length; ) {
    const end = skip(text, at);
    if (end === at + 1 && separates(text[at])) parts.push('');
    else parts[parts.length - 1] += text.slice(at, end);
    at = end;
  }
  return parts;
}

/** The compounds of one selector, without the combinators between them. */
const compounds = (selector) => split(selector, (one) => /[\s>+~]/.test(one)).filter(Boolean);

/** Whether `selector` styles an element it names, and whether it asks `:has()` before or reaches the
 * element from the one beside it. */
function subject(selector) {
  const parts = compounds(selector);
  const last = parts.pop() ?? '';
  const beside = /[+~]\s*$/.test(selector.trimEnd().slice(0, -last.length || undefined));
  const branches = [...last.matchAll(/:(?:is|where|-webkit-any)\(/g)].flatMap((match) => {
    const open = match.index + match[0].length - 1;
    return [split(last.slice(open + 1, skip(last, open) - 1), (one) => one === ',').map(subject)];
  });
  // What is left without the pseudo-classes: a type, class, id or attribute.
  let own = '';
  for (let at = 0; at < last.length; ) {
    let end = skip(last, at);
    if (last[at] === ':') {
      while (/[\w:-]/.test(last[end] ?? '')) end += 1;
      if (last[end] === '(') end = skip(last, end);
    } else own += last.slice(at, end);
    at = end;
  }
  const single = /:(?:root|host|scope)\b/.test(last);
  const named = single || /[^*|]/.test(own) || branches.some((of) => of.every((one) => one.named));
  const asks = parts.some((part) => part.includes(':has('));
  const inside = branches.some((of) => of.some((one) => !one.named && one.wide));
  return { named, wide: beside || asks || inside };
}

/** Every selector in `css` that makes an insertion compute more than what it names. */
export function unnamedSubjects(css) {
  const found = [];
  const walk = (text, parent) => {
    let prelude = '';
    for (let at = 0; at < text.length; ) {
      const end = skip(text, at);
      if (text[at] === '{') {
        const body = text.slice(at + 1, end - 1);
        const head = prelude.trim();
        prelude = '';
        if (head.startsWith('@')) {
          if (!/^@(?:-webkit-)?(?:keyframes|font-face|property)\b/.test(head)) walk(body, parent);
        } else {
          const own = split(head, (one) => one === ',').map((one) => one.trim());
          const whole = own.map((one) => {
            if (!parent) return one;
            return one.includes('&') ? one.replaceAll('&', `:is(${parent})`) : `:is(${parent}) ${one}`;
          });
          for (const one of whole) {
            const { named, wide } = subject(one);
            if (wide && !named) found.push(one);
          }
          walk(body, whole.join(','));
        }
      } else if (text[at] === ';') prelude = '';
      else if (!text.startsWith('/*', at)) prelude += text.slice(at, end);
      at = end;
    }
  };
  walk(css, '');
  return found;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [directory] = process.argv.slice(2);
  if (!directory) throw new Error('usage: verify-style-subjects.mjs <dist directory>');
  const assets = join(directory, 'assets');
  const files = readdirSync(assets).filter((name) => name.endsWith('.css'));
  if (!files.length) throw new Error(`No stylesheet in ${assets}.`);
  let asking = 0;
  const found = files.flatMap((name) => {
    const css = readFileSync(join(assets, name), 'utf8');
    asking += css.split(':has(').length - 1;
    return unnamedSubjects(css).map((selector) => `${name}: ${selector}`);
  });
  if (found.length)
    throw new Error(
      `These rules ask :has() or look at the element before, and style elements they do not name, so each insertion computes the whole page. Name what they style, or space elements with :not(:first-child):\n${found.join('\n')}`,
    );
  console.log(`style subjects ok: ${asking} :has() in ${files.length} stylesheets`);
}
