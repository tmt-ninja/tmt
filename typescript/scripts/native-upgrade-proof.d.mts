export const HANDOFF_PROBE: string[];
export function hasInstallerHandoff(sourceRoot: URL): boolean;
export function hasMovedInstallerHandoff(sourceRoot: URL): boolean;
interface Options {
  cwd: string;
  env: NodeJS.ProcessEnv;
}
type Execute = (command: string, args: string[], options: Options) => string;
export function installerProtocol(
  executable: string,
  options: Options,
  execute?: Execute
): 'handoff' | 'legacy';
export function requireInstallerProtocol(
  executable: string,
  options: Options,
  execute?: Execute
): void;
export function requireMovedInstallerProtocol(
  executable: string,
  options: Options,
  execute?: Execute
): void;
export function requireLegacyInventoryError(result: {
  error?: { code: string; message: string };
}): void;
export function rehearsalSourceRefusal(
  version: string,
  rehearsal: boolean,
  archive: string
): { error: { code: string; message: string } } | null;
interface Artifact {
  version: string;
  target: string;
  name: string;
  companions?: string[];
}
export function proveSourceBootstrap(input: {
  root: string;
  source: string;
  rehearsal: boolean;
  current: Artifact;
  previous: Artifact;
  bootstrap: string;
  archive: string;
  manifest: string;
  previousArchive: string;
  previousManifest: string;
  sourceRoot: URL;
  expectedMigrations: number;
  report?: (message: string) => void;
}): void;
