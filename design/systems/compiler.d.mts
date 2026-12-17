// Types for compiler.mjs, the design-system compiler the Colab app shares with compile.mjs.
export const SCHEMA: 1;
export const RUNTIME: '2';
export const SHARED_PARTS: readonly string[];
export const DATA_CAPABILITIES: readonly string[];
export const UI_PARTS: readonly string[];
export const BLOCK_UI_PARTS: readonly string[];
export const SKELETON: readonly string[];
/** Attributes any component element may carry besides its props (#6713). */
export const SHARED_ATTRIBUTES: { readonly names: readonly string[]; readonly prefixes: readonly string[] };
export class DesignSystemError extends Error {}
export interface PropSpec {
  enum?: string[];
  type?: 'boolean' | 'string';
  default?: string;
}
export const BUILTIN_LIBRARIES: Readonly<Record<string, {
  readonly version: string;
  readonly chunks: readonly string[];
}>>;
export interface LibraryVersion {
  readonly name: string;
  readonly version: string;
}
export const USER_LIBRARY_BYTES: number;
export const USER_LIBRARY_TOTAL_BYTES: number;
export const USER_LIBRARY_PEERS: readonly string[];
export const USER_LIBRARY_COUNT: number;
export function validLibraryPackage(name: unknown, version: unknown): boolean;
export function validUserLibraryAlias(name: unknown): boolean;
export function userLibrarySourceUrl(name: string, version: string): string;
export interface UserLibraryMetadata {
  readonly name: string;
  readonly package: string;
  readonly version: string;
  readonly sourceUrl: string;
  readonly sha256: string;
  /** Allowlisted peer package to the alias of the earlier library that provides it (#8033). */
  readonly peers?: Readonly<Record<string, string>>;
}
export interface UserLibraryReference extends UserLibraryMetadata {
  readonly attachment: string;
}
export interface UserLibraryArtifact extends UserLibraryMetadata {
  readonly script: string;
}
export interface ComponentDoc {
  schema: number;
  kind: 'component';
  tag: string;
  props: Record<string, PropSpec>;
  slots: string[];
  parts?: string[];
  data?: string[];
  uiParts?: string[];
  libraries?: string[];
  requires?: string[];
  examples?: { title: string; markup: string; widths?: number[] }[];
  source: string;
  css: string;
}
export interface LibraryProposal {
  readonly id: string;
  readonly package: string;
  readonly version: string;
  readonly alias?: string;
  readonly proposer: string;
  readonly proposedAt: string;
  readonly state: 'pending' | 'added' | 'declined';
}
export interface DesignSystemConfig {
  schema: number;
  kind: 'design-system';
  id?: string;
  name: string;
  prefix: string;
  version: string;
  runtime: string;
  tokens: { css: string; source?: string };
  components: { page?: string; tag: string; status?: string }[];
  principles?: { summary: string; rules: string[] };
  patterns?: { page: string; title: string; uses: string[] }[];
  site?: { nav: string[]; controls: string[]; previewWidths: number[] };
  userLibraries?: UserLibraryReference[];
  /** Agents' proposals (#8034); only the owner's browser click adds or declines one. */
  libraryProposals?: LibraryProposal[];
  releases: {
    version: string;
    bundle: string;
    attachment?: string;
    runtime: string;
    at?: string;
    /** What the release compiled from (`draftSource`); absent for releases made before it. */
    source?: string;
  }[];
}
export interface Bundle {
  schema: number;
  system: string;
  name: string;
  version: string;
  runtime: string;
  prefix: string;
  tokensCss: string;
  principles: { summary: string; rules: string[] } | null;
  components: {
    tag: string;
    props: Record<string, PropSpec>;
    slots: string[];
    parts?: string[];
    data?: string[];
    uiParts?: string[];
  libraries?: string[];
    requires?: string[];
    examples: { title: string; markup: string }[];
    css: string;
    code: string;
  }[];
  libraries?: LibraryVersion[];
  userLibraries?: readonly UserLibraryArtifact[];
  hash: string;
}
export interface Finding {
  code:
    | 'ds-not-pinned'
    | 'unknown-ds-release'
    | 'ds-prefix-mismatch'
    | 'unknown-ds-component'
    | 'invalid-ds-prop'
    | 'ds-scope-unsized'
    | 'unknown-ds-token';
  tag: string;
  attribute?: string;
  index: number;
  /** The pinned system, as the fix names it (#6716). */
  system?: string;
  /** An unknown tag or token: the one component or token within two edits, if exactly one is
   * nearest. */
  near?: string;
  /** An unknown token: the `--tmt-ui-*` property as the page reads it. */
  token?: string;
  /** An attribute: the value given, and the values allowed or that it is a boolean. */
  value?: string;
  allowed?: readonly string[];
  boolean?: boolean;
}
export function checkSchema(doc: unknown, where: string): void;
export function propType(spec: PropSpec): string;
export function validateSystem(config: DesignSystemConfig, where?: string): void;
export function checkSource(source: string, where: string): void;
export function validateComponent(doc: ComponentDoc, where?: string): void;
export function validateCapabilities(
  bundle: {
    runtime: string;
    prefix: string;
    userLibraries?: readonly UserLibraryArtifact[];
    components: readonly {
      tag: string;
      parts?: readonly string[];
      data?: readonly string[];
      uiParts?: readonly string[];
      libraries?: readonly string[];
      requires?: readonly string[];
    }[];
  },
  prefixed?: boolean
): void;
export function buildBundle(
  system: string,
  config: DesignSystemConfig,
  components: ComponentDoc[],
  sha256Hex: (text: string) => Promise<string>,
  userLibraries?: readonly UserLibraryArtifact[]
): Promise<Bundle>;
export function validateLibraryManifest(bundle: {
  readonly runtime: string;
  readonly components: readonly { readonly tag: string; readonly libraries?: readonly string[] }[];
  readonly libraries?: readonly LibraryVersion[];
  readonly userLibraries?: readonly UserLibraryArtifact[];
}): void;
/** Every `--tmt-ui-*` property a release's CSS defines or reads. */
export function releaseTokens(bundle: Pick<Bundle, 'tokensCss' | 'components'>): Set<string>;
export function checkElements(
  elements: { tag: string; attrs: Record<string, string>; text?: string }[],
  pin: { system: string } | null,
  bundle: Bundle | null,
  pageElements?: readonly string[]
): Finding[];
export const findingText: Record<Finding['code'], (finding: Finding) => string>;
/** The finding texts both page checks render (`finding-texts.json`, #6716). */
export const FINDING_TEXTS: {
  placeholders: Record<string, string>;
  codes: Record<Finding['code'], { message: string; fix: Record<string, string> }>;
};
/** A finding's message and fix, filled from `FINDING_TEXTS`. */
export function findingParts(finding: Finding): { message: string; fix: string };
/** The one component tag within two edits of `tag`, if exactly one is nearest. */
export function nearestTag(tag: string, prefix: string, tags: readonly string[]): string | undefined;
