/**
 * A Work page's team (#7314): 1 to 64 lowercase letters, digits and hyphens, starting and ending
 * with a letter or digit. The owner admits one page per team; `contracts/vectors/team-name-v1.json`
 * holds the cases both sides read.
 */
export function validTeam(value: unknown): value is string {
  return typeof value === 'string' && /^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/.test(value);
}
