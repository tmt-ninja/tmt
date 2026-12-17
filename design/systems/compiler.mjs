// The design-system compiler and page check (#5821, epic #5866), with no Node or DOM dependency:
// design/systems/compile.mjs runs it on the repo's template files, and the Colab app runs the same
// code in the browser on a design system's pages. SHA-256 is passed in by the caller.

import findingTexts from './finding-texts.json' with { type: 'json' };
import runtime4 from '../../extensions/tmt-colab/contracts/vectors/design-runtime-4-ui.json' with { type: 'json' };
import sharedAttributes from './shared-attributes.json' with { type: 'json' };

export const SCHEMA = 1;
/** Default runtime 2 retains its original React, html and cn skeleton. Runtime 3 adds the
 * system prefix plus explicitly declared, allowlisted parts and data capabilities. */
export const RUNTIME = '2';
/** Runtime 3 adds only these explicitly declared host-provided parts. */
export const SHARED_PARTS = ['PageListTable'];
export const DATA_CAPABILITIES = ['page'];
/** Runtime 4's renderer-owned browser-ui exports and stylesheet-bearing block subset. */
export const UI_PARTS = Object.freeze([...runtime4.parts, ...runtime4.blockParts]);
export const BLOCK_UI_PARTS = Object.freeze(runtime4.blockParts);
// Runtime 5 exposes these subsets of the trusted, build-pinned page runtime.
export const BUILTIN_LIBRARIES = Object.freeze({
  icons: Object.freeze({ version: 'lucide-react@1.52.0', chunks: Object.freeze(['react']) }),
  layers: Object.freeze({ version: 'radix-ui@1.8.1', chunks: Object.freeze(['react', 'ui']) }),
  dates: Object.freeze({ version: 'dayjs@1.11.23', chunks: Object.freeze(['dates']) }),
});
export const SKELETON = ['React', 'html', 'cn'];
/** Attributes any component element may carry besides its props: one global rule, as data the
 * CLI page check reads too (#6713). A prefix needs at least one more character. */
export const SHARED_ATTRIBUTES = sharedAttributes;
const sharedNames = new Set(sharedAttributes.names);
const GLOBAL_ATTRIBUTES = {
  test: (name) =>
    sharedNames.has(name) ||
    sharedAttributes.prefixes.some((prefix) => name.length > prefix.length && name.startsWith(prefix)),
};

export class DesignSystemError extends Error {}
const fail = (message) => {
  throw new DesignSystemError(message);
};

/** A newer schema needs a newer reader; an older one has no conversion yet. */
export function checkSchema(doc, where) {
  if (typeof doc?.schema !== 'number') fail(`${where}: missing schema`);
  if (doc.schema > SCHEMA) fail(`${where}: schema ${doc.schema} needs a newer TMT`);
  if (doc.schema !== SCHEMA) fail(`${where}: schema ${doc.schema} is not ${SCHEMA}`);
}

export function propType(spec) {
  if (Array.isArray(spec?.enum) && spec.enum.every((value) => typeof value === 'string'))
    return spec.enum.map((value) => JSON.stringify(value)).join(' | ');
  if (spec?.type === 'boolean') return 'boolean';
  if (spec?.type === 'string') return 'string';
  return fail(`unknown prop spec ${JSON.stringify(spec)}`);
}

/** The root page's DesignSystemConfig, as far as the compiler reads it. */
export function validateSystem(config, where = 'design system') {
  checkSchema(config, where);
  if (config.kind !== 'design-system') fail(`${where}: kind is not design-system`);
  if (typeof config.name !== 'string' || !config.name) fail(`${where}: needs a name`);
  if (typeof config.prefix !== 'string' || !/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(config.prefix))
    fail(`${where}: prefix must be lowercase words joined by hyphens`);
  if (![RUNTIME, '3', '4', '5'].includes(config.runtime))
    fail(`${where}: unsupported runtime ${config.runtime}`);
  if (typeof config.version !== 'string' || !/^\d+\.\d+\.\d+$/.test(config.version))
    fail(`${where}: version must be major.minor.patch`);
  if (typeof config.tokens?.css !== 'string') fail(`${where}: tokens.css must be CSS text`);
  if (/<!--|<\/style/i.test(config.tokens.css))
    fail(`${where}: tokens may not contain <!-- or </style`);
}

/** A component source is one `export default <factory>`, with no imports and no outside reach. */
export function checkSource(source, where) {
  if (typeof source !== 'string') fail(`${where}: source must be text`);
  if (!/^export default /m.test(source)) fail(`${where}: needs one export default`);
  if ((source.match(/\bexport\s/g) ?? []).length !== 1) fail(`${where}: exports only its default`);
  const code = source.replace(/\/\/.*$/gm, '').replace(/\/\*[\s\S]*?\*\//g, '');
  for (const banned of [
    'import',
    'require',
    'fetch',
    'XMLHttpRequest',
    'eval',
    'Function',
    'window',
    'document',
    'globalThis',
  ])
    if (new RegExp(`\\b${banned}\\b`).test(code))
      fail(
        `${where}: uses ${banned}; a component reads only the skeleton (${SKELETON.join(', ')})`
      );
  if (/<!--|<\/script/i.test(source)) fail(`${where}: may not contain <!-- or </script`);
}

/** A component page's data block: `{schema, kind, tag, props, slots, examples, source, css}`. */
export function validateComponent(doc, where = 'component') {
  checkSchema(doc, where);
  if (doc.kind !== 'component') fail(`${where}: kind is not component`);
  if (typeof doc.tag !== 'string' || !/^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(doc.tag))
    fail(`${where}: tag must be lowercase words joined by hyphens`);
  if (!doc.props || typeof doc.props !== 'object') fail(`${where}: props must be an object`);
  for (const [name, spec] of Object.entries(doc.props)) {
    propType(spec);
    if (!/^[a-z][a-z0-9-]*$/.test(name) || GLOBAL_ATTRIBUTES.test(name))
      fail(`${where}: prop ${name} is not a free attribute name`);
    if (spec.default !== undefined && spec.enum && !spec.enum.includes(spec.default))
      fail(`${where}: ${name} default is outside its enum`);
  }
  if (!Array.isArray(doc.slots) || !doc.slots.includes('default'))
    fail(`${where}: slots must list default`);
  checkSource(doc.source, `${where} source`);
  if (typeof doc.css !== 'string' || /<!--|<\/style/i.test(doc.css))
    fail(`${where}: css must be text without <!-- or </style`);
}

// One library's source and lowered script, and every added library of a release together, peers
// included (#8033, accepted by the Core lead). Native Colab's fetch cap is the same per-library number.
export const USER_LIBRARY_BYTES = 1024 * 1024;
export const USER_LIBRARY_TOTAL_BYTES = 2 * 1024 * 1024;
export const USER_LIBRARY_COUNT = 8;
/** The peer modules an added library may import (#8033), each stored once as its own library. */
export const USER_LIBRARY_PEERS = Object.freeze(['@emotion/react', '@emotion/styled']);
const USER_LIBRARY_ALIAS = /^[a-z][a-z0-9-]{0,63}$/;
const PACKAGE_NAME = /^(?:@[a-z0-9][a-z0-9._-]*\/)?[a-z0-9][a-z0-9._-]*$/;
const VERSION_NUMBER = '(?:0|[1-9]\\d*)';
const PACKAGE_VERSION = new RegExp(
  `^${VERSION_NUMBER}\\.${VERSION_NUMBER}\\.${VERSION_NUMBER}(?:-[a-zA-Z0-9-]+(?:\\.[a-zA-Z0-9-]+)*)?$`
);
export function validLibraryPackage(name, version) {
  return typeof name === 'string' && name.length <= 214 && PACKAGE_NAME.test(name) &&
    typeof version === 'string' && version.length <= 64 && PACKAGE_VERSION.test(version) &&
    (!version.includes('-') || version.slice(version.indexOf('-') + 1).split('.')
      .every((part) => !/^0\d+$/.test(part)));
}

export function validUserLibraryAlias(name) {
  return typeof name === 'string' && USER_LIBRARY_ALIAS.test(name) && !Object.hasOwn(BUILTIN_LIBRARIES, name);
}

export function userLibrarySourceUrl(name, version) {
  return `https://esm.sh/${name}@${version}?bundle&external=react,react-dom&target=es2022`;
}

/** Validate the same capability rules for authoring documents and untrusted stored bundles. */
export function validateCapabilities(bundle, prefixed = true) {
  if (!bundle || !Array.isArray(bundle.components) || typeof bundle.prefix !== 'string')
    fail('Invalid component capabilities');
  const { runtime, prefix, components } = bundle;
  const users = new Set((bundle.userLibraries ?? []).map((library) => library.name));
  const tags = components.map((doc) => doc?.tag);
  if (tags.some((tag) => typeof tag !== 'string') || new Set(tags).size !== tags.length)
    fail('two components share a tag or have an invalid tag');
  for (const doc of components) {
    for (const [field, allowed] of [
      ['parts', SHARED_PARTS],
      ['data', DATA_CAPABILITIES],
    ]) {
      const names = doc[field];
      if (names === undefined) continue;
      if (!['3', '4', '5'].includes(runtime))
        fail(`${doc.tag}: ${field === 'parts' ? 'shared parts' : 'data capabilities'} require runtime 3`);
      if (!Array.isArray(names) || new Set(names).size !== names.length ||
          names.some((name) => typeof name !== 'string' || !allowed.includes(name)))
        fail(`${doc.tag}: unknown or duplicate ${field === 'parts' ? 'shared part' : 'data capability'}`);
    }
    const ui = doc.uiParts;
    if (ui !== undefined && (!['4', '5'].includes(runtime) || !Array.isArray(ui) ||
        new Set(ui).size !== ui.length ||
        ui.some((name) => typeof name !== 'string' || !UI_PARTS.includes(name))))
      fail(`${doc.tag}: unknown or duplicate UI part`);
    const libraries = doc.libraries;
    if (libraries !== undefined && (runtime !== '5' || !Array.isArray(libraries) ||
        new Set(libraries).size !== libraries.length ||
        libraries.some((name) => typeof name !== 'string' ||
          (!Object.hasOwn(BUILTIN_LIBRARIES, name) && !users.has(name)))))
      fail(`${doc.tag}: unknown or duplicate library`);
    const required = doc.requires;
    if (required === undefined) continue;
    if (!['3', '4', '5'].includes(runtime) || !Array.isArray(required) ||
        new Set(required).size !== required.length || required.some((tag) => {
          if (typeof tag !== 'string') return true;
          const actual = prefixed ? `${prefix}-${tag}` : tag;
          return actual === doc.tag || !tags.includes(actual);
        }))
      fail(`${doc.tag}: invalid or missing component dependency`);
  }
}

/**
 * The release bundle: the system's tokens and every component, named by its own SHA-256. It also
 * carries what an agent reads to use the release (`tmt colab design show`): the principles and
 * each component's examples, with the system's own tags.
 */
export async function buildBundle(system, config, components, sha256Hex, userLibraries = []) {
  validateSystem(config, config.name);
  components.forEach((doc, index) => validateComponent(doc, `component ${index + 1}`));
  validateCapabilities({ runtime: config.runtime, prefix: config.prefix, components, userLibraries }, false);
  const libraries = libraryVersions(components);
  const body = {
    schema: SCHEMA,
    system,
    name: config.name,
    version: config.version,
    runtime: config.runtime,
    prefix: config.prefix,
    tokensCss: config.tokens.css,
    principles: config.principles ?? null,
    ...(config.runtime === '5' ? { libraries } : {}),
    ...(userLibraries.length ? { userLibraries } : {}),
    components: components.map((doc) => ({
      tag: `${config.prefix}-${doc.tag}`,
      props: doc.props,
      slots: doc.slots,
      ...(doc.parts === undefined ? {} : { parts: doc.parts }),
      ...(doc.data === undefined ? {} : { data: doc.data }),
      ...(doc.uiParts === undefined ? {} : { uiParts: doc.uiParts }),
      ...(doc.libraries === undefined ? {} : { libraries: doc.libraries }),
      ...(doc.requires === undefined ? {} : { requires: doc.requires }),
      examples: (doc.examples ?? []).map(({ title, markup }) => ({
        title,
        markup: markup.replaceAll('tmt-ui-', `${config.prefix}-`),
      })),
      css: doc.css,
      code: doc.source.replace(/^export default /m, 'return '),
    })),
  };
  validateLibraryManifest(body);
  return { ...body, hash: `sha256-${await sha256Hex(JSON.stringify(body))}` };
}

function libraryVersions(components) {
  return Object.entries(BUILTIN_LIBRARIES)
    .filter(([name]) => components.some((component) => component.libraries?.includes(name)))
    .map(([name, { version }]) => ({ name, version }));
}

/** Validate the exact group projection independently of which versions this build carries. */
export function validateLibraryManifest(bundle) {
  if (bundle.runtime !== '5') {
    if (bundle.libraries !== undefined || bundle.userLibraries !== undefined)
      fail('Libraries require runtime 5');
    return;
  }
  const expected = libraryVersions(bundle.components);
  if (!Array.isArray(bundle.libraries) || bundle.libraries.length !== expected.length ||
      bundle.libraries.some((library, index) => !library ||
        Object.keys(library).length !== 2 || library.name !== expected[index].name ||
        typeof library.version !== 'string' || library.version.length > 128 ||
        !/^(?:@[a-z0-9._-]+\/)?[a-z0-9._-]+@\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?(?:\+[a-zA-Z0-9.-]+)?$/.test(library.version)))
    fail('Invalid built-in library manifest');
  const added = bundle.userLibraries;
  if (added === undefined) return;
  if (!Array.isArray(added) || !added.length || added.length > USER_LIBRARY_COUNT)
    fail('Invalid added library manifest');
  const names = new Set();
  let bytes = 0;
  const encoder = new TextEncoder();
  // A peer is valid with no component naming it when a later library names it as a peer.
  const peerNames = new Set(added.flatMap((item) => Object.values(item?.peers ?? {})));
  for (const item of added) {
    const peers = item?.peers;
    if (peers !== undefined && (!peers || typeof peers !== 'object' || Array.isArray(peers) ||
        !Object.keys(peers).length || Object.entries(peers).some(([pkg, alias]) =>
          !USER_LIBRARY_PEERS.includes(pkg) || !names.has(alias) ||
          added.find((other) => other?.name === alias)?.package !== pkg)))
      fail('Invalid added library manifest');
    if (!item || Object.keys(item).length !== (peers === undefined ? 6 : 7) || !validUserLibraryAlias(item.name) ||
        names.has(item.name) || !validLibraryPackage(item.package, item.version) ||
        item.sourceUrl !== userLibrarySourceUrl(item.package, item.version) ||
        typeof item.sha256 !== 'string' || !/^[0-9a-f]{64}$/.test(item.sha256) ||
        typeof item.script !== 'string' || !item.script || item.script.length > USER_LIBRARY_BYTES ||
        /<!--|<script|<\/script/i.test(item.script) ||
        (!peerNames.has(item.name) &&
          !bundle.components.some((component) => component.libraries?.includes(item.name))))
      fail('Invalid added library manifest');
    names.add(item.name);
    bytes += encoder.encode(item.script).byteLength;
    if (bytes > USER_LIBRARY_TOTAL_BYTES) fail('Added libraries exceed the bundle limit');
  }
}

/** The one component tag within two single-character edits of an unknown one with the system's
 * prefix, if exactly one is nearest; the CLI page check suggests the same (#6716). */
export function nearestTag(tag, prefix, tags) {
  const name = tag.startsWith(prefix) ? tag.slice(prefix.length) : undefined;
  if (name === undefined || !/^[\x00-\x7f]*$/.test(name) || name.length > 64) return undefined;
  let best = 3;
  let suggestion;
  for (const candidate of tags) {
    if (!candidate.startsWith(prefix)) continue;
    const other = candidate.slice(prefix.length);
    if (Math.abs(name.length - other.length) > 2) continue;
    const row = Array.from({ length: other.length + 1 }, (_, j) => j);
    for (let i = 0; i < name.length; i++) {
      let diagonal = row[0];
      row[0] = i + 1;
      for (let j = 0; j < other.length; j++) {
        const previous = row[j + 1];
        row[j + 1] = Math.min(diagonal + (name[i] === other[j] ? 0 : 1), previous + 1, row[j] + 1);
        diagonal = previous;
      }
    }
    const distance = row[other.length];
    if (distance < best) {
      best = distance;
      suggestion = candidate;
    } else if (distance === best) suggestion = undefined;
  }
  return suggestion;
}

/**
 * The page check for design-system markup. `elements` is every element of the page as
 * `{tag, attrs}`; `pin` is the page's `tmt-ds` pin or null; `bundle` is the pinned bundle or null
 * when it cannot be read. `pageElements` lists the host's own page elements, which belong to no
 * design system; Colab passes its contract list (contracts/vectors/page-elements-v1.json). Each
 * finding is `{code, tag, attribute?, index}`. A `style` element carries its CSS as `text`.
 *
 * Besides its components, a pinned page is checked for what draws nothing or paints the wrong
 * theme (#7244): a `data-tmt-ds-scope` stage is a size container, so one whose own style sets no
 * height collapses to nothing; and a `--tmt-ui-*` property the release never names falls back to
 * whatever the author wrote after it, a light colour in a dark stage.
 */
export function checkElements(elements, pin, bundle, pageElements = []) {
  const own = new Set(pageElements);
  const findings = [];
  const candidates = elements
    .map((element, index) => ({ ...element, index }))
    .filter(({ tag }) => tag.includes('-') && !own.has(tag));
  if (!pin) {
    for (const { tag, index } of candidates)
      if (tag.startsWith('tmt-ui-')) {
        findings.push({ code: 'ds-not-pinned', tag, index });
      }
    return findings;
  }
  if (!bundle) return [{ code: 'unknown-ds-release', tag: 'meta', index: -1, system: pin.system }];
  const components = new Map(bundle.components.map((component) => [component.tag, component]));
  const system = pin.system;
  for (const { tag, attrs, index } of candidates) {
    const component = components.get(tag);
    if (!component) {
      const near = nearestTag(tag, `${bundle.prefix}-`, [...components.keys()]);
      findings.push({
        code: tag.startsWith(`${bundle.prefix}-`) ? 'unknown-ds-component' : 'ds-prefix-mismatch',
        tag,
        index,
        system,
        ...(near ? { near } : {}),
      });
      continue;
    }
    for (const [name, value] of Object.entries(attrs)) {
      if (GLOBAL_ATTRIBUTES.test(name)) continue;
      const spec = component.props[name];
      const valid =
        spec &&
        (spec.type === 'boolean'
          ? value === '' || value === name
          : !spec.enum || spec.enum.includes(value));
      if (valid) continue;
      // What the author gave and what the component takes, so the fix needs no other page (#6716).
      findings.push({
        code: 'invalid-ds-prop',
        tag,
        attribute: name,
        index,
        system,
        value,
        ...(!spec ? {} : spec.type === 'boolean' ? { boolean: true } : { allowed: spec.enum }),
      });
    }
  }
  const tokens = releaseTokens(bundle);
  const sized = sizedSelectors(elements);
  elements.forEach(({ tag, attrs, text }, index) => {
    if (
      Object.hasOwn(attrs, 'data-tmt-ds-scope') &&
      !sizesItself(attrs.style) &&
      !(attrs.class ?? '').split(/\s+/).some((name) => name && sized.has(`.${name}`)) &&
      !(attrs.id && sized.has(`#${attrs.id}`))
    )
      findings.push({ code: 'ds-scope-unsized', tag, index, system });
    // A system whose CSS names no `--tmt-ui-*` property has no such tokens to check against.
    if (!tokens.size) return;
    const css = `${attrs.style ?? ''}\n${tag === 'style' ? (text ?? '') : ''}`;
    for (const token of new Set([...css.matchAll(TOKEN_USE)].map((match) => match[1]))) {
      if (tokens.has(token)) continue;
      const near = nearestTag(token, '--tmt-ui-', [...tokens]);
      findings.push({ code: 'unknown-ds-token', tag, index, system, token, ...(near ? { near } : {}) });
    }
  });
  return findings;
}

/** The properties that give a stage a block size of its own. */
const STAGE_SIZES = new Set(['height', 'block-size', 'min-height', 'min-block-size', 'aspect-ratio']);
/** Values that leave a stage with no size of its own (#7287). */
const NO_SIZE = new Set(['', 'auto', 'initial', 'inherit', 'unset', 'revert', 'revert-layer']);
/** Whether some declarations (a `style` attribute or a rule's body) give an element a block size:
 * a size property with a real value. `sizes_itself` in the Rust page check is the same rule. */
const sizesItself = (style = '') =>
  style.split(';').some((declaration) => {
    const colon = declaration.indexOf(':');
    if (colon <= 0 || !STAGE_SIZES.has(declaration.slice(0, colon).trim().toLowerCase()))
      return false;
    const value = declaration
      .slice(colon + 1)
      .replace(/!\s*important\s*$/i, '')
      .trim()
      .toLowerCase();
    return !NO_SIZE.has(value);
  });
/** The `.class` and `#id` selectors the page's own `<style>` rules size (#7287): a rule's selector
 * list entry must be exactly one class or one ID. `sized_selectors` in the Rust page check. */
const sizedSelectors = (elements) => {
  const sized = new Set();
  for (const { tag, text } of elements) {
    if (tag !== 'style' || !text) continue;
    const css = text.replace(/\/\*[\s\S]*?\*\//g, '');
    for (const [, selectors, body] of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      if (!sizesItself(body)) continue;
      for (const selector of selectors.split(',')) {
        const simple = selector.trim();
        if (/^[.#][A-Za-z_-][\w-]*$/.test(simple)) sized.add(simple);
      }
    }
  }
  return sized;
};
/** A `var()` read of a `--tmt-ui-*` property. */
const TOKEN_USE = /var\(\s*(--tmt-ui-[A-Za-z0-9_-]+)/g;
/** Every `--tmt-ui-*` property a release's CSS defines or reads: the tokens a page may read. */
export function releaseTokens(bundle) {
  const css = [bundle.tokensCss, ...bundle.components.map((component) => component.css)].join('\n');
  return new Set(css.match(/--tmt-ui-[A-Za-z0-9_-]+/g) ?? []);
}

/** The finding texts both page checks render (#6716): this file's frame lines and the CLI's
 * messages and fixes come from `finding-texts.json`, filled with the finding's own values. */
export const FINDING_TEXTS = findingTexts;
const fill = (template, f) =>
  template.replace(/\{(\w+)\}/g, (_, name) =>
    name === 'prop'
      ? f.attribute
      : name === 'allowed'
        ? f.allowed.join(', ')
        : String(f[name]),
  );
/** Which fix a finding takes: the nearest tag or the list, the values allowed, or the lock. */
const fixOf = (f) =>
  f.code === 'unknown-ds-release'
    ? 'lock'
    : f.code === 'invalid-ds-prop'
      ? f.allowed
        ? 'allowed'
        : f.boolean
          ? 'boolean'
          : 'unknown'
      : f.near
        ? 'near'
        : 'list';
/** A finding's message and fix, as both checks word them. */
export function findingParts(f) {
  const texts = findingTexts.codes[f.code];
  const fix = texts.fix[fixOf(f)];
  return { message: fill(texts.message, f), fix: fix === undefined ? '' : fill(fix, f) };
}
/** One line per finding, for people: the element, then its message and fix. The CLI names the
 * element in its own column. */
export const findingText = Object.fromEntries(
  Object.keys(findingTexts.codes).map((code) => [
    code,
    (f) => {
      const { message, fix } = findingParts(f);
      const text = fix ? `${message} ${fix}` : message;
      return code === 'ds-not-pinned' || code === 'unknown-ds-release' ? text : `<${f.tag}>: ${text}`;
    },
  ]),
);
