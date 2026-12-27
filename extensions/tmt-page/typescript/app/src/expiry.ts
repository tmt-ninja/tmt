/** Server-observed metadata is a display hint, never an access decision. */
export interface RetentionInfo {
  retentionDays: number | null;
  lastUpdateAtMs: number | null;
}
/** The browser's local absolute date is secondary hover information, without milliseconds. */
export function localTime(value: number | null): string {
  if (value === null) return 'Not recorded yet';
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return 'Date is beyond the supported range';
  const parts = new Intl.DateTimeFormat('en-US', {
    weekday: 'short',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).formatToParts(date);
  const part = (type: Intl.DateTimeFormatPartTypes) => parts.find((p) => p.type === type)?.value;
  return `${part('weekday')} ${part('month')}-${part('day')} ${part('hour')}:${part('minute')}`;
}
export function retentionText(days: number | null): string {
  return days === null ? 'kept forever' : `${days}-day retention`;
}
