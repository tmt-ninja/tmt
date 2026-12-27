import { text } from './strings.js';

// Made once: a formatter per call costs more than the label itself, and lists call it per row.
const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });

export function relativeTime(issuedAt: number, now: number) {
  if (now === 0) return text.askJustNow;
  const minutes = Math.round((issuedAt - now) / 60000);
  if (Math.abs(minutes) < 1) return text.askJustNow;
  if (Math.abs(minutes) < 60) return relative.format(minutes, 'minute');
  const hours = Math.round(minutes / 60);
  return Math.abs(hours) < 24
    ? relative.format(hours, 'hour')
    : relative.format(Math.round(hours / 24), 'day');
}

/** Compact labels for conversation turns; publisher times remain display-only. A time that another
 * device's clock puts ahead of this one reads as now (#9369). */
export function compactRelativeTime(issuedAt: number, now: number) {
  const minutes = Math.round((Math.min(issuedAt, now) - now) / 60000);
  if (now === 0 || Math.abs(minutes) < 1) return 'just now';
  const distance = Math.abs(minutes);
  const [amount, unit] =
    distance < 60
      ? [distance, 'm']
      : distance < 1440
        ? [Math.round(distance / 60), 'h']
        : [Math.round(distance / 1440), 'd'];
  return `${amount}${unit} ago`;
}
