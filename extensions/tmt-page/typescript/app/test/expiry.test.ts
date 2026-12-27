import { expect, it } from 'vite-plus/test';
import { retentionText, localTime } from '../src/expiry.js';
const now = Date.UTC(2026, 9, 4, 12, 34, 56, 789);
it('shows the configured retention period without estimating a deadline', () => {
  expect(retentionText(1)).toBe('1-day retention');
  expect(retentionText(30)).toBe('30-day retention');
  expect(retentionText(null)).toBe('kept forever');
});
it('handles missing or unsupported edit times', () => {
  expect(localTime(null)).toBe('Not recorded yet');
  expect(localTime(Number.MAX_SAFE_INTEGER)).toContain('beyond the supported range');
});
it('formats the last edit in the local timezone, without seconds or milliseconds', () => {
  const date = new Date(now);
  const time = localTime(now);
  expect(time).toMatch(/^[A-Z][a-z]{2} \d{2}-\d{2} \d{2}:\d{2}$/);
  expect(
    time.endsWith(
      `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`,
    ),
  ).toBe(true);
});
