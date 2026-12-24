/**
 * Design systems on pages (#5821, Colab baea16b8): a page names its system with
 * `<meta name="tmt-ds" content="<system>">` and follows the system's live draft (#5967), or locks
 * one release with `content="<system>@<version>#sha256-…"`, and writes its components as
 * `<prefix>-<tag>` elements. The parent resolves and verifies the bundle and hands the frame the
 * `{script, style}` that defines those elements on the page runtime's React; the skeleton glue
 * below supports runtimes 2 through 5 and ships with the app, never in a bundle.
 */

import { runtimeChunkNames, runtimeHasLibraries, usedComponents } from './runtime-chunks.js';
import {
  checkElements,
  findingText,
  validateCapabilities,
  validateLibraryManifest,
  USER_LIBRARY_TOTAL_BYTES,
  type LibraryVersion,
  type UserLibraryArtifact,
  BLOCK_UI_PARTS,
  type Bundle,
  type Finding,
} from '../../../../../design/systems/compiler.mjs';
import { elements as ownElements } from '../../../contracts/vectors/page-elements-v1.json';
import pageListCss from '@tmt/browser-ui/page-list.css?inline';
import dataTableCss from '@tmt/browser-ui/data-table.css?inline';
import richInputCss from '@tmt/browser-ui/rich-input.css?inline';
import blocksCss from '@tmt/browser-ui/blocks.css?inline';
import treeCss from '@tmt/browser-ui/tree.css?inline';
import documentTabsCss from '@tmt/browser-ui/document-tabs.css?inline';
import workCss from '@tmt/browser-ui/work.css?inline';
import editorialCss from '@tmt/browser-ui/editorial.css?inline';

/** Runtime 2's skeleton remains supported unchanged alongside runtime 3. */
export const SKELETON_RUNTIME = '2';
const supportsRuntime = (runtime: string) => [SKELETON_RUNTIME, '3', '4', '5'].includes(runtime);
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
export function designSystemPin(source: string): DesignSystemPin | null {
  if (!source.includes(MARKER)) return null;
  return parsePin(
    new DOMParser()
      .parseFromString(source, 'text/html')
      .querySelector(`meta[name="${MARKER}"]`)
      ?.getAttribute('content'),
  );
}
/** Whether the page names a design system at all, pinned well or not. */
export const namesDesignSystem = (source: string) =>
  source.includes(MARKER) &&
  !!new DOMParser().parseFromString(source, 'text/html').querySelector(`meta[name="${MARKER}"]`);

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
const closes = (text: string, tag: string) =>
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

/** The frame's `{script, style}` for a verified bundle: one custom element per component, rendering
 * the component with the page runtime's React into the element's own light DOM. Slotted children
 * move, as DOM, into the rendered component; an element met while the page still parses waits for
 * its children, since the definitions run before the body. */
export function frameDesignSystem(
  bundle: DesignSystemBundle,
  pin: DesignSystemPin = { system: bundle.system },
  subset?: readonly DesignSystemComponent[],
): FrameDesignSystem {
  if (!supportsRuntime(bundle.runtime)) throw new Error('Unsupported design system runtime');
  validateCapabilities(bundle);
  validateLibraryManifest(bundle);
  const components = subset ?? bundle.components;
  const size = (text: string) => new TextEncoder().encode(text).byteLength;
  if (components.length === 0) {
    const style = `@layer tmt-ui{${bundle.tokensCss}}`;
    if (closes(style, 'style'))
      throw new Error('A design system bundle may not end its own element');
    if (size(style) > DS_STYLE_BYTES)
      throw new Error('A design system bundle is over the frame caps');
    return { script: '', style };
  }
  const meta = JSON.stringify(
    components.map(({ tag, props, slots, parts, data, uiParts, libraries }) => ({
      tag,
      props,
      slots,
      parts: parts ?? [],
      data: data ?? [],
      uiParts: uiParts ?? [],
      ...(bundle.runtime === '5' ? { libraries: libraries ?? [] } : {}),
    })),
  ).replace(/</g, '\\u003c');
  // An element is only its rendered component's host, except at the top of the page: there it is
  // the box the frame's column rules (width, inset) apply to, so it stands on the column with the text.
  const tags = components.map(({ tag }) => tag).join(',');
  const hasPageList = components.some((component) => component.parts?.includes('PageListTable'));
  const hasDataTable =
    hasPageList || components.some((component) => component.uiParts?.includes('DataTable'));
  const hasRichInput = components.some((component) => component.uiParts?.includes('RichInput'));
  const hasBlocks = components.some((component) =>
    component.uiParts?.some((part) => BLOCK_UI_PARTS.includes(part)),
  );
  const hasEditorial = components.some((component) =>
    component.uiParts?.includes('BrowserEditorial'),
  );
  const hasTree = components.some((component) => component.uiParts?.includes('BrowserTree'));
  const hasDocumentTabs = components.some((component) =>
    component.uiParts?.includes('BrowserDocumentTabs'),
  );
  const workParts = new Set([
    'WorkRow',
    'WorkOverview',
    'WorkRatio',
    'WorkDoneChart',
    'WorkFieldChips',
    'WorkNextLine',
  ]);
  const hasWork = components.some((component) =>
    component.uiParts?.some((part) => workParts.has(part)),
  );
  const sharedCss = `${hasWork ? workCss : ''}\n${hasPageList ? pageListCss : ''}\n${hasDataTable ? dataTableCss : ''}\n${hasRichInput ? richInputCss : ''}\n${hasBlocks ? blocksCss : ''}\n${hasEditorial ? editorialCss : ''}\n${hasTree ? treeCss : ''}\n${hasDocumentTabs ? documentTabsCss : ''}`;
  const style = `@layer tmt-ui{${bundle.tokensCss}\n:where(${tags}){display:contents}body>:where(${tags}){display:block}\n${sharedCss}\n${components.map(({ css }) => css).join('\n')}}`;
  const prefix = JSON.stringify(bundle.prefix).replace(/</g, '\\u003c');
  const pagePin = JSON.stringify({
    system: pin.system,
    version: pin.lock?.version ?? bundle.version,
    lock: pin.lock ? `${pin.lock.version}#${pin.lock.hash}` : 'follow',
  }).replace(/</g, '\\u003c');
  const installedLibraries = bundle.userLibraries?.length
    ? // In stored order, so a library's peers (#8033) are installed before it and passed in.
      `const installed=Object.create(null);for(const {name,sha256,script,peers} of ${JSON.stringify(
        bundle.userLibraries.map(({ name, sha256, script, peers }) => ({
          name,
          sha256,
          script,
          peers: peers ?? {},
        })),
      ).replace(
        /</g,
        '\\u003c',
      )}){const modules=Object.create(null);for(const [peer,alias] of Object.entries(peers)){if(!installed[alias]){${noticeFrame('library-unavailable').script}return;}modules[peer]=installed[alias];}const entry=t.loadLibrary?.(script,sha256,modules);if(!entry){${noticeFrame('library-unavailable').script}return;}installed[name]=entry;}Object.freeze(installed);`
    : '';
  // Build the author API only for runtime 5 and only from sealed runtime exports.
  const libraries =
    bundle.runtime === '5'
      ? `
const freezeEntries = entries => Object.freeze(Object.assign(Object.create(null), Object.fromEntries(entries)));
const libraryParts = (source, names) => source && names.every(name => Object.hasOwn(source, name))
  ? freezeEntries(names.map(name => [name, source[name]]))
  : undefined;
const layerNames = ['Dialog','DialogTrigger','DialogContent','DialogTitle','DialogDescription','Popover','PopoverTrigger','PopoverContent'];
const layers = t.ui?.UiTheme && layerNames.every(name => Object.hasOwn(t.ui, name))
  ? freezeEntries(layerNames.map(name => {
      const Part = t.ui[name];
      if (name !== 'Dialog' && name !== 'Popover') return [name, Part];
      const ThemedLayer = props => React.createElement(t.ui.UiTheme, null, React.createElement(Part, props));
      return [name, ThemedLayer];
    }))
  : undefined;
const builtins = {
  icons: libraryParts(t.icons, ['ArrowRight','Calendar','Check','ChevronDown','CircleHelp','Plus','Search','X']),
  layers,
  dates: t.libraries?.dates
};
const declaredLibraries = names => freezeEntries(names.map(name => [name, ${installedLibraries ? 'installed[name]??' : ''}builtins[name]]));`
      : '';
  const libraryBinding =
    bundle.runtime === '5' ? 'const libs=declaredLibraries(spec.libraries);' : '';
  const component =
    bundle.runtime === '5'
      ? 'Object.values(libs).some(value=>value===undefined)?Unavailable:factories[index](skeleton)'
      : 'factories[index](skeleton)';
  const script = `(()=>{const t=window.tmt;const meta=${meta},prefix=${prefix},pagePin=Object.freeze(${pagePin});
if(!t||!t.React||!t.html||!t.createRoot)return;
${installedLibraries}
const factories=[${components.map(({ code }) => `(function(){${code}})()`).join(',')}];
const React=t.React,cn=(...parts)=>parts.filter(Boolean).join(' ');
const Unavailable=()=>React.createElement('span',{role:'status','data-tmt-part-unavailable':''},'Part unavailable');
${libraries}
const pending=(delta)=>{globalThis.__tmtPartsPending=(globalThis.__tmtPartsPending||0)+delta;};
const Painted=({el,children})=>{React.useLayoutEffect(()=>{if(el.__tmtPending){el.__tmtPending=false;pending(-1);}},[el]);return children;};
const Nodes=({nodes})=>{const ref=React.useRef(null);React.useLayoutEffect(()=>{if(ref.current)ref.current.replaceChildren(...nodes);},[nodes]);return React.createElement('tmt-slot',{ref,style:{display:'contents'}});};
meta.forEach((spec,index)=>{if(customElements.get(spec.tag))return;const parts=new Proxy(Object.create(null),{get(_target,name){if(typeof name!=='string'||!spec.parts.includes(name))throw new Error('Undeclared shared part: '+String(name));return t.sharedParts&&Object.hasOwn(t.sharedParts,name)?t.sharedParts[name]:Unavailable;}});const data=new Proxy(Object.create(null),{get(_target,name){if(typeof name!=='string'||!spec.data.includes(name)||!t.sharedData||!Object.hasOwn(t.sharedData,name))throw new Error('Undeclared data capability: '+String(name));return t.sharedData[name];}});const ui=new Proxy(Object.create(null),{get(_target,name){if(typeof name!=='string'||!spec.uiParts.includes(name))throw new Error('Undeclared UI part: '+String(name));return t.ui&&Object.hasOwn(t.ui,name)?t.ui[name]:Unavailable;}});${libraryBinding}const skeleton=Object.freeze(${bundle.runtime === '5' ? '{React,html:t.html,cn,parts,data,prefix,ui,pagePin,libs}' : bundle.runtime === '4' ? '{React,html:t.html,cn,parts,data,prefix,ui,pagePin}' : bundle.runtime === '3' ? '{React,html:t.html,cn,parts,data,prefix}' : '{React,html:t.html,cn}'});const Component=${component};
customElements.define(spec.tag,class extends HTMLElement{static get observedAttributes(){return Object.keys(spec.props);}
connectedCallback(){if(document.readyState==='loading'){if(!this.waiting){this.waiting=true;document.addEventListener('DOMContentLoaded',()=>{if(this.isConnected)this.connectedCallback();},{once:true});}return;}if(!this.root){if(!this.slots){this.slots={};for(const node of [...this.childNodes]){const name=node.nodeType===1&&node.getAttribute('slot');const slot=name&&spec.slots.includes(name)?name:'default';(this.slots[slot]??=[]).push(node);node.remove();}}this.root=t.createRoot(this);this.__tmtPending=true;pending(1);}this.paint();}
disconnectedCallback(){if(this.__tmtPending){this.__tmtPending=false;pending(-1);}const root=this.root;if(root)queueMicrotask(()=>{if(!this.isConnected&&this.root===root){root.unmount();this.root=null;}});}
attributeChangedCallback(){if(this.root)this.paint();}
paint(){const props={};for(const [name,rule] of Object.entries(spec.props)){if(rule.type==='boolean')props[name]=this.hasAttribute(name);else if(this.hasAttribute(name))props[name]=this.getAttribute(name);}
for(const slot of spec.slots){const nodes=this.slots[slot];if(nodes&&nodes.length)props[slot==='default'?'children':slot]=React.createElement(Nodes,{nodes});}
this.root.render(React.createElement(Painted,{el:this},React.createElement(Component,props)));}});});})();`;
  if (closes(script, 'script') || closes(style, 'style'))
    throw new Error('A design system bundle may not end its own element');
  if (size(script) > DS_SCRIPT_BYTES || size(style) > DS_STYLE_BYTES)
    throw new Error('A design system bundle is over the frame caps');
  return { script, style };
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
export const pageElements = (source: string) =>
  bodyElements(new DOMParser().parseFromString(source, 'text/html').documentElement);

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
export function followedSystem(source: string): string | undefined {
  const pin = namesDesignSystem(source) ? designSystemPin(source) : null;
  return pin && !pin.lock ? pin.system : undefined;
}

/** The Design docs chrome (the article, stages and snippets of a component page), scoped to
 * `.tmt-design-docs`. The Design tab owns it: a page that draws in that wrapper gets it whatever its
 * system, so a system with no CSS of its own (tmt-tui's) draws its docs as the tmt GUI does. It is
 * read only when a page needs it, as its own chunk (#6272). */
const usesDocsChrome = (source: string) => /\btmt-design-docs\b/.test(source);
const docsChrome = () => import('./design-docs-chrome.js').then((module) => module.default);

/** The frame's script and style for a bundle, pin and component subset, built once per bundle
 * (#7449, #8043): a page of mockups on one system builds each used subset once, not once per
 * frame. A draft that changes is a new bundle, so it is built again, and an old bundle's entry
 * goes with it. */
const framed = new WeakMap<DesignSystemBundle, Map<string, FrameDesignSystem>>();
function framedOnce(
  bundle: DesignSystemBundle,
  pin: DesignSystemPin,
  subset?: readonly DesignSystemComponent[],
): FrameDesignSystem {
  const key = JSON.stringify([
    pin.system,
    pin.lock?.version,
    pin.lock?.hash,
    subset ? subset.map((component) => component.tag) : '*',
  ]);
  let byPin = framed.get(bundle);
  if (!byPin) framed.set(bundle, (byPin = new Map()));
  let frame = byPin.get(key);
  if (!frame) byPin.set(key, (frame = frameDesignSystem(bundle, pin, subset)));
  return frame;
}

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

async function ownStyle(from: DesignSystemSource): Promise<string> {
  const own = { system: BUILT_IN_SYSTEM };
  const bundle = await pinnedBundle(own, from);
  return 'failure' in bundle ? '' : framedOnce(bundle, own, []).style;
}

export async function loadDesignSystem(
  source: string,
  from: DesignSystemSource | undefined,
): Promise<FrameDesignSystem | undefined> {
  const named = namesDesignSystem(source);
  if (!named && !writesDesignSystemTags(source)) return undefined;
  const pin = named ? designSystemPin(source) : null;
  const elements = pageElements(source);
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
  const bundle = await pinnedBundle(pin, from);
  if ('failure' in bundle) return noticeFrame(bundle.failure, bundle.detail);
  if (!runtimeHasLibraries(bundle.libraries)) return noticeFrame('library-unavailable');
  const tags = new Set(elements.map((element) => element.tag));
  const subset = isScriptedPage(source)
    ? undefined
    : usedComponents(bundle.components, bundle.prefix, tags);
  const activeComponents = subset ?? bundle.components;
  const frame = framedOnce(bundle, pin, subset);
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
