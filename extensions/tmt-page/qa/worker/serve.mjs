// Runs the hosted service for a test in another language: node serve.mjs BUNDLE DIR.
// Each start prints one line: the address, the owner's key, the registration
// and the hash that a grant has for the person who signs in. A line "restart"
// ends the runtime and starts it with the same data on a new day of its limits, so
// that a long test does not use one up. After "used-up" that day has nothing left.
// The end of the input ends it.
import { createInterface } from 'node:readline';
import { local, key, signedIn } from './local.mjs';

const [bundle, dir] = process.argv.slice(2);
const owner = key();
let server;
async function start(day = 'tomorrow') {
  server = await local(dir, bundle, owner, false, day);
  console.log([server.base, owner, 7, signedIn().hash].join(' '));
}
try {
  await start();
  for await (const line of createInterface({ input: process.stdin })) {
    if (line !== 'restart' && line !== 'used-up') throw Error('unknown command');
    await server.stop();
    await start(line === 'used-up' ? 'true' : undefined);
  }
} finally {
  await server?.stop();
}
