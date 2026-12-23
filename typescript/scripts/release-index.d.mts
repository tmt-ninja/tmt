export const RELEASE_TARGETS: readonly string[];
export const RELEASE_RECORD: string;
export const RECORD_LIMIT: number;
export const POINTER_LIMIT: number;
export const SIGNATURE_SUFFIX: string;
export const SIGNATURE_LIMIT: number;
export const KEYS_LIMIT: number;
export const SIGNING_KEY_ENV: string;
export interface IndexAsset {
  name: string;
  url: string;
  size: number;
  sha256: string;
}
export interface ReleaseRecord {
  schemaVersion: 1;
  product: string;
  version: string;
  tag: string;
  releaseId: number;
  sourceSha: string;
  manifest: IndexAsset;
  archives: Record<string, IndexAsset>;
}
export interface ChannelPointer {
  schemaVersion: 1;
  product: string;
  channel: 'alpha' | 'stable';
  version: string;
  tag: string;
  sequence?: number;
  record: Omit<IndexAsset, 'name'>;
}
export type SignatureKind = 'record' | 'pointer';
export interface IndexKey {
  keyId: string;
  state: 'active' | 'standby' | 'revoked';
  publicKey?: import('node:crypto').KeyObject;
}
export interface IndexSigner {
  keyId: string;
  keys: readonly IndexKey[];
  sign(kind: SignatureKind, bytes: Buffer | string): Buffer;
}
export function signaturePath(file: string): string;
export function indexSignatureMessage(kind: SignatureKind, bytes: Buffer | string): Buffer;
export function parseIndexKeys(bytes: Buffer | string): readonly IndexKey[];
export function readIndexKeys(input?: {
  file?: string;
  env?: NodeJS.ProcessEnv;
  spawn?: (
    command: string,
    args: readonly string[],
    options: object
  ) => { error?: Error; status: number | null; stdout: string; stderr: string };
}): readonly IndexKey[];
export function indexSignatureBytes(input: { keyId: string; signature: Buffer }): Buffer;
export function parseIndexSignature(bytes: Buffer | string): { keyId: string; signature: Buffer };
export function verifyIndexSignature(input: {
  kind: SignatureKind;
  bytes: Buffer | string;
  signatureBytes: Buffer | string;
  keys: readonly IndexKey[];
  requireActive?: boolean;
}): string;
export const SIGNING_PREFLIGHT_WORKFLOW: string;
export interface WorkflowRun {
  status?: string;
  conclusion?: string | null;
  head_branch?: string;
  event?: string;
  path?: string;
  html_url?: string;
}
export function signingPreflight(input?: {
  env?: Record<string, string | undefined>;
  readKeys?: () => readonly IndexKey[];
}): string;
export function requireSigningPreflight(latestRun: WorkflowRun | undefined): string;
export function takeIndexSigner(input: {
  env?: Record<string, string | undefined>;
  readKeys: () => readonly IndexKey[];
}): IndexSigner;
export interface RecordInput {
  product: string;
  tag: string;
  releaseId: number;
  sourceSha: string;
  directory: string;
}
export function validateReleaseRecord(record: unknown): ReleaseRecord;
export function parseReleaseRecord(bytes: Buffer | string): ReleaseRecord;
export function parseChannelPointer(bytes: Buffer | string): ChannelPointer;
export function createReleaseRecord(input: RecordInput, options?: { historical?: boolean }): ReleaseRecord;
export function releaseRecordBytes(record: ReleaseRecord): Buffer;
export function verifyReleaseRecord(
  input: RecordInput & { recordBytes: Buffer | string }
): ReleaseRecord;
/** Requires a published immutable release's record to equal the one its release metadata gives. */
export function requirePublishedRecord(input: {
  product: string;
  release: import('./release-draft-assets.mjs').DraftRelease;
  recordBytes: Buffer;
}): ReleaseRecord;

export interface IndexTip {
  sha: string;
  tree: string;
}
export interface IndexApi {
  readTip(): IndexTip;
  readFile(tip: string, path: string, limit: number): Buffer | null;
  createCommit(tip: IndexTip, entries: { path: string; bytes: Buffer }[]): string;
  advance(commit: string): 'updated' | 'race' | 'unknown';
}
export interface SignatureIndexApi extends Pick<IndexApi, 'readTip' | 'advance'> {
  listRecordSignatures(tip: IndexTip): Map<string, string>;
  createSignatureCommit(
    tip: IndexTip,
    entries: { path: string; bytes: Buffer }[],
    message: string
  ): string;
}
export interface IndexResult {
  changed: boolean;
  tip: string;
  path: string;
  attempts: number;
}
export function channelPointer(
  bytes: Buffer | string,
  options: { bootstrap?: boolean; sequence: number }
): ChannelPointer;
export function updateReleaseIndex(input: {
  api: IndexApi;
  recordBytes: Buffer | string;
  bootstrap?: boolean;
  sleep?: (milliseconds: number) => void;
  signer: IndexSigner;
}): IndexResult;
export function ghIndexApi(input: {
  sleep?: (milliseconds: number) => void;
  repository: string;
  env?: NodeJS.ProcessEnv;
  spawn?: (
    command: string,
    args: readonly string[],
    options: object
  ) => { error?: Error; status: number | null; stdout: string; stderr: string };
}): IndexApi & SignatureIndexApi;
