import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import type { AcceptanceWorld, Agent } from '../acceptance/harness/world.js';
import type { Board, BoardItem } from '../src/board/structure.js';

// The agent of the private Colab. No model answers: it fetches what was sent with the real command and
// says what an agent has in its hands then.
const NOTE = 'I am a stand-in, not a real agent, and I cannot draw on your board here.';

function describe({ items }: Board): string {
  const named = new Map(items.map((item) => [item.id, item]));
  const call = (id: string | undefined) => {
    const item = named.get(id ?? '');
    return item ? `"${(item.text ?? item.name ?? item.kind).split('\n')[0]}"` : 'nothing';
  };
  const says = (item: BoardItem) => {
    const words = item.text ? ` "${item.text.replaceAll('\n', ' ')}"` : '';
    const color = item.color ? `${item.color} ` : '';
    if (item.kind === 'arrow' || item.kind === 'line')
      return `${color}${item.kind}${words} from ${call(item.from)} to ${call(item.to)}`;
    if (item.kind === 'mark')
      return `${color}pen line${item.around ? ` around ${item.around.map(call).join(', ')}` : ''}${item.over ? ` through ${item.over.map(call).join(', ')}` : ''}${item.near ? ` next to ${call(item.near)}` : ''}${item.on && item.part ? ` on ${call(item.on)}, ${item.part[0]}-${item.part[0] + item.part[2]}% from the left and ${item.part[1]}-${item.part[1] + item.part[3]}% from the top` : ''}`;
    return `${color}${item.shape ?? item.kind}${words}${item.name ? ` ${item.name}` : ''}`;
  };
  return items.map((item) => `- ${says(item)}`).join('\n');
}

function answer(world: AcceptanceWorld, message: string): string {
  const files = [...message.matchAll(/^.*?\b([0-9a-f]{8})\b.*?whiteboard-\w+\.json.*$/gm)];
  const page = /attachment read (\S+) /.exec(message)?.[1];
  const id = files.at(-1)?.[1];
  if (!id || !page) return `${NOTE} Your message came without a board.`;
  const out = mkdtempSync(path.join(world.root, 'read-'));
  const read = JSON.parse(
    execFileSync(
      world.binaries.colab,
      ['attachment', 'read', page, id, '--output', out, '--json'],
      { env: world.env(), encoding: 'utf8' },
    ),
  ) as { path: string };
  const board = JSON.parse(readFileSync(read.path, 'utf8')) as Board;
  return `${NOTE} With your message I got a picture and these ${board.items.length} things:\n\n${describe(board)}`;
}

/** Answers what has come since the last call. The agent must have been started with a gate. */
export function standIn(world: AcceptanceWorld, agent: Agent) {
  const done = new Set<string>();
  return () => {
    for (const row of agent.received()) {
      const { requestId, message } = row as { requestId: string; message: string };
      if (done.has(requestId)) continue;
      done.add(requestId);
      let text: string;
      try {
        text = answer(world, message);
      } catch (error) {
        text = `${NOTE} I could not read the board: ${(error as Error).message.split('\n')[0]}`;
      }
      writeFileSync(path.join(agent.gate, `${requestId}.release`), text);
    }
  };
}
