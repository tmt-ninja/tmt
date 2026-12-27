import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import path from 'node:path';
import { crc32, deflateSync } from 'node:zlib';
import { expect, type Page } from '@playwright/test';
import { sidePanelAtRest } from '../../test/page-actions.js';
import { run } from './ask.js';
import type { AcceptanceWorld } from './world.js';

/** A picture of one color: a PNG with a header, its rows and an end. */
export function plainPicture(width: number, height: number): Buffer {
  const part = (name: string, data: Buffer) => {
    const body = Buffer.concat([Buffer.from(name), data]);
    const [size, sum] = [Buffer.alloc(4), Buffer.alloc(4)];
    size.writeUInt32BE(data.length);
    sum.writeUInt32BE(crc32(body));
    return Buffer.concat([size, body, sum]);
  };
  const head = Buffer.alloc(13);
  head.writeUInt32BE(width, 0);
  head.writeUInt32BE(height, 4);
  head.set([8, 2], 8);
  const row = Buffer.alloc(1 + width * 3, 0xd0);
  row[0] = 0;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    part('IHDR', head),
    part('IDAT', deflateSync(Buffer.concat(Array.from({ length: height }, () => row)))),
    part('IEND', Buffer.alloc(0)),
  ]);
}

const line = 'height:46px;margin-top:4px;border-radius:10px;box-sizing:border-box';
const field = `${line};padding:11px 14px;border:1px solid var(--tmt-ui-surface-rule);color:var(--tmt-ui-color-secondary)`;
const press = `${line};display:grid;place-items:center;font-weight:600`;
/** A made-up screen with buttons that stand too close, to have something to talk about. */
const login = `<div style="padding:40px 28px 60px;font:15px/1.5 system-ui;color:var(--tmt-ui-color-text)">
<div style="font-size:26px;font-weight:700">Welcome back</div>
<div style="margin:4px 0 24px;color:var(--tmt-ui-color-secondary)">Log in to go on where you were</div>
<div style="${field}">Email</div><div style="${field}">Password</div>
<div style="${press};background:var(--tmt-ui-color-text);color:var(--tmt-ui-surface-paper)">Log in</div>
<div style="${press};background:var(--tmt-ui-surface-rule)">Create an account</div></div>`;

/** A made-up page with a mockup and a picture to draw on. */
export function boardPage(world: AcceptanceWorld, address: string): string {
  const colab = (args: string[]) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
  const made = colab(['create', '--title', 'Two screens']) as {
    pageId: string;
    path: string;
  };
  const picture = path.join(world.root, 'start-page.png');
  writeFileSync(picture, plainPicture(1200, 675));
  const { attachment } = colab(['attachment', 'attach', made.pageId, picture]) as {
    attachment: { attachmentId: string };
  };
  let after: string | undefined;
  const block = (type: string, text?: string, props?: object) => {
    const id = randomUUID();
    const op = { op: 'insert', id, type, ...(after && { after }), text, props };
    after = id;
    return op;
  };
  const ops = [
    block('heading', 'Log in on a phone', { level: 2 }),
    block('paragraph', 'The two buttons stand close together. Where should "Forgot password" go?'),
    block('mockup', undefined, { system: 'tmt-gui', preset: '390', markup: login }),
    block('heading', 'The first page after it', { level: 2 }),
    block('image', undefined, {
      images: [
        {
          src: `colab-attachment:${attachment.attachmentId}`,
          alt: 'Start page',
        },
      ],
    }),
  ];
  const file = path.join(world.root, 'board-page.json');
  writeFileSync(file, JSON.stringify(ops));
  colab(['block', 'batch', made.pageId, '--file', file]);
  return new URL(made.path, `${address}/`).href;
}

/** Opens Chat, and is done once it stands. While it slides in, a press can begin on one of its
 * buttons and end beside it, which is no click for the browser (#9547). */
export async function openChat(page: Page) {
  await page.getByRole('button', { name: /^Chat/ }).first().click();
  await expect(page.getByRole('button', { name: 'Whiteboard', exact: true })).toBeVisible();
  await sidePanelAtRest(page);
}
