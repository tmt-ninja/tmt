import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import path from 'node:path';
import { run } from '../acceptance/harness/ask.js';
import type { AcceptanceWorld } from '../acceptance/harness/world.js';
import { login } from './login.js';

/** A made-up page with a mockup and a picture to draw on. */
export function trialPage(world: AcceptanceWorld, address: string): string {
  const colab = (args: string[]) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
  const made = colab(['page', 'create', '--title', 'Whiteboard trial']) as {
    pageId: string;
    path: string;
  };
  const { attachment } = colab([
    'attachment',
    'attach',
    made.pageId,
    path.join(import.meta.dirname, 'home.png'),
  ]) as { attachment: { attachmentId: string } };
  let after: string | undefined;
  const block = (type: string, text?: string, props?: object) => {
    const id = randomUUID();
    const op = { op: 'insert', id, type, ...(after && { after }), text, props };
    after = id;
    return op;
  };
  const ops = [
    block(
      'callout',
      'This is a trial with made-up content. A board stays in this browser only, and it is gone when the trial ends. The agent "designer" is a stand-in: it says what it received and cannot draw.',
      { tone: 'working', heading: 'A trial of the whiteboard' },
    ),
    block('heading', 'Log in on a phone', { level: 2 }),
    block('paragraph', 'The two buttons stand close together. Where should "Forgot password" go?'),
    block('mockup', undefined, { system: 'tmt-gui', preset: '390', markup: login }),
    block('heading', 'The first page after it', { level: 2 }),
    block('image', undefined, {
      images: [
        {
          src: `colab-attachment:${attachment.attachmentId}`,
          alt: 'Start page of a travel app with three trips and a list of open questions',
        },
      ],
    }),
  ];
  const file = path.join(world.root, 'trial-page.json');
  writeFileSync(file, JSON.stringify(ops));
  colab(['block', 'batch', made.pageId, '--file', file]);
  return new URL(made.path, `${address}/`).href;
}
