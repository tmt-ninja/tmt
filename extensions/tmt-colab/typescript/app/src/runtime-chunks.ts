import { BUILTIN_LIBRARIES, type LibraryVersion } from '../../../../../design/systems/compiler.mjs';
import vector from '../../../contracts/vectors/page-runtime-chunks-v1.json';

/** The exact library versions this runtime carries, independent of its chunk hashes. */
export function runtimeHasLibraries(libraries: readonly LibraryVersion[] = []): boolean {
  return libraries.every(({ name, version }) => BUILTIN_LIBRARIES[name]?.version === version);
}

/** One entry of the page runtime's chunk vector (#6085). */
interface RuntimeChunk {
  readonly name: string;
  readonly after: readonly string[];
  readonly ui: readonly string[];
  readonly parts: readonly string[];
  readonly reserved?: boolean;
}
const chunks = (vector as { chunks: readonly RuntimeChunk[] }).chunks.filter(
  (chunk) => !chunk.reserved,
);
const providerOf = new Map<string, string>();
for (const chunk of chunks) {
  for (const name of chunk.ui) providerOf.set(`ui:${name}`, chunk.name);
  for (const name of chunk.parts) providerOf.set(`part:${name}`, chunk.name);
}

/** What a design-system component declares that decides its chunks. */
export interface ChunkDemand {
  readonly tag: string;
  readonly uiParts?: readonly string[];
  readonly parts?: readonly string[];
  readonly libraries?: readonly string[];
  readonly requires?: readonly string[];
}

/**
 * The chunks a page loads, in load order: the base, plus the chunks providing what the verified
 * bundle's components declare, for the components the page writes (and those they require), plus
 * every chunk those come after. Page markup alone never adds a chunk: a tag counts only when the
 * verified bundle has that component.
 */
export function runtimeChunkNames(
  components: readonly ChunkDemand[],
  prefix: string,
  tags: ReadonlySet<string>,
): string[] {
  const byTag = new Map(components.map((component) => [component.tag, component]));
  const used = new Set<ChunkDemand>();
  const visit = (tag: string) => {
    const component = byTag.get(tag);
    if (!component || used.has(component)) return;
    used.add(component);
    for (const name of component.requires ?? []) visit(`${prefix}-${name}`);
  };
  for (const tag of tags) visit(tag);
  // Design-system components run on React, so a page that writes one also gets it (#6077).
  const wanted = new Set(['base', 'react']);
  for (const component of used) {
    for (const library of component.libraries ?? []) {
      for (const chunk of BUILTIN_LIBRARIES[library]?.chunks ?? []) wanted.add(chunk);
    }
    for (const name of component.uiParts ?? []) {
      const chunk = providerOf.get(`ui:${name}`);
      if (chunk) wanted.add(chunk);
      // Only a component admitted from the verified bundle may request the renderer bytes.
      if (name === 'TerminalFrame') wanted.add('terminal-frame');
    }
    for (const name of component.parts ?? []) {
      const chunk = providerOf.get(`part:${name}`);
      if (chunk) wanted.add(chunk);
    }
  }
  const byName = new Map(chunks.map((chunk) => [chunk.name, chunk]));
  const close = (name: string) => {
    for (const before of byName.get(name)?.after ?? [])
      if (!wanted.has(before)) {
        wanted.add(before);
        close(before);
      }
  };
  for (const name of wanted) close(name);
  return chunks.map((chunk) => chunk.name).filter((name) => wanted.has(name));
}

/** Whether a copy carries the terminal renderer (#6157): the frame's rule, so exactly when the page
 * writes a component of the verified bundle (or one it requires) that draws a TerminalFrame. `tags`
 * are the page's element names as a parse with scripting off finds them; native export applies the
 * same rule, pinned by `standaloneTerminal` in `vectors/export-v1.json`. */
export function carriesTerminal(
  bundle: { readonly prefix: string; readonly components: readonly ChunkDemand[] },
  tags: ReadonlySet<string>,
): boolean {
  return runtimeChunkNames(bundle.components, bundle.prefix, tags).includes('terminal-frame');
}
