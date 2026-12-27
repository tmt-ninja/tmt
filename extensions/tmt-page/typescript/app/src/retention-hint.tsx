import { retentionText, type RetentionInfo } from './expiry.js';

/** A page fact in trusted chrome; never an access or deletion decision. */
export function RetentionHint({ page }: { page: Partial<RetentionInfo> }) {
  if (page.retentionDays === undefined) return null;
  return <p className="retention-hint">{retentionText(page.retentionDays)}</p>;
}
