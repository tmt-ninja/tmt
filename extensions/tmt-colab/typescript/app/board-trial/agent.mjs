// The agent's side of the trial. See README.md.
import { readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const server = `http://127.0.0.1:${process.env.BOARD_PORT ?? 5131}/board-trial/agent/`;
const [what, file, conversation] = process.argv.slice(2);
const last = await (await fetch(`${server}last`)).json();

if (what === 'read') {
  if (!last) throw new Error('No board has been sent yet.');
  const picture = join(tmpdir(), `${last.name}.png`);
  writeFileSync(picture, Buffer.from(last.picture, 'base64'));
  const items = last.structure.items.map((item) => `  ${JSON.stringify(item)}`).join(',\n');
  console.log(
    `Conversation: ${last.key}\nPicture: ${picture}\n\n{"board":1,"items":[\n${items}\n]}`,
  );
} else if (what === 'draw' || what === 'edit') {
  const { by, ...value } = JSON.parse(readFileSync(file, 'utf8'));
  const key = conversation ?? last?.key;
  if (!key) throw new Error('Name the conversation: chat:PAGE or thread:WRITER:ID.');
  const response = await fetch(`${server}draw`, {
    method: 'POST',
    body: JSON.stringify({ key, by, [what === 'draw' ? 'board' : 'edit']: value }),
  });
  const { pages } = await response.json();
  console.log(pages ? `Sent to ${key}.` : 'No page is open.');
} else console.log('read | draw FILE [CONVERSATION] | edit FILE [CONVERSATION]');
