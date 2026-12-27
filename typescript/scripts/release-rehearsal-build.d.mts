export interface RehearsalKey {
  keyId: string;
  publicKey: string;
  signRecord: (bytes: Uint8Array) => Buffer;
}
export function rehearsalKey(): RehearsalKey;
export function sourceHasRecordGate(sourceRoot: string): boolean;
export function buildRehearsalCli(input: {
  sourceRoot: string;
  version: string;
  target: string;
  key: RehearsalKey;
  out: string;
}): void;
export function writeRehearsalRecord(input: {
  product: string;
  tag: string;
  sourceSha: string;
  archives: Record<string, string>;
  manifest: string;
  out: string;
  key: RehearsalKey;
}): void;
export interface RehearsalCli {
  archive: string;
  manifest: string;
  bootstrap: string | null;
  keyId: string;
  tag: string;
}
export function rehearseCli(input: {
  manifest: string;
  archiveOf: (target: string) => string;
  target: string;
  out: string;
  sourceRoot: string;
  bootstrap?: boolean;
  goTest?: boolean;
  key?: RehearsalKey;
}): Promise<RehearsalCli>;
export function recordUnrecordedReleases(input: {
  directory: string;
  target: string;
  releases: Record<string, { product: string; tag: string }>;
  key: RehearsalKey;
}): void;
export function rehearseStaged(input: {
  directory: string;
  product: string;
  tag: string;
  target: string;
  sourceRoot: string;
  driverTag?: string | null;
  previousTag?: string | null;
  floorTag?: string | null;
}): Promise<{
  candidate: { archive: string; manifest: string; bootstrap?: string | null };
  pageProof?: string;
  driver?: { archive: string; manifest: string };
}>;
