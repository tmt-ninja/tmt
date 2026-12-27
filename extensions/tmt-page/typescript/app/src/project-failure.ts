import { ManagementError } from './management.js';
import { text } from './strings.js';

const t = text.pageList;

/** Why a project's work number prefix cannot change, beside the field and as a refusal. */
export const lockedPrefix = 'This prefix is fixed because a work number has been issued.';

/** The words for a failed project write, whichever surface asked for it. */
export function projectFailureText(failure: unknown): string {
  const code = failure instanceof ManagementError ? failure.code : 'UNKNOWN';
  if (code === 'PROJECT_PREFIX_ISSUED') return lockedPrefix;
  return t.failures[code as keyof typeof t.failures] ?? t.failures.UNKNOWN;
}
