/**
 * What a frame draws a design system with: the shared parts' styles as text and the script that
 * defines the components. Only a page that names a system needs it, so the app loads it when it
 * opens one, beside the system's bundle, and otherwise once it is idle (#9095). A standalone copy's
 * binder and the reader carry it in their own one file.
 */
import {
  BLOCK_UI_PARTS,
  validateCapabilities,
  validateLibraryManifest,
} from '../../../../../design/systems/compiler.mjs';
import {
  closes,
  DS_SCRIPT_BYTES,
  DS_STYLE_BYTES,
  noticeFrame,
  supportsRuntime,
  type DesignSystemBundle,
  type DesignSystemComponent,
  type DesignSystemPin,
  type FrameDesignSystem,
} from './design-system.js';
import pageListCss from '@tmt/browser-ui/page-list.css?inline';
import dataTableCss from '@tmt/browser-ui/data-table.css?inline';
import richInputCss from '@tmt/browser-ui/rich-input.css?inline';
import blocksCss from '@tmt/browser-ui/blocks.css?inline';
import treeCss from '@tmt/browser-ui/tree.css?inline';
import documentTabsCss from '@tmt/browser-ui/document-tabs.css?inline';
import workCss from '@tmt/browser-ui/work.css?inline';
import editorialCss from '@tmt/browser-ui/editorial.css?inline';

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

/** The frame's script and style for a bundle, pin and component subset, built once per bundle
 * (#7449, #8043): a page of mockups on one system builds each used subset once, not once per
 * frame. A draft that changes is a new bundle, so it is built again, and an old bundle's entry
 * goes with it. */
const framed = new WeakMap<DesignSystemBundle, Map<string, FrameDesignSystem>>();
export function framedOnce(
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
