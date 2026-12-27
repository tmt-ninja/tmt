// Does Cloudflare let the service sleep while the owner's Mac holds its line?
//
//   node extensions/tmt-colab/qa/worker/sleep.mjs HOST
//   node extensions/tmt-colab/qa/worker/sleep.mjs --try    (made-up answers, no network)
//
// It watches the line for an hour, waits until Cloudflare has counted, and reads
// how long the service's objects were active. It changes nothing: it runs `tmt
// remote status` and asks Cloudflare's analytics. Keep every shared page closed
// meanwhile. The environment has CLOUDFLARE_ACCOUNT_ID and CLOUDFLARE_ANALYTICS_TOKEN,
// a token with Account Analytics: Read and nothing else, not the one that deploys.
//
// Exit codes: 0 it sleeps; 1 it does not; 2 not measured.
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { setTimeout as pause } from 'node:timers/promises';

const MINUTE = 60_000;
const watched = 60; // minutes
const counted = 15; // minutes until the analytics are complete
const awake = 0.1; // the share of the time from which it does not count as asleep
const invocations = 'durableObjectsInvocationsAdaptiveGroups';
const periodic = 'durableObjectsPeriodicGroups';

class NotMeasured extends Error {}
const need = (value, why) => {
  if (!value) throw new NotMeasured(why);
  return value;
};

/** The Worker's name, as `Site.Worker` in go/internal/adapters/colab/sharehost makes it. */
export const workerOf = (host) =>
  ('tmt-' + host.replaceAll('.', '-')).slice(0, 63).replace(/-+$/, '');

const named = (type) => (type.name ? type.name : named(type.ofType));

/** The names that are used here are looked up first: Cloudflare's guide does not list them. */
async function schema(ask) {
  const of = 'name kind ofType{name kind ofType{name kind ofType{name kind}}}';
  const { __schema } = await ask(
    `{__schema{types{name fields{name description args{name type{${of}}} type{${of}}} inputFields{name}}}}`
  );
  const types = new Map(__schema.types.map((type) => [type.name, type]));
  const account = need(
    __schema.types.find((type) => type.fields?.some((f) => f.name === periodic)),
    'Cloudflare has no ' + periodic
  );
  const look = (set, wanted) => {
    const field = need(
      account.fields.find((f) => f.name === set),
      'Cloudflare has no ' + set
    );
    const parts = types.get(named(field.type)).fields;
    for (const [part, names] of Object.entries(wanted)) {
      const have =
        part === 'filter'
          ? types.get(named(field.args.find((a) => a.name === 'filter').type)).inputFields
          : types.get(
              named(
                need(
                  parts.find((f) => f.name === part),
                  `${set} has no ${part}`
                ).type
              )
            ).fields;
      for (const name of names)
        need(
          have.some((f) => f.name === name),
          `${set}.${part} has no ${name}, only: ${have.map((f) => f.name).join(', ')}`
        );
    }
    return parts;
  };
  const time = ['datetime_geq', 'datetime_leq'];
  look(invocations, {
    sum: ['requests'],
    dimensions: ['namespaceId'],
    filter: ['scriptName', ...time],
  });
  const sum = look(periodic, {
    sum: ['activeTime'],
    dimensions: ['objectId'],
    filter: ['namespaceId', ...time],
  }).find((f) => f.name === 'sum');
  const text = types.get(named(sum.type)).fields.find((f) => f.name === 'activeTime').description;
  const unit = [
    [/microsecond|µs|\bus\b/i, 1e6],
    [/millisecond|\bms\b/i, 1e3],
    [/second/i, 1],
  ].find(([word]) => word.test(text ?? ''));
  return need(unit, `Cloudflare does not say in which unit activeTime is: ${text}`)[1];
}

export async function measure({ worker, account, from, to, ask }) {
  const perSecond = await schema(ask);
  const span = `datetime_geq:${JSON.stringify(from.toISOString())},datetime_leq:${JSON.stringify(to.toISOString())}`;
  const read = async (set, filter, rest) => {
    const answer = await ask(
      `{viewer{accounts(filter:{accountTag:${JSON.stringify(account)}}){rows:${set}(limit:1000,filter:{${filter},${span}}){${rest}}}}}`
    );
    return need(answer.viewer.accounts[0], 'the token does not open this account').rows;
  };
  const calls = await read(
    invocations,
    `scriptName:${JSON.stringify(worker)}`,
    'sum{requests}dimensions{namespaceId}'
  );
  const requests = calls.reduce((all, row) => all + row.sum.requests, 0);
  // The line is opened again every 14 minutes: without that, these are not its numbers.
  need(
    requests >= 3,
    `Cloudflare counted ${requests} requests to ${worker}, and the line makes more`
  );
  const objects = new Map();
  for (const id of new Set(calls.map((row) => row.dimensions.namespaceId)))
    for (const row of await read(
      periodic,
      `namespaceId:${JSON.stringify(id)}`,
      'sum{activeTime}dimensions{objectId}'
    ))
      objects.set(
        row.dimensions.objectId,
        (objects.get(row.dimensions.objectId) ?? 0) + row.sum.activeTime / perSecond
      );
  need(objects.size, 'Cloudflare has no active time for this Worker, not even a short one');
  const seconds = (to - from) / 1000;
  const longest = Math.max(...objects.values());
  need(longest <= seconds * 1.1, `an object was active for ${longest} of ${seconds} seconds`);
  return { requests, seconds, objects: [...objects.values()], sleeps: longest < seconds * awake };
}

function say({ requests, seconds, objects, sleeps }) {
  console.log(`${Math.round(seconds / 60)} minutes with the line, ${requests} requests counted`);
  for (const active of objects.sort((a, b) => b - a))
    console.log(`  an object was active for ${active.toFixed(1)} s`);
  console.log(
    sleeps ? 'It sleeps while the line stands.' : 'It does NOT sleep while the line stands.'
  );
  return sleeps ? 0 : 1;
}

async function watch() {
  const from = new Date();
  for (const end = +from + watched * MINUTE; Date.now() < end; await pause(MINUTE / 2)) {
    const { stdout } = await promisify(execFile)('tmt', ['remote', 'status', '--json']);
    const { sharing } = JSON.parse(stdout);
    need(sharing === 'connected', `the line does not stand: ${sharing ?? 'Remote names none'}`);
  }
  const to = new Date();
  console.log(`The line stood for ${watched} minutes. Cloudflare needs ${counted} more to count.`);
  await pause(counted * MINUTE);
  return { from, to };
}

async function real(host) {
  const { CLOUDFLARE_ACCOUNT_ID: account, CLOUDFLARE_ANALYTICS_TOKEN: token } = process.env;
  need(account && token, 'CLOUDFLARE_ACCOUNT_ID and CLOUDFLARE_ANALYTICS_TOKEN are not both set');
  const ask = async (query) => {
    const reply = await fetch('https://api.cloudflare.com/client/v4/graphql', {
      method: 'POST',
      redirect: 'error',
      headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
      body: JSON.stringify({ query }),
    });
    const { data, errors } = await reply.json();
    need(
      reply.ok && !errors?.length && data,
      `Cloudflare: ${reply.status} ${errors?.[0]?.message ?? ''}`
    );
    return data;
  };
  // Asked before the hour, so that a wrong token or name does not cost one.
  await schema(ask);
  console.log(`Watching for ${watched} minutes. Keep every shared page closed.`);
  return say(await measure({ worker: workerOf(host), account, ask, ...(await watch()) }));
}

/** Runs the reading against made-up answers, right and wrong ones. */
async function tried() {
  const object = (name, ...fields) => ({ name, fields });
  const field = (name, type, more) => ({ name, type: { name: type }, args: [], ...more });
  const world = ({ unit = 'Time active in microseconds', active, requests = 9, drop }) => {
    const set = (name, type) =>
      field(name, type, { args: [{ name: 'filter', type: { name: type + 'Filter' } }] });
    const filter = (type, ...names) => ({
      name: type + 'Filter',
      inputFields: [...names, 'datetime_geq', 'datetime_leq'].map((name) => ({ name })),
    });
    const types = [
      object('Account', set(invocations, 'Calls'), set(periodic, 'Times')),
      object('Calls', field('sum', 'CallsSum'), field('dimensions', 'CallsBy')),
      object('CallsSum', field('requests', 'Int')),
      object('CallsBy', field('namespaceId', 'String')),
      filter('Calls', 'scriptName'),
      object('Times', field('sum', 'TimesSum'), field('dimensions', 'TimesBy')),
      object('TimesSum', field(drop ?? 'activeTime', 'Int', { description: unit })),
      object('TimesBy', field('objectId', 'String')),
      filter('Times', 'namespaceId'),
    ];
    return async (query) => {
      if (query.startsWith('{__schema')) return { __schema: { types } };
      const rows = query.includes(invocations)
        ? [{ sum: { requests }, dimensions: { namespaceId: 'n' } }]
        : active.map((activeTime, i) => ({
            sum: { activeTime },
            dimensions: { objectId: 'o' + i },
          }));
      return { viewer: { accounts: [{ rows }] } };
    };
  };
  const hour = { from: new Date(0), to: new Date(3600e3), worker: 'w', account: 'a' };
  const cases = {
    'asleep but for a moment': [{ active: [2e6, 1e6] }, true],
    'awake all the hour': [{ active: [3590e6, 1e6] }, false],
    'awake, counted in milliseconds': [{ active: [3590e3], unit: 'in milliseconds' }, false],
    'no active time at all': [{ active: [] }, undefined],
    'no request of the line': [{ active: [2e6], requests: 0 }, undefined],
    'a field of another name': [{ active: [2e6], drop: 'duration' }, undefined],
    'a unit that is not said': [{ active: [2e6], unit: '' }, undefined],
    'longer than the hour': [{ active: [2e10] }, undefined],
  };
  let wrong = 0;
  for (const [name, [given, sleeps]] of Object.entries(cases)) {
    const got = await measure({ ...hour, ask: world(given) }).catch((e) => {
      if (!(e instanceof NotMeasured)) throw e;
      return {};
    });
    const ok = got.sleeps === sleeps;
    if (!ok) wrong++;
    console.log(ok ? 'ok   ' : 'WRONG', name);
  }
  return wrong ? 1 : 0;
}

const host = process.argv[2];
try {
  if (process.argv.length !== 3)
    throw new NotMeasured('name the host, for example share.example.com');
  process.exitCode = host === '--try' ? await tried() : await real(host);
} catch (e) {
  console.error('Not measured: ' + e.message);
  process.exitCode = 2;
}
