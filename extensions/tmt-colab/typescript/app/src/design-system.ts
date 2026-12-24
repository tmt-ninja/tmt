/**
 * Design systems on pages (#5821, Colab baea16b8): a page names its system with
 * `<meta name="tmt-ds" content="<system>">` and follows the system's live draft (#5967), or locks
 * one release with `content="<system>@<version>#sha256-…"`, and writes its components as
 * `<prefix>-<tag>` elements. The parent resolves and verifies the bundle and hands the frame the
 * `{script, style}` that defines those elements on the page runtime's React; the skeleton glue
 * below supports runtimes 2 through 5 and ships with the app, never in a bundle.
 */

import type { PageMarkup } from './page-markup.js';
import { runtimeChunkNames, runtimeHasLibraries, usedComponents } from './runtime-chunks.js';
import {
  checkElements,
  findingText,
  validateCapabilities,
  validateLibraryManifest,
  USER_LIBRARY_TOTAL_BYTES,
  type LibraryVersion,
  type UserLibraryArtifact,
  type Bundle,
  type Finding,
} from '../../../../../design/systems/compiler.mjs';
import { elements as ownElements } from '../../../contracts/vectors/page-elements-v1.json';

/** Runtime 2's skeleton remains supported unchanged alongside runtime 3. */
export const SKELETON_RUNTIME = '2';
export const supportsRuntime = (runtime: string) =>
  [SKELETON_RUNTIME, '3', '4', '5'].includes(runtime);
const MARKER = 'tmt-ds';
/** The bootstrap's caps for the two strings, mirrored in renderer.html. The script carries the
 * release's added libraries inline (#8033), so its cap is their total plus the 512 KiB the system's
 * own code had (escaping adds about 4% to a library, measured on @mui/material). */
export const DS_SCRIPT_BYTES = USER_LIBRARY_TOTAL_BYTES + 512 * 1024;
export const DS_STYLE_BYTES = 512 * 1024;

/** A page's pin: the system, and the release it is locked to; without a lock it follows the draft. */
export interface DesignSystemPin {
  readonly system: string;
  readonly lock?: DesignSystemLock;
}
export interface DesignSystemLock {
  readonly version: string;
  readonly hash: string;
}
export interface DesignSystemProp {
  readonly enum?: readonly string[];
  readonly type?: 'boolean' | 'string';
  readonly default?: string;
}
export interface DesignSystemComponent {
  readonly tag: string;
  readonly props: Readonly<Record<string, DesignSystemProp>>;
  readonly slots: readonly string[];
  readonly parts?: readonly string[];
  readonly data?: readonly string[];
  readonly uiParts?: readonly string[];
  readonly libraries?: readonly string[];
  readonly requires?: readonly string[];
  readonly css: string;
  readonly code: string;
}
export interface DesignSystemBundle {
  readonly schema: number;
  readonly system: string;
  readonly name: string;
  readonly version: string;
  readonly runtime: string;
  readonly prefix: string;
  readonly tokensCss: string;
  readonly libraries?: readonly LibraryVersion[];
  readonly userLibraries?: readonly UserLibraryArtifact[];
  readonly components: readonly DesignSystemComponent[];
  readonly hash: string;
}
/** What the frame bootstrap writes after the page runtime. */
export interface FrameDesignSystem {
  readonly script: string;
  readonly style: string;
  /** A host-generated notice rather than a compiled design system. */
  readonly failure?: DesignSystemFailure;
  /** Host-only admission derived from the verified bundle, never from page markup alone. */
  readonly pageViewTags?: readonly string[];
  readonly pageDataTags?: readonly string[];
  /** The page runtime's chunks this page needs (#6085), from the verified bundle; the base alone
   * when absent. */
  readonly runtimeChunks?: readonly string[];
  /** Whether any component active on this page references utility classes in its code (#8043). */
  readonly componentsUseUtilities?: boolean;
  /** A mockup's Tailwind layer of the system's own tokens (#7828), from the verified bundle. */
  readonly tailwindTheme?: string;
}
function supportsCapabilities(bundle: DesignSystemBundle): boolean {
  try {
    validateCapabilities(bundle);
    validateLibraryManifest(bundle);
    return true;
  } catch {
    return false;
  }
}

/** `<system>` or `<system>@<version>#<hash>`; the system is its root page's id. */
const PIN = /^([A-Za-z0-9_-]{1,128})(?:@(\d+\.\d+\.\d+)#(sha256-[0-9a-f]{64}))?$/;
/** A pin's content from a system and an optional lock (`follow`, or `<version>#<hash>`), or null
 * when they are not a pin's grammar: the frame is never handed a pin it would not parse itself. */
export function pinContent(system: unknown, lock?: unknown): string | null {
  const content =
    lock === undefined || lock === 'follow'
      ? `${String(system)}`
      : `${String(system)}@${String(lock)}`;
  return typeof system === 'string' &&
    (lock === undefined || typeof lock === 'string') &&
    PIN.test(content)
    ? content
    : null;
}
/** A pin from a `<meta name="tmt-ds">` content, or null when it is not a pin's grammar. */
export function parsePin(content: string | null | undefined): DesignSystemPin | null {
  const match = content ? PIN.exec(content.trim()) : null;
  if (!match) return null;
  return match[2]
    ? { system: match[1]!, lock: { version: match[2], hash: match[3]! } }
    : { system: match[1]! };
}
/** The page's pin: the first `<meta name="tmt-ds">` in document order, parsed with scripting off. */
export const designSystemPin = (page: PageMarkup): DesignSystemPin | null =>
  parsePin(pinElement(page)?.getAttribute('content'));
/** The text test keeps a page that names no system from being parsed for it. */
const pinElement = (page: PageMarkup): Element | null =>
  page.source.includes(MARKER) ? page.document.querySelector(`meta[name="${MARKER}"]`) : null;
/** Whether the page names a design system at all, pinned well or not. */
export const namesDesignSystem = (page: PageMarkup): boolean => pinElement(page) !== null;

/** What a bundle's own hash covers: its JSON without the `hash` field, in written key order. */
export function bundleBody(bundle: DesignSystemBundle): string {
  const { hash: _hash, ...body } = bundle;
  return JSON.stringify(body);
}
/** The bundle's own hash: SHA-256 over `bundleBody`. */
export async function bundleHash(bundle: DesignSystemBundle): Promise<string> {
  const digest = await crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(bundleBody(bundle)),
  );
  return `sha256-${[...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, '0')).join('')}`;
}

export type DesignSystemFailure =
  | 'unknown-release'
  | 'hash-mismatch'
  | 'newer-runtime'
  | 'newer-schema'
  | 'draft-broken'
  | 'runtime-mismatch'
  | 'library-unavailable';
/** A draft that does not compile, naming what to fix in Design. */
export class DesignDraftError extends Error {}
export class DesignLibraryUnavailable extends DesignDraftError {}
/** Where a page's bundle comes from, read by the caller with the access it has. */
export interface DesignSystemSource {
  /** A locked release: the system root page's release attachment. Undefined when the release or
   * its attachment cannot be read; the renderer verifies the bytes. */
  release(system: string, lock: DesignSystemLock): Promise<DesignSystemBundle | undefined>;
  /** The system's live draft, compiled as publish compiles it. Throws `DesignDraftError`. */
  draft(system: string): Promise<DesignSystemBundle>;
  /** Calls `changed` when the system's draft may have changed; returns the stop. */
  watch(system: string, changed: () => void): () => void;
}

/** The built-in system's ID in a pin: `tmt-gui`, no page behind it. */
export const BUILT_IN_SYSTEM = 'tmt-gui';
/** The built-in tmt GUI release ships with the app: every install can use it (#5921). Its draft is
 * that release: it has no pages to edit. */
export const builtIn = () =>
  import('../../../../../design/systems/tmt-gui/generated/bundle.json').then(
    ({ default: bundle }) => bundle as unknown as DesignSystemBundle,
  );
export const readerDesignSystem: DesignSystemSource = {
  release: builtIn,
  draft: builtIn,
  watch: () => () => {},
};

/** Whether `bundle`, whose own hash is `hash`, is the release `lock` names and this TMT can draw it. */
export function verifyRelease(
  bundle: DesignSystemBundle | undefined,
  lock: DesignSystemLock,
  hash: (bundle: DesignSystemBundle) => string | undefined,
): DesignSystemBundle | DesignSystemFailure {
  if (!bundle || bundle.version !== lock.version) return 'unknown-release';
  if (bundle.schema > 1) return 'newer-schema';
  if (bundle.hash !== lock.hash || hash(bundle) !== lock.hash) return 'hash-mismatch';
  if (!supportsRuntime(bundle.runtime) || !supportsCapabilities(bundle)) return 'newer-runtime';
  return bundle;
}

/** The verified bundle a locked pin names, or why it cannot be used. */
export async function resolveDesignSystem(
  system: string,
  lock: DesignSystemLock,
  source: DesignSystemSource,
): Promise<DesignSystemBundle | DesignSystemFailure> {
  const bundle = await source.release(system, lock).catch(() => undefined);
  const hash = bundle && bundle.version === lock.version ? await bundleHash(bundle) : undefined;
  return verifyRelease(bundle, lock, () => hash);
}

const notices: Record<DesignSystemFailure, string> = {
  'unknown-release': 'This page pins a design system release this TMT does not have.',
  'hash-mismatch': 'This page’s design system bundle does not match its pin.',
  'newer-runtime': 'This page needs a newer TMT to show its components.',
  'newer-schema': 'This page needs a newer TMT to show its components.',
  'draft-broken': 'This page’s design system draft does not compile. Fix it in Design.',
  'library-unavailable':
    'This page’s pinned design system libraries are unavailable in this TMT build.',
  'runtime-mismatch':
    'This copy’s page runtime does not match its build, so its components cannot be drawn.',
};
/** A frame script's body, run once the page has parsed: at once when it is injected later (#6157). */
const onParsed = (body: string) =>
  `(()=>{const run=()=>{${body}};document.readyState==='loading'?addEventListener('DOMContentLoaded',run,{once:true}):run();})();`;
export const closes = (text: string, tag: string) =>
  text.includes('<!--') || text.toLowerCase().includes(`</${tag}`);
/** A frame script that only says why the components cannot be drawn. */
export function noticeFrame(
  failure: DesignSystemFailure,
  detail?: string,
  message = notices[failure],
): FrameDesignSystem {
  const text = JSON.stringify(detail ? `${message} ${detail}` : message).replace(/</g, '\\u003c');
  return {
    style: '',
    failure,
    script: onParsed(
      `const n=document.createElement('p');n.setAttribute('data-tmt-ds-notice','');n.setAttribute('role','alert');n.textContent=${text};document.body.prepend(n);`,
    ),
  };
}

/** Whether the page writes an element of the TMT prefix, pinned or not (the page check's reach). */
export const writesDesignSystemTags = (source: string) => /<tmt-ui-[a-z]/i.test(source);

/** Every element of the page as `{tag, attrs}`, parsed inertly. */
/** The design-system page check with Colab's own page elements skipped, from the contract's list. */
export const checkPageElements = (
  elements: Parameters<typeof checkElements>[0],
  pin: Parameters<typeof checkElements>[1],
  bundle: Bundle | null,
) => checkElements(elements, pin, bundle, ownElements);

/** Every element under a root as `{tag, attrs}`, a `style` element with its CSS as `text`. */
export const bodyElements = (body: Element) =>
  [...body.querySelectorAll('*')].map((element) => ({
    tag: element.localName,
    attrs: Object.fromEntries([...element.attributes].map((a) => [a.name, a.value])),
    ...(element.localName === 'style' ? { text: element.textContent ?? '' } : {}),
  }));
/** Every element of the page's source as `{tag, attrs}`, parsed inertly: a leading `style` the
 * parser puts in the head is the author's too. */
export const pageElements = (page: PageMarkup) => bodyElements(page.document.documentElement);

/** A frame script that lists the page check's findings at the top of the page. */
export function findingsScript(findings: readonly Finding[]): string {
  if (!findings.length) return '';
  const lines = JSON.stringify(
    findings.map((finding) => findingText[finding.code](finding)),
  ).replace(/</g, '\\u003c');
  return onParsed(
    `const box=document.createElement('aside');box.setAttribute('data-tmt-ds-findings','');box.setAttribute('role','status');box.setAttribute('aria-label','Design system check');box.style.cssText='margin:0 0 12px;padding:8px 12px;border:1px solid var(--tmt-ui-color-waiting,#8a5a08);border-radius:6px;font:13px/1.4 system-ui,sans-serif;color:inherit';const list=document.createElement('ul');list.style.cssText='margin:0;padding-left:18px';for(const line of ${lines}){const item=document.createElement('li');item.textContent=line;list.append(item);}box.append(list);document.body.prepend(box);`,
  );
}

/** Each locked pin's outcome for the session, by the whole pin: a verified bundle or the failure.
 * A release never changes under its pin, and a pin that failed is not fetched again until a
 * reload, so one page's bad pin can never stand in for another release, and a dead pin costs one
 * read. A draft changes, so its source keeps (and drops) its own compiled bundle. */
const outcomes = new Map<string, Promise<DesignSystemBundle | DesignSystemFailure>>();
type Outcome = DesignSystemBundle | { failure: DesignSystemFailure; detail?: string };
function outcome(pin: DesignSystemPin, from: DesignSystemSource): Promise<Outcome> {
  const { system, lock } = pin;
  if (!lock)
    return from.draft(system).then(
      (bundle) =>
        supportsRuntime(bundle.runtime) && supportsCapabilities(bundle)
          ? bundle
          : { failure: 'newer-runtime' },
      (error: unknown) => ({
        failure: error instanceof DesignLibraryUnavailable ? 'library-unavailable' : 'draft-broken',
        ...(error instanceof DesignDraftError && { detail: error.message }),
      }),
    );
  const key = `${system}@${lock.version}#${lock.hash}`;
  let result = outcomes.get(key);
  if (!result) outcomes.set(key, (result = resolveDesignSystem(system, lock, from)));
  return result.then((value) => (typeof value === 'string' ? { failure: value } : value));
}
/** The pin's verified bundle (the draft's, for a pin with no lock), or why there is none. It waits
 * as long as the read does: a slow read is still loading, and only a read that fails (an unreadable
 * release, a bad hash, a draft that does not compile) draws a notice. */
export const pinnedBundle = (pin: DesignSystemPin, from: DesignSystemSource) => outcome(pin, from);

/** The system a page follows live (its pin has no lock), for the renderer to watch. */
export function followedSystem(page: PageMarkup): string | undefined {
  const pin = designSystemPin(page);
  return pin && !pin.lock ? pin.system : undefined;
}

/** The Design docs chrome (the article, stages and snippets of a component page), scoped to
 * `.tmt-design-docs`. The Design tab owns it: a page that draws in that wrapper gets it whatever its
 * system, so a system with no CSS of its own (tmt-tui's) draws its docs as the tmt GUI does. It is
 * read only when a page needs it, as its own chunk (#6272). */
const usesDocsChrome = (source: string) => /\btmt-design-docs\b/.test(source);
const docsChrome = () => import('./design-docs-chrome.js').then((module) => module.default);

const COMPONENT_UTILITY_CLASS = /\bclass(?:Name)?\b/;
const componentUsesUtilities = (component: DesignSystemComponent) =>
  COMPONENT_UTILITY_CLASS.test(component.code);
const isScriptedPage = (source: string) => /<script|\bon[a-z]+\s*=/i.test(source);

/** The frame's design system for a page, or undefined when it needs none: the components of the
 * draft or locked release, the page check's findings, or the notice that they cannot be used. */
/** Tailwind's theme namespaces a system token may name to get utilities (#7828); breakpoints are
 * left out, so a system never changes a mockup's responsive steps. */
const TAILWIND_NAMESPACES =
  /^--(?:color|font|text|font-weight|tracking|leading|radius|shadow|inset-shadow|drop-shadow|text-shadow|blur|spacing|ease|animate|aspect)(?:-[a-z0-9][a-z0-9-]*)?$/;
const THEME_SELECTOR = /^(?::root|html)?(?:\[data-theme(?:=(?:'[a-z-]+'|"[a-z-]+"|[a-z-]+))?\])?$/;
const MAX_TAILWIND_TOKENS = 256;
const MAX_TAILWIND_BYTES = 64 * 1024;

/**
 * A mockup's Tailwind layer of a system's own tokens (#7828): each custom property the system's
 * `tokensCss` defines in a top-level `:root` or `[data-theme]` rule whose name is a Tailwind theme
 * namespace (`--color-primary`, `--radius-card`, ...), aliased to itself as `var()`, so its utilities
 * (`bg-primary`) follow the system's light and dark values. `reference` emits no variables of its
 * own; at most 256 names and 64 KiB. A system that names its tokens otherwise gets none.
 */
export function tailwindThemeLayer(tokensCss: string): string {
  const names = new Set<string>();
  const css = tokensCss.replace(/\/\*[\s\S]*?\*\//g, '');
  // A top-level rule: one at the start or right after another rule's `}`, never inside an at-rule.
  for (const rule of css.matchAll(/(?:^|(?<=\}))\s*([^{}@]+?)\s*\{([^{}]*)\}/g)) {
    const selectors = rule[1]!.split(',').map((selector) => selector.trim());
    if (!selectors.every((selector) => selector !== '' && THEME_SELECTOR.test(selector))) continue;
    for (const declaration of rule[2]!.matchAll(/(?:^|;)\s*(--[a-z0-9-]+)\s*:/g)) {
      const name = declaration[1]!;
      if (TAILWIND_NAMESPACES.test(name) && names.size < MAX_TAILWIND_TOKENS) names.add(name);
    }
  }
  if (!names.size) return '';
  const layer = `@theme inline reference {\n${[...names].map((name) => `  ${name}: var(${name});`).join('\n')}\n}\n`;
  return layer.length <= MAX_TAILWIND_BYTES ? layer : '';
}

/** The code and styles that draw a verified bundle, as their own chunk (#9095): the first paint of
 * a page that names no system never needs them. */
export const loadDesignFrame = () => import('./design-frame.js');
/** Both parts of a pinned page's design, read side by side: a page waits for the longer of the two. */
const designParts = (pin: DesignSystemPin, from: DesignSystemSource) =>
  Promise.all([pinnedBundle(pin, from), loadDesignFrame().catch(() => undefined)]);

async function ownStyle(from: DesignSystemSource): Promise<string> {
  const own = { system: BUILT_IN_SYSTEM };
  const [bundle, frames] = await designParts(own, from);
  return 'failure' in bundle || !frames ? '' : frames.framedOnce(bundle, own, []).style;
}

export async function loadDesignSystem(
  page: PageMarkup,
  from: DesignSystemSource | undefined,
): Promise<FrameDesignSystem | undefined> {
  const { source } = page;
  const named = namesDesignSystem(page);
  if (!named && !writesDesignSystemTags(source)) return undefined;
  const pin = designSystemPin(page);
  const elements = pageElements(page);
  if (!named) return { style: '', script: findingsScript(checkPageElements(elements, null, null)) };
  if (!pin || !from) return noticeFrame('unknown-release');
  if (from === readerDesignSystem && pin.system !== BUILT_IN_SYSTEM)
    return {
      ...noticeFrame(
        'unknown-release',
        undefined,
        'This page uses a design system that is not included in the share.',
      ),
      // The page keeps its text, in TMT's type and colors.
      style: await ownStyle(from),
    };
  const [bundle, frames] = await designParts(pin, from);
  if ('failure' in bundle) return noticeFrame(bundle.failure, bundle.detail);
  if (!runtimeHasLibraries(bundle.libraries)) return noticeFrame('library-unavailable');
  if (!frames)
    return noticeFrame(
      'unknown-release',
      undefined,
      'This page’s components could not load. Reload Colab to show them.',
    );
  const tags = new Set(elements.map((element) => element.tag));
  const subset = isScriptedPage(source)
    ? undefined
    : usedComponents(bundle.components, bundle.prefix, tags);
  const activeComponents = subset ?? bundle.components;
  const frame = frames.framedOnce(bundle, pin, subset);
  const findings = findingsScript(checkPageElements(elements, pin, bundle as unknown as Bundle));
  // In the system's layer, after its own rules, as the tmt GUI's bundle carried them before.
  const docs = usesDocsChrome(source) ? await docsChrome() : '';
  return {
    style: docs ? `${frame.style}\n@layer tmt-ui{${docs}}` : frame.style,
    script: `${frame.script}${findings}`,
    pageViewTags: activeComponents
      .filter((component) => component.parts?.includes('PageListTable'))
      .map((component) => component.tag),
    pageDataTags: activeComponents
      .filter((component) => component.data?.includes('page'))
      .map((component) => component.tag),
    runtimeChunks:
      activeComponents.length > 0 ? runtimeChunkNames(bundle.components, bundle.prefix, tags) : [],
    componentsUseUtilities: activeComponents.some(componentUsesUtilities),
    tailwindTheme: tailwindThemeLayer(bundle.tokensCss),
  };
}
