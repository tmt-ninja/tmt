import { expect, test } from 'vite-plus/test';
import { coreAccess, coreSettings } from '../src/core-settings.js';
import { openSession, type Session } from '../src/device.js';
import type { CoreSetting } from '../src/settings-source.js';
import { typedNumber } from '../src/tmt-settings-control.js';
import { Door, paired } from './door.js';

const setting: CoreSetting = {
  key: 'notifications.typingQuietMs',
  title: 'Wait while you type',
  summary: 'Type nothing into a pane until you paused.',
  applies: 'For the next message.',
  kind: 'number',
  unit: { singular: 'second', plural: 'seconds', per: 1000 },
  minimum: 0,
  maximum: 60000,
  default: 2000,
  defaultLabel: '2 seconds',
  value: 2000,
  valueLabel: '2 seconds',
  changed: false,
};
const groups = [{ id: 'messages', title: 'Messages', advanced: false, settings: [setting] }];
const shown = { groups, writable: [setting.key], readOnlyReason: null };
const change = { key: setting.key, seen: 2000, value: 5000 };

async function ready() {
  const door = new Door();
  const device = await paired(door);
  const open = () =>
    openSession(
      device.result,
      device.key,
      door.descriptor.windowId,
      door.fetch,
    ) as Promise<Session>;
  const session = await open();
  return { door, session, open, client: coreSettings(async () => session) };
}
const sent = (door: Door) => door.calls.map((call) => call.envelope.operation);

test('a change carries the value that the person saw, and null for the default', async () => {
  const { door, client } = await ready();
  const payloads: unknown[] = [];
  door.managementReply = (operation, payload) => {
    payloads.push([operation, payload]);
    return operation === 'core.settings.show' ? shown : { state: 'saved', groups };
  };
  expect(await client.show()).toEqual(shown);
  expect(await client.set(change)).toEqual({ state: 'saved', groups });
  await client.set({ ...change, value: null });
  expect(payloads).toEqual([
    ['core.settings.show', {}],
    ['core.settings.set', change],
    ['core.settings.set', { ...change, value: null }],
  ]);
});

test('an answer out of shape is unknown and the change is not sent again', async () => {
  const { door, client } = await ready();
  for (const bad of [
    { state: 'saved' },
    { state: 'saved', groups: [] },
    { state: 'refused', reason: 'other' },
    { state: 'unknown', groups },
    { state: 'done' },
  ]) {
    door.managementReply = () => bad;
    const before = sent(door).filter((name) => name === 'core.settings.set').length;
    expect(await client.set(change)).toEqual({ state: 'unknown' });
    expect(sent(door).filter((name) => name === 'core.settings.set')).toHaveLength(before + 1);
  }
});

test('refusals say whether this browser may change settings at all', async () => {
  const { door, client } = await ready();
  door.managementReply = () => shown;
  door.error = { code: 'REMOTE_MANAGEMENT_READ_ONLY', message: 'refused' };
  expect(await client.set(change)).toEqual({ state: 'refused', reason: 'not_chosen' });
  door.error = undefined;
  door.managementReply = () => ({ state: 'refused', reason: 'invalid_value' });
  expect(await client.set(change)).toEqual({ state: 'refused', reason: 'invalid_value' });
  const offline = coreSettings(() => Promise.reject(new Error('no door')));
  expect(await offline.set(change)).toEqual({ state: 'refused', reason: 'not_sent' });
});

test('a view that is read-only names no writable key', async () => {
  const { door, client } = await ready();
  const readOnly = { groups, writable: [], readOnlyReason: 'local_cli_required' };
  door.managementReply = () => readOnly;
  expect(await client.show()).toEqual(readOnly);
  door.managementReply = () => ({ ...readOnly, writable: [setting.key] });
  await expect(client.show()).rejects.toThrow();
});

test('the settings read says what this browser may change, in the shape of the view', () => {
  const payload = { groups, writable: [setting.key], readOnlyReason: null };
  expect(coreAccess(payload)).toEqual({ writable: [setting.key], readOnlyReason: null });
  expect(() => coreAccess({ ...payload, readOnlyReason: 'local_cli_required' })).toThrow();
  expect(() => coreAccess({})).toThrow();
});

test('a typed number is stored in its own unit and kept inside its limits', () => {
  expect(typedNumber(' 5 ', setting)).toBe(5000);
  expect(typedNumber('0.5', setting)).toBe(500);
  expect(typedNumber('0,5', setting)).toBe(500);
  expect(typedNumber('60', setting)).toBe(60000);
  expect(typedNumber('61', setting)).toBe('This is outside the limits. From 0 to 60 seconds.');
  for (const text of ['', 'five', '-1', '1e3', '5s'])
    expect(typedNumber(text, setting)).toBe('Type a number. From 0 to 60 seconds.');
  expect(typedNumber('0.0001', setting)).toBe('Type a whole number. From 0 to 60 seconds.');
  const messages = { ...setting, unit: { singular: 'message', plural: 'messages', per: 1 } };
  expect(typedNumber('2.5', { ...messages, maximum: undefined })).toBe(
    'Type a whole number. 0 or more messages.',
  );
});
