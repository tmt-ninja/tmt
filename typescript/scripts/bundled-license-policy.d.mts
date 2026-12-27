import { runPackedCommand } from './packed-command.mjs';

export function acceptedLicenses(root: string, runner?: typeof runPackedCommand): Set<string>;
export function licenseExceptions(
  root: string,
  runner?: typeof runPackedCommand
): Map<string, string>;
export function assertBundledLicenses(
  entries: unknown,
  accepted: ReadonlySet<string>,
  exceptions?: ReadonlyMap<string, string>
): number;
export function verifyBundledLicenses(root: string, metadataFile: string): number;
