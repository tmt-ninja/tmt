import dayjs from 'dayjs';
import utc from 'dayjs/plugin/utc.js';
import { registerChunk } from '../register.js';

dayjs.extend(utc);

// This capability accepts explicit ISO dates and instants. It never uses the host time zone
// or the implicit current time, and it does not expose the Day.js object or extension hooks.
const isoDate = /^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:\.\d{1,3})?Z)?$/;
function read(iso: string) {
  if (typeof iso !== 'string' || !isoDate.test(iso)) return undefined;
  const full = iso.length === 10 ? `${iso}T00:00:00Z` : iso;
  const date = new Date(full);
  if (!Number.isFinite(date.getTime()) || date.toISOString().slice(0, 19) !== full.slice(0, 19))
    return undefined;
  return dayjs.utc(date);
}
const dates = Object.freeze({
  parse(iso: string): string | null {
    return read(iso)?.toISOString() ?? null;
  },
  format(iso: string, pattern: string): string | null {
    if (typeof pattern !== 'string' || pattern.length > 64) return null;
    return read(iso)?.format(pattern) ?? null;
  },
  addDays(iso: string, days: number): string | null {
    if (!Number.isSafeInteger(days) || Math.abs(days) > 36_600) return null;
    const result = read(iso)?.add(days, 'day');
    const text = result?.toISOString();
    return text && isoDate.test(text) ? text : null;
  },
});
registerChunk('dates', { libraries: { dates } });
